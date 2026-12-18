package wsync

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// hostRepo is a git work tree with an ignored file, an untracked build
// directory and a dependency tree, behind a host replica
func hostRepo(t *testing.T) *Replica {
	t.Helper()
	root := t.TempDir()
	if err := exec.Command("git", "-C", root, "init", "-q").Run(); err != nil {
		t.Skip("git 不可用")
	}
	r := reopen(t, Config{Root: root, State: t.TempDir(), Node: "host", Hub: true, Exclude: DefaultExclude})
	for p, s := range map[string]string{
		".gitignore": "*.log\n", "a.go": "a", "build/keep.sh": "tracked", "b.go": "b", "c.go": "c", "d/old.go": "d",
		"x.log": "ignored", "dist/out.js": "built", "node_modules/m/i.js": "dep",
	} {
		write(t, r, p, s, time.Time{})
	}
	if err := exec.Command("git", "-C", root, "add", "build/keep.sh").Run(); err != nil {
		t.Fatal(err)
	}
	return r
}

func newCopy(t *testing.T) *Copy {
	t.Helper()
	c, err := InitCopy(filepath.Join(t.TempDir(), "copy"), false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// pull runs one host scan and moves its ops into the copy, as hxoa pull does
func pull(t *testing.T, h *Replica, c *Copy) []string {
	t.Helper()
	scan(t, h)
	var all []string
	for {
		ops, next, more := h.Since(c.Cursor(), c.ID(), BatchBytes)
		got, err := c.Pulled(ops, next)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, got...)
		if !more {
			return all
		}
	}
}

func push(t *testing.T, h *Replica, c *Copy) []Pushed {
	t.Helper()
	ops, _, _, err := c.Changes()
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.PushBased(c.ID(), ops)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Pushed(ops, res); err != nil {
		t.Fatal(err)
	}
	return res
}

func files(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".hxoa") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func cat(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "<none>"
	}
	return string(b)
}

func put1(t *testing.T, root, rel, s string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCopySnapshotThenIncrement(t *testing.T) {
	h, c := hostRepo(t), newCopy(t)
	pull(t, h, c)
	want := []string{".gitignore", "a.go", "b.go", "build/keep.sh", "c.go", "d/old.go"}
	if got := files(t, c.Root); !reflect.DeepEqual(got, want) {
		t.Fatalf("快照 = %v, 要 %v (忽略的, 构建目录和依赖不进副本)", got, want)
	}
	put1(t, h.cfg.Root, "a.go", "a2")
	os.Remove(filepath.Join(h.cfg.Root, "c.go"))
	before := c.Cursor()
	scan(t, h)
	ops, _, _ := h.Since(before, c.ID(), BatchBytes)
	if len(ops) != 2 {
		t.Fatalf("增量应只有 2 个操作, 得到 %d", len(ops))
	}
	pull(t, h, c)
	if cat(t, c.Root, "a.go") != "a2" || cat(t, c.Root, "c.go") != "<none>" {
		t.Fatal("增量没落到副本")
	}
	if ops, _, _, _ := c.Changes(); len(ops) != 0 {
		t.Fatalf("刚拉下来的副本不应有待推改动: %+v", ops)
	}
}

func TestCopyPushBack(t *testing.T) {
	h, c := hostRepo(t), newCopy(t)
	pull(t, h, c)
	put1(t, c.Root, "a.go", "a-edited")
	os.Remove(filepath.Join(c.Root, "b.go"))
	os.MkdirAll(filepath.Join(c.Root, "e"), 0o755)
	os.Rename(filepath.Join(c.Root, "d/old.go"), filepath.Join(c.Root, "e/new.go"))
	put1(t, c.Root, "f.go", "fresh")
	put1(t, c.Root, "y.log", "ignored by the pulled .gitignore")
	put1(t, c.Root, "build/keep.sh", "edited")
	put1(t, c.Root, "build/new.o", "untracked build output stays here")
	res := push(t, h, c)
	got := map[string]Outcome{}
	for _, r := range res {
		got[r.Path] = r.Status
	}
	want := map[string]Outcome{"a.go": Applied, "b.go": Applied, "build/keep.sh": Applied, "e/new.go": Applied, "f.go": Applied}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("推送结果 = %v, 要 %v", got, want)
	}
	if cat(t, h.cfg.Root, "a.go") != "a-edited" || cat(t, h.cfg.Root, "b.go") != "<none>" ||
		cat(t, h.cfg.Root, "e/new.go") != "d" || cat(t, h.cfg.Root, "d/old.go") != "<none>" || cat(t, h.cfg.Root, "f.go") != "fresh" {
		t.Fatal("本机没看到副本的改动")
	}
	if _, err := os.Stat(filepath.Join(h.cfg.Root, "d")); !os.IsNotExist(err) {
		t.Fatal("改名后空目录应删掉")
	}
	if n := scan(t, h); n != 0 {
		t.Fatalf("推回的写入已记进日志, 再扫不应有新操作, 得到 %d", n)
	}
	if ops, _, _ := h.Since(c.Cursor(), c.ID(), BatchBytes); len(ops) != 0 {
		t.Fatalf("副本自己的改动不应再拉回来: %+v", ops)
	}
	if ops, _, _ := h.Since(c.Cursor(), "other-copy", BatchBytes); len(ops) != 5 {
		t.Fatalf("别的读者应看到 5 个操作 (两个写, 删, 改名, 新建), 得到 %d", len(ops))
	}
	if ops, _, _, _ := c.Changes(); len(ops) != 0 {
		t.Fatalf("推完不应还有待推改动: %+v", ops)
	}
}

func TestCopyConflictNeverOverwrites(t *testing.T) {
	h, c := hostRepo(t), newCopy(t)
	pull(t, h, c)
	put1(t, h.cfg.Root, "a.go", "host side")
	put1(t, c.Root, "a.go", "copy side")
	res := push(t, h, c)
	if len(res) != 1 || res[0].Status != Conflict || res[0].Hash != hashOf([]byte("host side")) {
		t.Fatalf("本机改过的文件应退回冲突: %+v", res)
	}
	if cat(t, h.cfg.Root, "a.go") != "host side" {
		t.Fatal("冲突时覆盖了本机文件")
	}
	if got := pull(t, h, c); !reflect.DeepEqual(got, []string{"a.go"}) {
		t.Fatalf("拉取应报 a.go 冲突, 得到 %v", got)
	}
	if cat(t, c.Root, "a.go") != "copy side" || cat(t, c.Root, ".hxoa/copy/theirs/a.go") != "host side" {
		t.Fatal("冲突时副本保留自己的版本, 本机版本放 theirs/")
	}
	if ops, _, _, _ := c.Changes(); len(ops) != 0 {
		t.Fatal("没解决的冲突不推")
	}
	put1(t, c.Root, "a.go", "merged")
	if err := c.Resolve("a.go"); err != nil {
		t.Fatal(err)
	}
	if res := push(t, h, c); len(res) != 1 || res[0].Status != Applied {
		t.Fatalf("合并后应推得上: %+v", res)
	}
	if cat(t, h.cfg.Root, "a.go") != "merged" {
		t.Fatal("合并结果没到本机")
	}
}

func TestPushBasedRefuses(t *testing.T) {
	h := hostRepo(t)
	scan(t, h)
	data := []byte("x")
	res, err := h.PushBased("copy-1", []WireOp{
		{Op: Op{Kind: KindWrite, Path: ".git/config", Hash: hashOf(data), Size: 1}, Data: data},
		{Op: Op{Kind: KindMkdir, Path: "newdir"}},
		{Op: Op{Kind: KindWrite, Path: "z.go", Hash: "bad", Size: 1}, Data: data},
		{Op: Op{Kind: KindRename, From: "a.go", Path: "b.go", Hash: hashOf([]byte("a")), Size: 1}, Base: hashOf([]byte("a")), Data: []byte("a")},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Outcome{Refused, Refused, Refused, Conflict}
	for i, r := range res {
		if r.Status != want[i] {
			t.Errorf("%s: %s (%s), 要 %s", r.Path, r.Status, r.Error, want[i])
		}
	}
	if _, err := h.PushBased("host", nil); err == nil {
		t.Fatal("来源与本机相同应拒绝")
	}
}

func TestPushBasedRetryIsApplied(t *testing.T) {
	h, c := hostRepo(t), newCopy(t)
	pull(t, h, c)
	put1(t, c.Root, "a.go", "a2")
	os.Remove(filepath.Join(c.Root, "b.go"))
	os.Rename(filepath.Join(c.Root, "c.go"), filepath.Join(c.Root, "c2.go"))
	ops, _, _, _ := c.Changes()
	for i := 0; i < 2; i++ { // the first reply is lost
		res, err := h.PushBased(c.ID(), ops)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res {
			if r.Status != Applied {
				t.Fatalf("round %d: %+v", i, r)
			}
		}
	}
}

// A directory link the agent made in its copy does not carry the host's
// files out of the copy: the path conflicts and the host's version waits
// in theirs/
func TestCopyPullDoesNotFollowLinks(t *testing.T) {
	h, c := hostRepo(t), newCopy(t)
	pull(t, h, c)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(c.Root, "e")); err != nil {
		t.Fatal(err)
	}
	put1(t, h.cfg.Root, "e/x.go", "host")
	if got := pull(t, h, c); !reflect.DeepEqual(got, []string{"e/x.go"}) {
		t.Fatalf("经链接的路径应报冲突, 得到 %v", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "x.go")); err == nil {
		t.Fatal("写到了副本外")
	}
	if cat(t, c.Root, ".hxoa/copy/theirs/e/x.go") != "host" {
		t.Fatal("本机版本应放进 theirs/")
	}
}

// hxoa push run by hand while sync --watch runs: the lock makes one wait
// for the other, and taking it reloads the state, so the watch does not
// write back a conflict the manual push just resolved
func TestCopyLockSerialisesAndReloads(t *testing.T) {
	h, c := hostRepo(t), newCopy(t)
	pull(t, h, c)
	put1(t, h.cfg.Root, "a.go", "host side")
	put1(t, c.Root, "a.go", "copy side")
	if got := pull(t, h, c); len(got) != 1 {
		t.Fatalf("要一个冲突: %v", got)
	}
	watch, _ := FindCopy(c.Root)
	manual, _ := FindCopy(c.Root)
	unlock, err := manual.Lock()
	if err != nil {
		t.Fatal(err)
	}
	locked := make(chan func(), 1)
	go func() {
		u, err := watch.Lock()
		if err != nil {
			t.Error(err)
		}
		locked <- u
	}()
	select {
	case <-locked:
		t.Fatal("锁被拿着时第二个也拿到了")
	case <-time.After(100 * time.Millisecond):
	}
	if err := manual.Resolve("a.go"); err != nil {
		t.Fatal(err)
	}
	unlock()
	var u func()
	select {
	case u = <-locked:
	case <-time.After(2 * time.Second):
		t.Fatal("放锁后另一个没拿到")
	}
	if len(watch.ConflictPaths()) != 0 {
		t.Fatal("拿锁应重读状态")
	}
	if err := watch.Save(); err != nil {
		t.Fatal(err)
	}
	u()
	if again, _ := FindCopy(c.Root); len(again.ConflictPaths()) != 0 {
		t.Fatal("已解决的冲突被旧状态写回")
	}
}

func TestCopySaveConcurrent(t *testing.T) {
	c := newCopy(t)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := FindCopy(c.Root)
			for j := 0; err == nil && j < 50; j++ {
				err = d.Save()
			}
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// A synced file grown over the limit is an edit that cannot be pushed; a
// new file that big is skipped like the host's scan skips it.
func TestCopyChangesReportsTooBig(t *testing.T) {
	h, c := hostRepo(t), newCopy(t)
	pull(t, h, c)
	big := strings.Repeat("x", int(DefaultMaxBytes)+1)
	put1(t, c.Root, "big.bin", big)
	put1(t, c.Root, "a.go", big)
	ops, tooBig, skipped, err := c.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 0 || !reflect.DeepEqual(tooBig, []string{"a.go"}) || !reflect.DeepEqual(skipped, []string{"big.bin"}) {
		t.Fatalf("超限: 同步过的报没推上, 新文件跳过: ops=%d tooBig=%v skipped=%v", len(ops), tooBig, skipped)
	}
}
