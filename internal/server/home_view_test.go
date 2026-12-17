package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestOriginViewSkipsLocalEdits(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	d := t.TempDir()
	up, repo := filepath.Join(d, "up"), filepath.Join(d, "repo")
	run := func(dir string, args ...string) {
		t.Helper()
		if out, err := git(dir, args...); err != nil {
			t.Fatal(args, out)
		}
	}
	os.MkdirAll(up, 0o755)
	run(up, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(up, "a.md"), []byte("v1"), 0o644)
	run(up, "add", ".")
	run(up, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "1")
	run(d, "clone", "-q", up, repo)
	os.WriteFile(filepath.Join(repo, "a.md"), []byte("local edit"), 0o644)
	os.WriteFile(filepath.Join(up, "a.md"), []byte("v2"), 0o644)
	run(up, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "2")
	v, err := originView(repo)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(v, "a.md")); string(raw) != "v2" {
		t.Fatalf("view has %q", raw)
	}
	if raw, _ := os.ReadFile(filepath.Join(repo, "a.md")); string(raw) != "local edit" {
		t.Fatal("the user's checkout was touched")
	}
}
