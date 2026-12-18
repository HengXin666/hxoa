package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// Container copies (internal/wsync copy.go): hxoa pull <dir> makes a copy of
// the workspace here, the agent edits and tests it with its own tools,
// hxoa push sends the edits back through the host's write gate, hxoa run
// reports a command to the host's live activity, and hxoa sync --watch does
// pull and push every 2 s with a heartbeat every 10 s.

const (
	copyEvery = 2 * time.Second
	beatEvery = 10 * time.Second
	tailLines = 20
)

// openCopy finds the copy holding dir and points requests at the workspace it came from.
func openCopy(dir string) (*wsync.Copy, error) {
	cp, err := wsync.FindCopy(dir)
	if err != nil {
		return nil, err
	}
	homeMode = homeMode || cp.Home()
	return cp, nil
}

// copyPull applies the host's ops after the copy's cursor.
func copyPull(c *config, cp *wsync.Copy) (n int, conflicts []string, err error) {
	for {
		var r wsync.PullReply
		q := url.Values{"origin": {cp.ID()}, "after": {strconv.FormatUint(cp.Cursor(), 10)}}
		if err := call(c, "GET", "/v1/ws/pull", q, nil, &r); err != nil {
			return n, conflicts, err
		}
		got, err := cp.Pulled(r.Ops, r.Next)
		conflicts = append(conflicts, got...)
		n += len(r.Ops)
		if err != nil || !r.More {
			return n, conflicts, err
		}
	}
}

// copyChanges lists the copy's edits and the synced files too big to push,
// saying so once for each path not yet in shown; a new file that big is
// skipped like the host's scan skips it, and said once too.
func copyChanges(cp *wsync.Copy, shown map[string]bool) (ops []wsync.WireOp, tooBig []string, err error) {
	ops, tooBig, skipped, err := cp.Changes()
	for _, p := range tooBig {
		if !shown["big:"+p] {
			shown["big:"+p] = true
			meta("没推上 %s: 超过 %d MiB, 副本只推比这小的文件", p, wsync.DefaultMaxBytes>>20)
		}
	}
	for _, p := range skipped {
		if !shown["skip:"+p] {
			shown["skip:"+p] = true
			meta("不同步 %s: 新文件超过 %d MiB, 和本机扫描一样跳过", p, wsync.DefaultMaxBytes>>20)
		}
	}
	return ops, tooBig, err
}

// copyPush sends ops in batches; left counts the ones that did not land,
// refused the ones the host turned down for a reason other than a conflict.
func copyPush(c *config, cp *wsync.Copy, ops []wsync.WireOp) (applied, left int, conflicts []string, refused []wsync.Pushed, err error) {
	for len(ops) > 0 {
		n, size := 0, 0
		for n < len(ops) && (n == 0 || size+len(ops[n].Data) <= wsync.BatchBytes) {
			size += len(ops[n].Data)
			n++
		}
		batch := ops[:n]
		ops = ops[n:]
		var r wsync.CopyPushReply
		if err := call(c, "POST", "/v1/ws/push", nil, &wsync.CopyPushReq{Origin: cp.ID(), Ops: batch}, &r); err != nil {
			return applied, left + len(batch) + len(ops), conflicts, refused, err
		}
		if err := cp.Pushed(batch, r.Results); err != nil {
			return applied, left, conflicts, refused, err
		}
		for _, x := range r.Results {
			switch x.Status {
			case wsync.Applied:
				applied++
			case wsync.Conflict:
				left++
				conflicts = append(conflicts, x.Path)
			default:
				left++
				refused = append(refused, x)
			}
		}
	}
	return applied, left, conflicts, refused, nil
}

func printConflicts(cp *wsync.Copy) {
	for _, p := range cp.ConflictPaths() {
		theirs := cp.Theirs(p)
		if _, err := os.Stat(theirs); err != nil {
			theirs = "(本机已删除)"
		}
		meta("冲突 %s: 两边都改了; 本机版本在 %s, 合并进副本里的文件后 hxoa push --resolved %s", p, theirs, p)
	}
}

// cmdCopyPull is hxoa pull <dir>: a new copy in an empty directory, or the
// host's changes since the last pull into an existing one.
func cmdCopyPull(c *config, dir string) error {
	cp, err := wsync.FindCopy(dir)
	switch {
	case err == nil && cp.Root != absPath(dir):
		return fmt.Errorf("%s 在副本 %s 里面; 在副本里直接 hxoa pull %s", dir, cp.Root, cp.Root)
	case err != nil:
		if cp, err = wsync.InitCopy(dir, homeMode); err != nil {
			return err
		}
	}
	homeMode = homeMode || cp.Home()
	unlock, err := cp.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	n, _, err := copyPull(c, cp)
	if err != nil {
		return err
	}
	fmt.Printf("ok 拉取 %d 个改动 -> %s\n", n, cp.Root)
	printConflicts(cp)
	return nil
}

func absPath(p string) string {
	a, _ := filepath.Abs(p)
	return a
}

// cmdCopyPush is hxoa push [--resolved <path>...] in a copy: pull first, so
// the host's changes merge in here, then push what is left.
func cmdCopyPush(c *config, args []string) error {
	f := parse(args)
	cp, err := openCopy(".")
	if err != nil {
		return err
	}
	unlock, err := cp.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if f.has("resolved") {
		if len(f.pos) == 0 {
			return usage("push --resolved <path>... (路径相对副本根目录)")
		}
		if err := cp.Resolve(f.pos...); err != nil {
			return err
		}
	}
	if _, _, err := copyPull(c, cp); err != nil {
		return err
	}
	ops, tooBig, err := copyChanges(cp, map[string]bool{})
	if err != nil {
		return err
	}
	applied, left, conflicts, refused, err := copyPush(c, cp, ops)
	for _, x := range refused {
		meta("没推上 %s: %s", x.Path, x.Error)
	}
	left += len(tooBig)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		if _, _, err := copyPull(c, cp); err != nil { // bring the host's side into theirs/
			return err
		}
	}
	fmt.Printf("ok 推回 %d 个改动", applied)
	if left > 0 {
		fmt.Printf(", %d 个没推上", left)
	}
	fmt.Println()
	printConflicts(cp)
	if len(cp.ConflictPaths()) > 0 {
		return &exitErr{3, "有冲突没解决"}
	}
	return nil
}

// cmdRun is hxoa run [--] <command>: run it here in the copy, then report
// the command, exit code, time and last lines to the host's current step.
func cmdRun(c *config, args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return usage("run [--] <command>   在容器副本里跑, 结果报到本机当前步骤; 本机命令用 hxoa exec")
	}
	cwd, _ := os.Getwd()
	cp, err := openCopy(cwd)
	if err != nil {
		return usage(err.Error() + "; hxoa run 只在 hxoa pull 拉下的副本里用, 本机命令用 hxoa exec")
	}
	line := strings.Join(args, " ")
	tail := &tailBuf{}
	cmd := exec.Command("bash", "-c", line) // not a login shell: keep the PATH the agent set up
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, io.MultiWriter(os.Stdout, tail), io.MultiWriter(os.Stderr, tail)
	start := time.Now()
	err = cmd.Run()
	took := time.Since(start)
	code := 0
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		code = ee.ExitCode()
	case err != nil:
		return err
	}
	dir, _ := filepath.Rel(cp.Root, cwd)
	req := &proto.CopyRunReq{Origin: cp.ID(), Cmd: line, Dir: filepath.ToSlash(dir), Code: code, MS: took.Milliseconds(), Tail: tail.last(tailLines)}
	if req.Dir == "." {
		req.Dir = ""
	}
	if err := call(c, "POST", "/v1/ws/run", nil, req, nil); err != nil {
		meta("没报到本机: %v", err)
	}
	remindCopy(cp)
	if code != 0 {
		return &exitErr{code, fmt.Sprintf("退出码 %d", code)}
	}
	return nil
}

// remindCopy warns when the copy has edits the host does not have yet;
// cp nil looks for a copy around the working directory.
func remindCopy(cp *wsync.Copy) {
	if cp == nil {
		var err error
		if cp, err = wsync.FindCopy("."); err != nil {
			return
		}
	}
	if ops, tooBig, _, err := cp.Changes(); err == nil && len(ops)+len(tooBig) > 0 {
		meta("副本有 %d 个改动还没推回本机: hxoa push", len(ops)+len(tooBig))
	}
}

// tailBuf keeps the last bytes written to it.
type tailBuf struct{ b []byte }

func (t *tailBuf) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 16<<10 {
		t.b = t.b[len(t.b)-8<<10:]
	}
	return len(p), nil
}

func (t *tailBuf) last(n int) string {
	lines := bytes.Split(bytes.TrimRight(t.b, "\n"), []byte("\n"))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return string(bytes.Join(lines, []byte("\n")))
}
