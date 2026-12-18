package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/server"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// testHost is a real hxoad agent API over a git workspace, a client config
// for it and the requests it saw.
type testHost struct {
	c     *config
	root  string
	store *server.Store
	tok   *server.Token
	reqs  *reqLog
}

// reqLog keeps each request's path and every heartbeat, in order.
type reqLog struct {
	mu    sync.Mutex
	calls []string
	beats []proto.CopyBeat
}

func (l *reqLog) count(path string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, c := range l.calls {
		if c == path {
			n++
		}
	}
	return n
}

func newTestHost(t *testing.T) *testHost {
	t.Helper()
	store, err := server.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := exec.Command("git", "-C", root, "init", "-q").Run(); err != nil {
		t.Skip("git 不可用")
	}
	for p, s := range map[string]string{".gitignore": "bin/\n", "a.go": "package a\n", "doc/b.md": "b\n", "bin/tool": "ignored"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s), 0o644)
	}
	ws, err := store.AddWorkspace("proj", root, false, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := store.AddToken(ws.ID, "hark")
	if err != nil {
		t.Fatal(err)
	}
	s := &server.Server{Store: store, Tunnel: server.NewTunnelManager(store, "127.0.0.1:0", "https://hx.example", "")}
	api, reqs := s.AgentHandler(), &reqLog{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.mu.Lock()
		reqs.calls = append(reqs.calls, r.URL.Path)
		if r.URL.Path == "/v1/ws/beat" {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var b proto.CopyBeat
			json.Unmarshal(raw, &b)
			reqs.beats = append(reqs.beats, b)
		}
		reqs.mu.Unlock()
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		ts.Close()
		for i := 0; i < 100; i++ { // the sync loop's first write must land before the data dir goes
			if _, err := os.Stat(wsync.SettingsPath(store.DataDir())); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	return &testHost{c: &config{Base: ts.URL, Token: tok.Secret}, root: root, store: store, tok: tok, reqs: reqs}
}

func copyHost(t *testing.T) (*config, string) {
	h := newTestHost(t)
	return h.c, h.root
}

// pulledCopy is a fresh copy of h's workspace.
func pulledCopy(t *testing.T, h *testHost) *wsync.Copy {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "copy")
	if err := cmdCopyPull(h.c, dir); err != nil {
		t.Fatal(err)
	}
	cp, err := wsync.FindCopy(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cp
}

func catFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return "<none>"
	}
	return string(b)
}

// The round trip of issue #67 from the client's side: pull into an empty
// directory, edit with plain file tools, run a command, push back; a file
// both sides changed stops the push with exit 3 until it is resolved.
func TestCopyRoundTrip(t *testing.T) {
	c, root := copyHost(t)
	dir := filepath.Join(t.TempDir(), "copy")
	if err := cmdCopyPull(c, dir); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(dir, "a.go")) != "package a\n" || catFile(t, filepath.Join(dir, "bin/tool")) != "<none>" {
		t.Fatal("快照内容不对 (忽略的文件不该来)")
	}
	old, _ := os.Getwd()
	os.Chdir(filepath.Join(dir, "doc"))
	t.Cleanup(func() { os.Chdir(old) })
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a // edited\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "c.go"), []byte("package c\n"), 0o644)
	os.Remove(filepath.Join(dir, "doc/b.md"))
	if err := cmdRun(c, []string{"--", "test -f ../a.go"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	var ee *exitErr
	if err := cmdRun(c, []string{"exit 7"}); !errors.As(err, &ee) || ee.code != 7 {
		t.Fatalf("run 应原样返回退出码: %v", err)
	}
	if err := cmdCopyPush(c, nil); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(root, "a.go")) != "package a // edited\n" || catFile(t, filepath.Join(root, "c.go")) != "package c\n" || catFile(t, filepath.Join(root, "doc/b.md")) != "<none>" {
		t.Fatal("本机工作区没看到副本的改动")
	}
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a // host\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a // copy\n"), 0o644)
	if err := cmdCopyPush(c, nil); !errors.As(err, &ee) || ee.code != 3 {
		t.Fatalf("两边都改应以冲突退出: %v", err)
	}
	if catFile(t, filepath.Join(root, "a.go")) != "package a // host\n" {
		t.Fatal("冲突覆盖了本机")
	}
	if catFile(t, filepath.Join(dir, ".hxoa/copy/theirs/a.go")) != "package a // host\n" {
		t.Fatal("本机版本应放进 theirs/")
	}
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a // merged\n"), 0o644)
	if err := cmdCopyPush(c, []string{"--resolved", "a.go"}); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(root, "a.go")) != "package a // merged\n" {
		t.Fatal("合并结果没到本机")
	}
	os.WriteFile(filepath.Join(root, "d.go"), []byte("package d\n"), 0o644)
	if err := cmdSync(c, nil); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(dir, "d.go")) != "package d\n" {
		t.Fatal("sync 没拉到本机的新文件")
	}
	if err := cmdCopyPull(c, filepath.Join(dir, "doc")); err == nil {
		t.Fatal("副本里的子目录不能再建副本")
	}
}

// A watch whose pushes the host refuses (here a read-only token; the pstack
// gate before a step is the same) keeps pulling every round but backs off
// its pushes to at most one a minute, instead of one every 2 s.
func TestCopyWatchBacksOffRefusedPush(t *testing.T) {
	h := newTestHost(t)
	cp := pulledCopy(t, h)
	ro := true
	if err := h.store.SetTokenScope(h.tok.ID, nil, &ro); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(cp.Root, "new.go"), []byte("package n\n"), 0o644)
	s := newSyncer(h.c, cp, true)
	t0 := time.Now()
	for i := 0; i <= 60; i++ {
		s.round(t0.Add(time.Duration(i) * copyEvery))
	}
	if n := h.reqs.count("/v1/ws/pull"); n < 61 {
		t.Fatalf("pulls go on every round: %d", n)
	}
	if n := h.reqs.count("/v1/ws/push"); n > 7 {
		t.Fatalf("refused pushes must back off, got %d in 2 minutes", n)
	}
}

// The heartbeat carries the edits not pushed yet, counted before the push,
// so a copy killed right after an edit is still reported; once the push
// lands a second beat says 0.
func TestCopyWatchBeatsBeforePush(t *testing.T) {
	h := newTestHost(t)
	cp := pulledCopy(t, h)
	os.WriteFile(filepath.Join(cp.Root, "new.go"), []byte("package n\n"), 0o644)
	newSyncer(h.c, cp, true).round(time.Now())
	h.reqs.mu.Lock()
	defer h.reqs.mu.Unlock()
	beat, push := -1, -1
	for i, c := range h.reqs.calls {
		if c == "/v1/ws/beat" && beat < 0 {
			beat = i
		}
		if c == "/v1/ws/push" && push < 0 {
			push = i
		}
	}
	if beat < 0 || push < 0 || beat > push || h.reqs.beats[0].Pending != 1 {
		t.Fatalf("first beat must come before the push with the edit counted: %v %+v", h.reqs.calls, h.reqs.beats)
	}
	if last := h.reqs.beats[len(h.reqs.beats)-1]; last.Pending != 0 {
		t.Fatalf("after the push lands the host hears 0: %+v", h.reqs.beats)
	}
}

// A synced file grown over the push limit is not sent, and counts as not
// pushed; a new one that big is outside the scan rules, as on the host, so
// it is noted once and sync still ends 0.
func TestCopySyncCountsTooBig(t *testing.T) {
	h := newTestHost(t)
	cp := pulledCopy(t, h)
	big := []byte(strings.Repeat("x", wsync.DefaultMaxBytes+1))
	os.WriteFile(filepath.Join(cp.Root, "new.bin"), big, 0o644)
	var errs string
	var err error
	errs = stderrOf(t, func() { err = cmdSync(h.c, []string{cp.Root}) })
	if err != nil {
		t.Fatalf("a new big file is skipped, not pending: %v", err)
	}
	if strings.Count(errs, "new.bin") != 1 {
		t.Fatalf("a new big file is noted once: %q", errs)
	}
	os.WriteFile(filepath.Join(cp.Root, "a.go"), big, 0o644)
	var ee *exitErr
	if err := cmdSync(h.c, []string{cp.Root}); !errors.As(err, &ee) || ee.code != 3 {
		t.Fatalf("sync with a synced file it cannot push: %v", err)
	}
	if catFile(t, filepath.Join(h.root, "new.bin")) != "<none>" || catFile(t, filepath.Join(h.root, "a.go")) != "package a\n" {
		t.Fatal("a big file reached the host")
	}
}

// A push the host takes but refuses one op of (here a token scoped to doc/
// and a new file outside it) backs off like a refused request and says so
// once, instead of a push and a line every 2 s.
func TestCopyWatchBacksOffRefusedOp(t *testing.T) {
	h := newTestHost(t)
	cp := pulledCopy(t, h)
	docs := []string{"doc"}
	if err := h.store.SetTokenScope(h.tok.ID, &docs, nil); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(cp.Root, "outside.go"), []byte("package o\n"), 0o644)
	s := newSyncer(h.c, cp, true)
	t0 := time.Now()
	errs := stderrOf(t, func() {
		for i := 0; i <= 60; i++ {
			s.round(t0.Add(time.Duration(i) * copyEvery))
		}
	})
	if n := h.reqs.count("/v1/ws/push"); n > 7 {
		t.Fatalf("pushes with a refused op must back off, got %d in 2 minutes", n)
	}
	if n := strings.Count(errs, "没推上 outside.go"); n != 1 {
		t.Fatalf("the refusal is said once, got %d: %q", n, errs)
	}
}

// stderrOf runs f and returns what it wrote to stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() { os.Stderr = old }()
	f()
	w.Close()
	return <-done
}
