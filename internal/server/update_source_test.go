package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fakeCheckout makes an upstream repo shaped like hxoa and a clone of it.
func fakeCheckout(t *testing.T) (up, clone string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	up = filepath.Join(root, "up")
	clone = filepath.Join(root, "clone")
	for _, d := range []string{"web/ui", "internal/server"} {
		os.MkdirAll(filepath.Join(up, d), 0o755)
	}
	os.WriteFile(filepath.Join(up, "go.mod"), []byte(moduleLine+"\n\ngo 1.22\n"), 0o644)
	os.WriteFile(filepath.Join(up, "web/ui/package.json"), []byte("{}\n"), 0o644)
	os.WriteFile(filepath.Join(up, "internal/server/agent.go"), []byte("package server\n\nconst ServerVersion = \"hxoad/9.0.0\"\n"), 0o644)
	mustGit(t, up, "init", "-q", "-b", "main")
	mustGit(t, up, "add", "-A")
	mustGit(t, up, "commit", "-qm", "init")
	mustGit(t, root, "clone", "-q", up, clone)
	return up, clone
}

func TestSourceStatus(t *testing.T) {
	up, clone := fakeCheckout(t)
	if _, err := checkSourceDir(clone); err != nil {
		t.Fatal(err)
	}
	if _, err := checkSourceDir(t.TempDir()); err == nil {
		t.Fatal("accepted a dir that is not hxoa")
	}
	u := &Updater{DataDir: t.TempDir()}

	si := u.sourceStatus(context.Background(), clone, "setting", true)
	if si.Error != "" || si.Behind != 0 || si.Ahead != 0 || !si.Ready || si.Upstream != "origin/main" || si.HeadVersion != "hxoad/9.0.0" {
		t.Fatalf("clean, up to date: %+v", si)
	}

	// two new upstream commits: behind 2, listed, ready to pull
	for i, msg := range []string{"one", "two"} {
		os.WriteFile(filepath.Join(up, "f.txt"), []byte(msg), 0o644)
		if i == 1 {
			os.WriteFile(filepath.Join(up, "internal/server/agent.go"), []byte("package server\n\nconst ServerVersion = \"hxoad/9.1.0\"\n"), 0o644)
		}
		mustGit(t, up, "add", "-A")
		mustGit(t, up, "commit", "-qm", msg)
	}
	u.fetched = nil
	si = u.sourceStatus(context.Background(), clone, "setting", true)
	if si.Behind != 2 || len(si.Commits) != 2 || si.Commits[0].Subject != "two" || !si.Ready || si.UpstreamVersion != "hxoad/9.1.0" {
		t.Fatalf("behind: %+v", si)
	}

	// local changes: refused, with the files listed
	os.WriteFile(filepath.Join(clone, "go.mod"), []byte(moduleLine+"\n// local\n"), 0o644)
	si = u.sourceStatus(context.Background(), clone, "setting", false)
	if si.Ready || len(si.Dirty) == 0 || !strings.Contains(si.Reason, "未提交") {
		t.Fatalf("dirty: %+v", si)
	}

	// a local commit on top of an old base: diverged, refused
	mustGit(t, clone, "commit", "-qam", "local")
	si = u.sourceStatus(context.Background(), clone, "setting", false)
	if si.Ready || si.Ahead != 1 || si.Behind != 2 || !strings.Contains(si.Reason, "分叉") {
		t.Fatalf("diverged: %+v", si)
	}
}

// The update area is panel only: neither the agent API nor remote admin
// tokens reach it.
func TestUpdateRoutesPanelOnly(t *testing.T) {
	s, root := remoteServer(t)
	s.Update = &Updater{DataDir: s.Store.DataDir(), Store: s.Store}
	secret, _, _ := s.Store.AddAdminToken("aioa")
	for _, p := range []string{"update", "update/job", "restart", "update/source"} {
		for _, m := range []string{"GET", "POST"} {
			if w, _ := adminDo(s, m, "/v1/admin/"+p, secret, "{}"); w.Code != 403 && w.Code != 404 {
				t.Fatalf("remote %s %s: %d", m, p, w.Code)
			}
		}
	}

	// the panel reports source mode for a configured checkout
	_, clone := fakeCheckout(t)
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	h := s.AdminHandler(os.DirFS(root))
	do := func(method, path, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, _ := do("POST", "/api/update/source", `{"dir":"`+root+`"}`); code != 400 {
		t.Fatal("accepted a non-hxoa source dir", code)
	}
	code, out := do("POST", "/api/update/source", `{"dir":"`+clone+`"}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	t.Setenv("HXOA_SOURCE_DIR", "")
	_, out = do("GET", "/api/update?fetch=1", "")
	up := out["update"].(map[string]any)
	src, _ := up["source"].(map[string]any)
	if up["mode"] != "source" || src == nil || src["behind"] != float64(0) || src["from"] != "setting" || src["dir"] != clone {
		t.Fatalf("update status: %+v", up)
	}
	if s.Store.UpdateConfig().SourceDir != clone {
		t.Fatal("setting not stored")
	}
}

// A job that was restarting when the process exec'ed is reported done by
// the new process; one cut off mid-way is reported failed.
func TestUpdateJobSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	u := &Updater{DataDir: dir}
	u.job = &UpdateJob{ID: "j1", Kind: "source", State: "running", From: "hxoad/2.9.0", Started: time.Now(), Log: []string{}}
	u.loaded = true
	u.finish("restarting", "hxoad/2.10.0", nil)

	u2 := &Updater{DataDir: dir}
	j := u2.Job()
	if j == nil || j.State != "done" || j.To != ServerVersion || j.Ended.IsZero() {
		t.Fatalf("after restart: %+v", j)
	}

	u3 := &Updater{DataDir: dir}
	u3.loaded = true
	u3.job = &UpdateJob{ID: "j2", State: "running", Log: []string{}}
	u3.saveJobLocked()
	if j := (&Updater{DataDir: dir}).Job(); j.State != "failed" {
		t.Fatalf("cut off: %+v", j)
	}
}

func TestBuiltAfter(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.WriteFile(a, nil, 0o644)
	os.WriteFile(b, nil, 0o644)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(b, old, old)
	if !builtAfter(a, b) || builtAfter(b, a) || builtAfter(a, filepath.Join(dir, "none")) {
		t.Fatal("builtAfter")
	}
}
