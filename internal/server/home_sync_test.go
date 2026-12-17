package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// homeRepos makes an upstream and a clone of it on main with one commit.
func homeRepos(t *testing.T) (up, repo string, run func(dir string, args ...string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	d := t.TempDir()
	up, repo = filepath.Join(d, "up"), filepath.Join(d, "repo")
	run = func(dir string, args ...string) {
		t.Helper()
		args = append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)
		if out, err := git(dir, args...); err != nil {
			t.Fatal(args, out)
		}
	}
	os.MkdirAll(up, 0o755)
	run(up, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(up, "a.md"), []byte("a1\n"), 0o644)
	os.WriteFile(filepath.Join(up, "b.md"), []byte("b1\n"), 0o644)
	run(up, "add", ".")
	run(up, "commit", "-qm", "1")
	run(d, "clone", "-q", up, repo)
	run(repo, "config", "user.name", "t")
	run(repo, "config", "user.email", "t@t")
	return
}

func read(t *testing.T, p string) string {
	raw, _ := os.ReadFile(p)
	return string(raw)
}

func TestHomeSyncKeepsLocalWorkAndCatchesUp(t *testing.T) {
	up, repo, run := homeRepos(t)
	os.WriteFile(filepath.Join(repo, "c.md"), []byte("mine\n"), 0o644)
	run(repo, "add", "c.md")
	run(repo, "commit", "-qm", "local")
	os.WriteFile(filepath.Join(repo, "b.md"), []byte("b uncommitted\n"), 0o644)
	os.WriteFile(filepath.Join(up, "a.md"), []byte("a2\n"), 0o644)
	run(up, "commit", "-qam", "2")
	st := syncHome(repo)
	if st.Error != "" || st.Skip != "" || st.Behind != 0 || st.Ahead != 1 {
		t.Fatalf("%+v", st)
	}
	if read(t, filepath.Join(repo, "a.md")) != "a2\n" || read(t, filepath.Join(repo, "b.md")) != "b uncommitted\n" || read(t, filepath.Join(repo, "c.md")) != "mine\n" {
		t.Fatal("lost local work or did not catch up")
	}
}

func TestHomeSyncConflictAbortsAndReports(t *testing.T) {
	up, repo, run := homeRepos(t)
	os.WriteFile(filepath.Join(repo, "a.md"), []byte("local\n"), 0o644)
	run(repo, "commit", "-qam", "local")
	os.WriteFile(filepath.Join(up, "a.md"), []byte("remote\n"), 0o644)
	run(up, "commit", "-qam", "2")
	st := syncHome(repo)
	if st.Error == "" || midOperation(repo) != "" {
		t.Fatalf("conflict not reported or left mid-rebase: %+v", st)
	}
	if read(t, filepath.Join(repo, "a.md")) != "local\n" || !strings.Contains(homeSyncNote(st), "HX-Home 主线同步失败") {
		t.Fatal("local commit lost or no notice")
	}
}

func TestHomeSyncOnlyOnMain(t *testing.T) {
	_, repo, run := homeRepos(t)
	run(repo, "switch", "-q", "-c", "feat/x")
	if st := syncHome(repo); st.Skip == "" || st.Error != "" {
		t.Fatalf("%+v", st)
	}
}

func TestHomeSyncDirtyConflictKeepsEdit(t *testing.T) {
	up, repo, run := homeRepos(t)
	os.WriteFile(filepath.Join(repo, "a.md"), []byte("dirty\n"), 0o644)
	os.WriteFile(filepath.Join(up, "a.md"), []byte("remote\n"), 0o644)
	run(up, "commit", "-qam", "2")
	st := syncHome(repo)
	if read(t, filepath.Join(repo, "a.md")) != "dirty\n" || st.Error == "" || st.Behind != 1 {
		t.Fatalf("dirty file touched or not reported: %+v", st)
	}
}
