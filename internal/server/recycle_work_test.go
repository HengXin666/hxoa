package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gitAt runs git with the committer clock set, so reflog entries carry that time.
func gitAt(t *testing.T, dir string, at time.Time, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	d := at.Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+d, "GIT_AUTHOR_DATE="+d,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(args, string(out))
	}
}

func orphanTree(t *testing.T, repo, name string) string {
	t.Helper()
	p := filepath.Join(repo, ".hxoa", "workers", name)
	if _, err := git(repo, "worktree", "add", "-b", "hxoa/"+name, p, "HEAD"); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRecycleIdleSignal (#97): the directory's mtime never says a tree is
// unused; a recent commit, a recently changed file, a process inside or a
// nested worktree keep it, and an unused one with work is archived first.
func TestRecycleIdleSignal(t *testing.T) {
	s, root := remoteServer(t)
	repo := filepath.Join(root, "repo")
	os.MkdirAll(repo, 0o755)
	gitInit(t, repo)
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("node_modules\n.env\n"), 0o644)
	gitAt(t, repo, time.Now(), "add", ".gitignore")
	gitAt(t, repo, time.Now(), "commit", "-qm", "ignore")
	if _, err := s.Store.AddWorkspace("repo", repo, true, true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(8 * 24 * time.Hour)

	committed := orphanTree(t, repo, "committed-1")
	os.WriteFile(filepath.Join(committed, "a.txt"), []byte("a"), 0o644)
	gitAt(t, committed, now.Add(-time.Hour), "add", "a.txt")
	gitAt(t, committed, now.Add(-time.Hour), "commit", "-qm", "recent")

	edited := orphanTree(t, repo, "edited-1")
	os.WriteFile(filepath.Join(edited, "wip.txt"), []byte("w"), 0o644)
	os.Chtimes(filepath.Join(edited, "wip.txt"), now.Add(-time.Hour), now.Add(-time.Hour))

	busy := orphanTree(t, repo, "busy-1")
	sleep := exec.Command("sleep", "30")
	sleep.Dir = busy
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	defer sleep.Process.Kill()

	outer := orphanTree(t, repo, "outer-1")
	if _, err := git(repo, "worktree", "add", "--detach", filepath.Join(outer, ".wt", "inner"), "HEAD"); err != nil {
		t.Fatal(err)
	}

	old := orphanTree(t, repo, "old-1")
	os.WriteFile(filepath.Join(old, "README"), []byte("changed"), 0o644)
	os.WriteFile(filepath.Join(old, "new.txt"), []byte("new"), 0o644)
	os.WriteFile(filepath.Join(old, ".env"), []byte("SECRET=1"), 0o600)
	os.MkdirAll(filepath.Join(old, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(old, "node_modules", "x", "i.js"), []byte("1"), 0o644)
	for _, f := range []string{"README", "new.txt", ".env"} {
		os.Chtimes(filepath.Join(old, f), now.Add(-180*time.Hour), now.Add(-180*time.Hour))
	}

	act := func(rep *RecycleReport) map[string]RecycleItem {
		m := map[string]RecycleItem{}
		for _, it := range rep.Items {
			m[it.Label] = it
		}
		return m
	}
	dry := act(s.RecycleSweep(true, now))
	if _, in := dry["committed-1"]; in {
		t.Fatal("recent commit ignored", dry)
	}
	if _, in := dry["edited-1"]; in {
		t.Fatal("recent edit ignored", dry)
	}
	if dry["busy-1"].Reason != "目录里有进程在跑" || dry["outer-1"].Reason != "里面还套着工作树" {
		t.Fatal("guards", dry)
	}
	if it := dry["old-1"]; it.Action != "recycle" || !strings.HasPrefix(it.Archive, "refs/hxoa/archive/old-1-") {
		t.Fatal("old not planned with an archive", it)
	}
	if _, err := git(repo, "show-ref", "--verify", dry["old-1"].Archive); err == nil {
		t.Fatal("dry run wrote an archive")
	}

	got := act(s.RecycleSweep(false, now))
	ref := got["old-1"].Archive
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old left", err)
	}
	for _, p := range []string{committed, edited, busy, outer} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("removed", p)
		}
	}
	back := filepath.Join(root, "back")
	if _, err := git(repo, "worktree", "add", "--detach", back, ref); err != nil {
		t.Fatal(err)
	}
	tarball := filepath.Join(repo, ".hxoa", "archive", strings.TrimPrefix(ref, "refs/hxoa/archive/")+".tar.gz")
	if out, err := exec.Command("tar", "-xzf", tarball, "-C", back).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	for f, want := range map[string]string{"README": "changed", "new.txt": "new", ".env": "SECRET=1"} {
		if b, _ := os.ReadFile(filepath.Join(back, f)); string(b) != want {
			t.Fatalf("%s restored as %q", f, b)
		}
	}
	if _, err := os.Stat(filepath.Join(back, "node_modules")); !os.IsNotExist(err) {
		t.Fatal("node_modules archived")
	}
}

// TestRecycleFilesStage (#97): with files_hours below the handoff period an
// idle temp connection loses its worktree files first and keeps its token and
// branch; the next request rebuilds the worktree from the branch.
func TestRecycleFilesStage(t *testing.T) {
	s, root := remoteServer(t)
	repo := filepath.Join(root, "repo")
	os.MkdirAll(repo, 0o755)
	gitInit(t, repo)
	ws, _ := s.Store.AddWorkspace("repo", repo, true, true)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	_, out := adminDo(s, "POST", "/v1/admin/workspaces/"+ws.ID+"/tokens", secret, `{"label":"agent-9","temp":true}`)
	tok, _ := s.Store.TokenByID(out["token"].(map[string]any)["id"].(string))
	dir, _, _, err := ensureWorker(ws, tok)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("w"), 0o644)
	gitAt(t, dir, time.Now(), "add", "wip.txt")
	gitAt(t, dir, time.Now(), "commit", "-qm", "work")
	if w, _ := adminDo(s, "PATCH", "/v1/admin/recycle", secret, `{"files_hours":72}`); w.Code != 200 {
		t.Fatal("patch", w.Code)
	}
	now := time.Now().Add(4 * 24 * time.Hour)
	rep := s.RecycleSweep(false, now)
	if len(rep.Items) != 1 || rep.Items[0].Kind != "files" || rep.Items[0].Action != "recycle" {
		t.Fatal("files stage", rep.Items)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("files left")
	}
	if tk, _ := s.Store.TokenByID(tok.ID); tk == nil {
		t.Fatal("token went in the files stage")
	}
	if d2, _, _, err := ensureWorker(ws, tok); err != nil || d2 != dir {
		t.Fatal("rebuild", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "wip.txt")); string(b) != "w" {
		t.Fatal("branch work lost")
	}
	// past the handoff period the connection goes too
	rep = s.RecycleSweep(false, time.Now().Add(8*24*time.Hour))
	if tk, _ := s.Store.TokenByID(tok.ID); tk != nil {
		t.Fatal("token kept past handoff", rep.Items)
	}
}

// TestArchiveSkipsGenerated: ignored files a generator writes (a postinstall
// codegen with a "不要手改" or "DO NOT EDIT" header) are not someone's work, so
// a tree holding only those needs no archive; an unmarked ignored file in the
// same directory still is archived.
func TestArchiveSkipsGenerated(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	os.MkdirAll(repo, 0o755)
	gitInit(t, repo)
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("gen.ts\nprivate/\n.env\n"), 0o644)
	gitAt(t, repo, time.Now(), "add", ".gitignore")
	gitAt(t, repo, time.Now(), "commit", "-qm", "ignore")
	w := orphanTree(t, repo, "clean-1")
	os.WriteFile(filepath.Join(w, "gen.ts"), []byte("// 由 tools/private-plugins.ts 生成 (#207), 不要手改, 不进仓库\nexport const A = [];\n"), 0o644)
	os.MkdirAll(filepath.Join(w, "private"), 0o755)
	os.WriteFile(filepath.Join(w, "private", "registry.ts"), []byte("// Code generated by gen. DO NOT EDIT.\n"), 0o644)
	if ref, err := archiveWork(repo, w, "clean-1", time.Now(), true); err != nil || ref != "" {
		t.Fatalf("generated files made an archive: %q %v", ref, err)
	}
	os.WriteFile(filepath.Join(w, "private", "notes.txt"), []byte("mine"), 0o644)
	os.WriteFile(filepath.Join(w, ".env"), []byte("SECRET=1"), 0o600)
	keep, _, err := keptIgnored(w)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(keep, ",")
	if !strings.Contains(got, ".env") || !strings.Contains(got, "private") || strings.Contains(got, "gen.ts") {
		t.Fatalf("kept %s", got)
	}
}
