package server

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHxoa stands in for the hxoa client: "exec --bg" prints a job id, and
// each "job" poll prints all output so far and exits with the next code in
// codes (5 = still running), as hxoa does.
func fakeHxoa(t *testing.T, outputs []string, codes []int) func(args ...string) *exec.Cmd {
	dir := t.TempDir()
	n := filepath.Join(dir, "n")
	os.WriteFile(n, []byte("0"), 0o644)
	return func(args ...string) *exec.Cmd {
		if args[0] == "exec" {
			if !strings.Contains(strings.Join(args, " "), "--bg") {
				t.Errorf("remote upgrade not run in the background: %q", args)
			}
			return exec.Command("echo", "job j1")
		}
		raw, _ := os.ReadFile(n)
		i := int(raw[0] - '0')
		os.WriteFile(n, []byte{byte('0' + i + 1)}, 0o644)
		return exec.Command("sh", "-c", `printf '%s' "$1"; exit $2`, "sh", outputs[i], string(rune('0'+codes[i])))
	}
}

func TestHxoaJobWaitsPastHandoff(t *testing.T) {
	var w bytes.Buffer
	h := fakeHxoa(t, []string{"还没发布\n", "还没发布\n已下载\n", "还没发布\n已下载\n后台切换\n"}, []int{5, 5, 0})
	if err := hxoaJob(h, "upgrade", &w); err != nil {
		t.Fatalf("a job that ran past 60 seconds and ended 0 failed: %v", err)
	}
	if got := w.String(); got != "还没发布\n已下载\n后台切换\n" {
		t.Fatalf("output %q, want each line once", got)
	}
}

func TestHxoaJobRestartAfterVerifiedDownload(t *testing.T) {
	var w bytes.Buffer
	h := fakeHxoa(t, []string{"已下载 hxoad/2.38.0, sha256 ab " + sumVerified + "\n", ""}, []int{5, 4})
	if err := hxoaJob(h, "upgrade", &w); err != nil {
		t.Fatalf("job lost to the swap's restart after a verified download counted as failure: %v", err)
	}
}

func TestHxoaJobFails(t *testing.T) {
	var w bytes.Buffer
	h := fakeHxoa(t, []string{"还没发布\n", "下载失败\n"}, []int{5, 1})
	if err := hxoaJob(h, "upgrade", &w); err == nil {
		t.Fatal("a remote upgrade that exited 1 counted as success")
	}
}
