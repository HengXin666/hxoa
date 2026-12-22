package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/wsync"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return string(out)
}

// originWithClone makes a bare origin with one commit on main and a client
// clone of it that has an uncommitted edit and an untracked file
func originWithClone(t *testing.T) (origin, pc string) {
	origin, pc = t.TempDir(), t.TempDir()
	run(t, origin, "git", "init", "-q", "--bare", "-b", "main")
	seed := t.TempDir()
	run(t, seed, "git", "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a v1"), 0o644)
	os.WriteFile(filepath.Join(seed, "b.txt"), []byte("b v1"), 0o644)
	run(t, seed, "git", "add", "-A")
	run(t, seed, "git", "commit", "-qm", "one")
	run(t, seed, "git", "push", "-q", origin, "main")
	run(t, pc, "git", "clone", "-q", origin, ".")
	os.WriteFile(filepath.Join(pc, "a.txt"), []byte("a edited on pc"), 0o644)
	os.WriteFile(filepath.Join(pc, "new.txt"), []byte("untracked on pc"), 0o644)
	return origin, pc
}

// The client offers what it may map; no_map and duplicate names stay home
func TestOffersSkipNoMap(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	a, _ := store.AddWorkspace("proj", t.TempDir(), false, true)
	b, _ := store.AddWorkspace("secret", t.TempDir(), false, true)
	store.AddWorkspace("dup", t.TempDir(), false, true)
	store.AddWorkspace("dup", t.TempDir(), false, true)
	off := false
	if _, err := store.PatchWorkspace(b.ID, WorkspacePatch{Map: &off}); err != nil {
		t.Fatal(err)
	}
	store.SetRemotes(a.ID, []Remote{parseRemote("origin", "git@github.com:o/r.git")}, time.Now())
	got := offersOf(store)
	if len(got) != 1 || got[0].Name != "proj" {
		t.Fatalf("offers %+v", got)
	}
}

// Hub side end to end: a client's offer becomes a placeholder; creating it
// clones nothing; the first token request fetches the client's commit with
// aged files; the client's next offer is told to sync it; the client's
// uncommitted work then lands on the hub while the client keeps its files
func TestPlaceholderLazyMirror(t *testing.T) {
	origin, pc := originWithClone(t)
	head := run(t, pc, "git", "rev-parse", "HEAD")
	s, _ := remoteServer(t)
	if err := wsync.SaveSettings(s.Store.DataDir(), wsync.Settings{Node: "vps"}); err != nil {
		t.Fatal(err)
	}
	secret, _, _ := s.Store.AddAdminToken("pc")
	offer := func() wsync.OffersReply {
		body, _ := json.Marshal(wsync.OffersReq{Node: "pc1", Offers: []wsync.Offer{{Name: "proj", Remote: origin, Branch: "main", Head: head[:40], Git: true}}})
		w, _ := adminDo(s, "POST", "/v1/admin/sync/offers", secret, string(body))
		var rep wsync.OffersReply
		json.Unmarshal(w.Body.Bytes(), &rep)
		if w.Code != 200 || !rep.OK {
			t.Fatalf("offer %d %s", w.Code, w.Body)
		}
		return rep
	}
	if rep := offer(); len(rep.Want) != 0 {
		t.Fatalf("want before use: %v", rep.Want)
	}
	_, st := adminDo(s, "GET", "/v1/admin/state", secret, "")
	phs, _ := st["placeholders"].([]any)
	if len(phs) != 1 || phs[0].(map[string]any)["name"] != "proj" {
		t.Fatalf("placeholders %v", st["placeholders"])
	}

	dir := filepath.Join(t.TempDir(), "proj")
	w, out := adminDo(s, "POST", "/v1/admin/placeholders/proj", secret, `{"path":"`+dir+`"}`)
	if w.Code != 200 {
		t.Fatalf("create %d %v", w.Code, out)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("placeholder fetched files early: %v", ents)
	}
	ws := s.Store.Workspace(out["workspace"].(map[string]any)["id"].(string))
	if ws.Mirror == nil || ws.Mirror.State != MirrorPlaceholder {
		t.Fatalf("mirror %+v", ws.Mirror)
	}
	if _, st = adminDo(s, "GET", "/v1/admin/state", secret, ""); len(st["placeholders"].([]any)) != 0 {
		t.Fatal("still a placeholder after create")
	}

	tok, _ := s.Store.AddToken(ws.ID, "agent")
	r := httptest.NewRequest("GET", "/v1/ls?path=.", nil)
	r.Header.Set("Authorization", "Bearer "+tok.Secret)
	rec := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("first use %d %s", rec.Code, rec.Body)
	}
	ws = s.Store.Workspace(ws.ID)
	if ws.Mirror.State != MirrorReady || !ws.Workers {
		t.Fatalf("after use %+v workers=%v", ws.Mirror, ws.Workers)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "a v1" {
		t.Fatalf("clone a.txt %q", b)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "b.txt")); !fi.ModTime().Equal(mirrorAged) {
		t.Fatalf("b.txt not aged: %v", fi.ModTime())
	}
	if b := (&Workspace{Path: dir}).Branch(); b != "main" {
		t.Fatalf("branch %q", b)
	}
	if rep := offer(); len(rep.Want) != 1 || rep.Want[0] != "proj" {
		t.Fatalf("want after use: %v", rep.Want)
	}

	srv := httptest.NewServer(s.AgentHandler())
	defer srv.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := s.wsync.hubReplica("proj"); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("hub replica never started: ", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	rep, err := wsync.Open(wsync.Config{Root: pc, State: t.TempDir(), Node: "pc1"})
	if err != nil {
		t.Fatal(err)
	}
	defer rep.Close()
	c := &wsync.Client{Rep: rep, Base: srv.URL, Token: secret, Name: "proj"}
	if _, _, err := c.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{"a.txt": "a edited on pc", "new.txt": "untracked on pc", "b.txt": "b v1"} {
		if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != want {
			t.Fatalf("hub %s = %q, want %q", f, b, want)
		}
		if b, _ := os.ReadFile(filepath.Join(pc, f)); string(b) != want {
			t.Fatalf("pc %s = %q, want %q", f, b, want)
		}
	}
}

// Removing a mirror workspace takes it off the hub's sync list
func TestMirrorDeleteTurnsOff(t *testing.T) {
	s, _ := remoteServer(t)
	wsync.SaveSettings(s.Store.DataDir(), wsync.Settings{Node: "vps", On: []string{"proj", "other"}})
	s.wsync.data = s.Store.DataDir()
	w, err := s.Store.AddMirror("proj", t.TempDir(), true, Mirror{State: MirrorReady})
	if err != nil {
		t.Fatal(err)
	}
	if rec := panelDo(s, "DELETE", "/api/workspaces/"+w.ID, ""); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	set, _ := wsync.LoadSettings(s.Store.DataDir())
	if set.IsOn("proj") || !set.IsOn("other") {
		t.Fatalf("on %v", set.On)
	}
}

func panelDo(s *Server, method, path, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	s.apiRoutes(mux)
	r := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	return rec
}
