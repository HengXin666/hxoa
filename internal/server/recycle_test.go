package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRecycle (#87): only temp connections past the handoff period go; the
// user's own, anything online, dirty or kept is never touched.
func TestRecycle(t *testing.T) {
	s, root := remoteServer(t)
	repo := filepath.Join(root, "repo")
	os.MkdirAll(repo, 0o755)
	gitInit(t, repo)
	ws, err := s.Store.AddWorkspace("repo", repo, true, true)
	if err != nil {
		t.Fatal(err)
	}
	secret, _, _ := s.Store.AddAdminToken("aioa")
	mk := func(label, body string) *Token {
		w, out := adminDo(s, "POST", "/v1/admin/workspaces/"+ws.ID+"/tokens", secret, body)
		if w.Code != 200 {
			t.Fatal(label, w.Code, w.Body.String())
		}
		id := out["token"].(map[string]any)["id"].(string)
		tok, _ := s.Store.TokenByID(id)
		if _, _, _, err := ensureWorker(ws, tok); err != nil {
			t.Fatal(err)
		}
		return tok
	}
	user := mk("me", `{"label":"me"}`)
	old := mk("agent-1", `{"label":"agent-1","temp":true}`)
	dirty := mk("agent-2", `{"label":"agent-2","temp":true}`)
	kept := mk("agent-3", `{"label":"agent-3","temp":true,"keep":true}`)
	fresh := mk("agent-4", `{"label":"agent-4","temp":true}`)
	os.WriteFile(filepath.Join(workerDir(ws, dirty), "wip.txt"), []byte("x"), 0o644)
	// orphan worktree from a token an older hxoad deleted while it was dirty
	orphan := filepath.Join(repo, ".hxoa", "workers", "gone-deadbeef")
	if _, err := git(repo, "worktree", "add", "-b", "hxoa/gone-deadbeef", orphan, "HEAD"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Add(8 * 24 * time.Hour)
	s.Store.mu.Lock()
	for _, x := range s.Store.tokens {
		if x.ID == fresh.ID {
			x.LastSeen = now.Add(-time.Hour)
		}
	}
	s.Store.mu.Unlock()

	// state shows the kind and when a temp one is due
	_, st := adminDo(s, "GET", "/v1/admin/state", secret, "")
	kinds := map[string]string{}
	for _, tv := range st["workspaces"].([]any)[0].(map[string]any)["tokens"].([]any) {
		m := tv.(map[string]any)
		kinds[m["label"].(string)] = m["kind"].(string)
		if m["label"] == "me" && m["recycle_at"] != nil {
			t.Fatal("user token has a recycle time")
		}
	}
	if kinds["me"] != "user" || kinds["agent-1"] != "temp" {
		t.Fatal("kinds", kinds)
	}

	dry := s.RecycleSweep(true, now)
	if !ok(old.ID, s) {
		t.Fatal("dry run removed a token")
	}
	_ = dry

	rep := s.RecycleSweep(false, now)
	act := map[string]string{}
	for _, it := range rep.Items {
		act[it.Label] = it.Action + ":" + it.Reason
	}
	t.Logf("report %+v", act)
	if act["agent-1"] != "recycle:" {
		t.Fatal("idle temp not recycled", act)
	}
	if act["agent-2"] != "recycle:" || act["agent-3"] != "hold:标了保留" {
		t.Fatal("holds", act)
	}
	// the dirty one went only after its work was archived, and comes back from the archive
	var ref string
	for _, it := range rep.Items {
		if it.Label == "agent-2" {
			ref = it.Archive
		}
	}
	if ref == "" {
		t.Fatal("dirty worktree removed without an archive")
	}
	back := filepath.Join(root, "back")
	if _, err := git(repo, "worktree", "add", "--detach", back, ref); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(back, "wip.txt")); string(b) != "x" {
		t.Fatal("archive lost wip.txt", string(b))
	}
	if _, in := act["me"]; in {
		t.Fatal("user token was considered")
	}
	if _, in := act["agent-4"]; in {
		t.Fatal("fresh temp considered")
	}
	if tk, _ := s.Store.TokenByID(old.ID); tk != nil {
		t.Fatal("old still there")
	}
	for _, id := range []string{user.ID, kept.ID, fresh.ID} {
		if tk, _ := s.Store.TokenByID(id); tk == nil {
			t.Fatal("removed", id)
		}
	}
	if _, err := os.Stat(workerDir(ws, old)); !os.IsNotExist(err) {
		t.Fatal("worktree of recycled token left", err)
	}
	if _, err := os.Stat(workerDir(ws, user)); err != nil {
		t.Fatal("user worktree touched")
	}
	// orphan worktree (no token owns it) past the handoff period goes too
	if act["gone-deadbeef"] != "recycle:" {
		t.Fatal("orphan worktree not recycled", act)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("orphan dir left", err)
	}
	if _, err := os.Stat(repo); err != nil {
		t.Fatal("user workspace touched")
	}
}

func ok(id string, s *Server) bool { tk, _ := s.Store.TokenByID(id); return tk != nil }

func TestRecycleTempWorkspace(t *testing.T) {
	s, root := remoteServer(t)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	os.MkdirAll(filepath.Join(root, "a"), 0o755)
	os.MkdirAll(filepath.Join(root, "b"), 0o755)
	_, out := adminDo(s, "POST", "/v1/admin/workspaces", secret, `{"name":"a","path":"`+filepath.Join(root, "a")+`","temp":true}`)
	a := out["workspace"].(map[string]any)["id"].(string)
	_, out = adminDo(s, "POST", "/v1/admin/workspaces", secret, `{"name":"b","path":"`+filepath.Join(root, "b")+`"}`)
	b := out["workspace"].(map[string]any)["id"].(string)
	rep := s.RecycleSweep(false, time.Now().Add(8*24*time.Hour))
	if s.Store.Workspace(a) != nil || s.Store.Workspace(b) == nil {
		t.Fatal("temp workspace kept or user workspace removed", rep.Items)
	}
	if _, err := os.Stat(filepath.Join(root, "a")); err != nil {
		t.Fatal("files of a temp workspace deleted")
	}
	if rep.UserWorkspaces != 1 {
		t.Fatal("count", rep.UserWorkspaces)
	}
	// setting and api
	if w, _ := adminDo(s, "PATCH", "/v1/admin/recycle", secret, `{"idle_hours":48}`); w.Code != 200 || s.Store.Recycle().IdleHours != 48 {
		t.Fatal("patch recycle", w.Code)
	}
	if w, out := adminDo(s, "GET", "/v1/admin/recycle", secret, ""); w.Code != 200 || out["idle_hours"].(float64) != 48 {
		t.Fatal("get recycle", w.Code, out)
	}
}
