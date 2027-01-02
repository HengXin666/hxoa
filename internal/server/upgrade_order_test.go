package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// swapHooks replaces the direct and hot swap's process hooks for one test.
func swapHooks(t *testing.T) {
	sh, lo, sp, nw := startHxoad, listensOn, stopPids, newListenWait
	lh, sg, ei, aw, hw := listHxoad, signalPid, exeInode, hotAckWait, hotWait
	t.Cleanup(func() {
		startHxoad, listensOn, stopPids, newListenWait = sh, lo, sp, nw
		listHxoad, signalPid, exeInode, hotAckWait, hotWait = lh, sg, ei, aw, hw
	})
	signalPid = func(int) error { t.Error("signal sent"); return nil }
	stopPids = func([]int) { t.Error("old hxoad stopped") }
}

type events struct {
	mu  sync.Mutex
	got []string
}

func (e *events) add(s string) { e.mu.Lock(); e.got = append(e.got, s); e.mu.Unlock() }
func (e *events) String() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.Join(e.got, ",")
}

// TestDirectSwapNewFirst: the new hxoad starts while the old one runs, and
// the old one is stopped only after the new one listens.
func TestDirectSwapNewFirst(t *testing.T) {
	swapHooks(t)
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "new"), filepath.Join(dir, "hxoad")
	os.WriteFile(src, []byte("new"), 0o755)
	os.WriteFile(bin, []byte("old"), 0o755)
	var ev events
	listHxoad = func() []int { return []int{100} }
	polls := 0
	startHxoad = func(b string, args, env []string) (int, <-chan struct{}, error) {
		if raw, _ := os.ReadFile(b); string(raw) != "new" || b != bin {
			t.Errorf("started %s holding %q", b, raw)
		}
		if strings.Join(args, " ") != "-data /d" {
			t.Errorf("args %q", args)
		}
		ev.add("start")
		return 200, make(chan struct{}), nil
	}
	listensOn = func(pid int, addrs []string) bool {
		if pid != 200 || len(addrs) != 2 || addrs[0] != "127.0.0.1:9070" {
			t.Errorf("listensOn(%d, %q)", pid, addrs)
		}
		polls++
		if polls < 3 {
			return false
		}
		ev.add("listening")
		return true
	}
	stopPids = func(p []int) {
		if len(p) != 1 || p[0] != 100 {
			t.Errorf("stopped %v, want the old pid 100 only", p)
		}
		ev.add("stop-old")
	}
	r := &restarter{args: []string{"hxoad", "-data", "/d"}, env: []string{"HXOA_AGENT_ADDR=127.0.0.1:9070"}}
	if err := r.swap(src, bin); err != nil {
		t.Fatal(err)
	}
	if got := ev.String(); got != "start,listening,stop-old" {
		t.Fatalf("order %s", got)
	}
}

// TestDirectSwapNewDies: a new hxoad that exits before listening leaves the
// old one running and reports an error (the swap then rolls back).
func TestDirectSwapNewDies(t *testing.T) {
	swapHooks(t)
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "new"), filepath.Join(dir, "hxoad")
	os.WriteFile(src, []byte("new"), 0o755)
	listHxoad = func() []int { return []int{100} }
	startHxoad = func(string, []string, []string) (int, <-chan struct{}, error) {
		c := make(chan struct{})
		close(c)
		return 200, c, nil
	}
	listensOn = func(int, []string) bool { return false }
	r := &restarter{args: []string{"hxoad"}}
	if err := r.swap(src, bin); err == nil || !strings.Contains(err.Error(), "没监听就退出") {
		t.Fatalf("want the early exit error, got %v", err)
	}
}

// TestDirectSwapOldWithoutReuse: when the old hxoad holds the ports without
// SO_REUSEPORT the new one cannot listen yet; the old one is stopped after
// newListenWait so the new one's bind retry gets the ports.
func TestDirectSwapOldWithoutReuse(t *testing.T) {
	swapHooks(t)
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "new"), filepath.Join(dir, "hxoad")
	os.WriteFile(src, []byte("new"), 0o755)
	listHxoad = func() []int { return []int{100} }
	startHxoad = func(string, []string, []string) (int, <-chan struct{}, error) { return 200, make(chan struct{}), nil }
	listensOn = func(int, []string) bool { return false }
	newListenWait = 300 * time.Millisecond
	stopped := false
	stopPids = func([]int) { stopped = true }
	r := &restarter{args: []string{"hxoad"}}
	start := time.Now()
	if err := r.swap(src, bin); err != nil || !stopped {
		t.Fatalf("swap %v stopped=%v", err, stopped)
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatal("old stopped before newListenWait")
	}
}

// TestHotSwap: an hxoad that acknowledges hotSignal execs into the new
// binary in place; nothing is started or stopped.
func TestHotSwap(t *testing.T) {
	swapHooks(t)
	t.Setenv("TMPDIR", t.TempDir())
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "new"), filepath.Join(dir, "hxoad")
	os.WriteFile(src, []byte("new"), 0o755)
	os.WriteFile(bin, []byte("old"), 0o755)
	const pid = 987654
	listHxoad = func() []int { return []int{pid} }
	var mu sync.Mutex
	var ino uint64 = 1
	signalPid = func(p int) error {
		if raw, _ := os.ReadFile(bin); string(raw) != "new" {
			t.Errorf("signalled before install: %q", raw)
		}
		os.WriteFile(hotAckPath(p), nil, 0o600)
		go func() {
			time.Sleep(200 * time.Millisecond)
			st, _ := os.Stat(bin)
			mu.Lock()
			ino = st.Sys().(*syscall.Stat_t).Ino
			mu.Unlock()
		}()
		return nil
	}
	exeInode = func(int) (uint64, bool) { mu.Lock(); defer mu.Unlock(); return ino, true }
	startHxoad = func(string, []string, []string) (int, <-chan struct{}, error) {
		t.Error("started a second hxoad")
		return 0, nil, os.ErrInvalid
	}
	r := &restarter{hot: true, args: []string{"hxoad"}}
	if err := r.swap(src, bin); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(hotAckPath(pid)); err == nil {
		t.Error("ack left behind")
	}
}

// TestHotSwapNoAckFallsBack: an hxoad from before hot signals ignores it;
// the swap goes on with the new-first restart.
func TestHotSwapNoAckFallsBack(t *testing.T) {
	swapHooks(t)
	t.Setenv("TMPDIR", t.TempDir())
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "new"), filepath.Join(dir, "hxoad")
	os.WriteFile(src, []byte("new"), 0o755)
	listHxoad = func() []int { return []int{987655} }
	signalPid = func(int) error { return nil }
	hotAckWait = 200 * time.Millisecond
	var ev events
	startHxoad = func(string, []string, []string) (int, <-chan struct{}, error) {
		ev.add("start")
		return 200, make(chan struct{}), nil
	}
	listensOn = func(int, []string) bool { return true }
	stopPids = func([]int) { ev.add("stop-old") }
	r := &restarter{hot: true, args: []string{"hxoad"}}
	if err := r.swap(src, bin); err != nil {
		t.Fatal(err)
	}
	if got := ev.String(); got != "start,stop-old" {
		t.Fatalf("order %s", got)
	}
}
