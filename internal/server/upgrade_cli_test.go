package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCheckSum(t *testing.T) {
	f := filepath.Join(t.TempDir(), "hxoad")
	os.WriteFile(f, []byte("hi\n"), 0o644)
	good := "98ea6e4f216f2fb4b69fff9b3a44842c38686ca685f3f55dc48c5d3fb1107be4  hxoad-linux-amd64\n"
	if _, err := checkSum(f, "hxoad-linux-amd64", "aa  hxoa-linux-amd64\n"+good); err != nil {
		t.Fatal(err)
	}
	if _, err := checkSum(f, "hxoad-linux-amd64", "00"+good[2:]); err == nil {
		t.Fatal("a wrong hash passed")
	}
	if _, err := checkSum(f, "hxoad-linux-arm64", good); err == nil {
		t.Fatal("a missing asset passed")
	}
}

func TestInstallBinCopiesSrcToDst(t *testing.T) {
	d := t.TempDir()
	bin, bak := filepath.Join(d, "hxoad"), filepath.Join(d, "hxoad.bak")
	os.WriteFile(bin, []byte("old"), 0o755)
	if err := installBin(bak, bin); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(bak); string(raw) != "old" {
		t.Fatalf("backup holds %q", raw)
	}
}

func TestSystemUnit(t *testing.T) {
	cases := map[string]string{
		"0::/system.slice/hxoad.service\n":                                                        "hxoad.service",
		"0::/system.slice/hxoad.service/exec/1\n":                                                 "hxoad.service",
		"12:pids:/x\n0::/system.slice/hxwebx.service\n":                                           "hxwebx.service",
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/hxoad-up-21132.service/hxoad": "",
		"0::/user.slice/user-1000.slice/session-3.scope\n":                                        "",
		"": "",
	}
	for in, want := range cases {
		if got := systemUnit(in); got != want {
			t.Errorf("systemUnit(%q) = %q, want %q", in, got, want)
		}
	}
	for r, want := range map[string]bool{"always": true, "on-success": true, "on-failure": false, "no": false, "": false} {
		if restartsOnStop(r) != want {
			t.Errorf("restartsOnStop(%q) != %v", r, want)
		}
	}
}

// TestSwapUnderSystemd: with a restarting unit the swap installs the new
// binary, stops hxoad and starts nothing itself: it waits for the unit to
// bring up a new pid, and reports an error when none comes.
func TestSwapUnderSystemd(t *testing.T) {
	defer func(l func() []int, s func(), w time.Duration) { listHxoad, stopHxoad, unitWait = l, s, w }(listHxoad, stopHxoad, unitWait)
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "new"), filepath.Join(dir, "hxoad")
	var mu sync.Mutex
	pids := []int{100}
	stopped := false
	setPids := func(p []int) { mu.Lock(); pids = p; mu.Unlock() }
	listHxoad = func() []int { mu.Lock(); defer mu.Unlock(); return pids }
	stopHxoad = func() {
		if b, _ := os.ReadFile(bin); string(b) != "new" {
			t.Errorf("stopped before the new binary was installed: %q", b)
		}
		stopped = true
		setPids(nil)
	}
	unitWait = time.Second
	r := &restarter{unit: "hxoad.service", args: []string{filepath.Join(dir, "must-not-run")}}

	os.WriteFile(src, []byte("new"), 0o755)
	os.WriteFile(bin, []byte("old"), 0o755)
	go func() { time.Sleep(300 * time.Millisecond); setPids([]int{101}) }()
	if err := r.swap(src, bin); err != nil || !stopped {
		t.Fatalf("swap: %v stopped=%v", err, stopped)
	}

	setPids([]int{101})
	stopped = false
	os.WriteFile(src, []byte("new"), 0o755)
	if err := r.swap(src, bin); err == nil || !strings.Contains(err.Error(), "没有拉起") {
		t.Fatalf("no new pid, want the unit error, got %v", err)
	}
}
