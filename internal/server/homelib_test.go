package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Home libraries are registered explicitly; only they can be linked as a
// project's home repo, and the rules keep them leaves.
func TestHomeLibRegistration(t *testing.T) {
	s, root := remoteServer(t)
	for _, d := range []string{"lib", "proj", "plain"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	lib, err := s.Store.AddWorkspaceKind("lib", filepath.Join(root, "lib"), false, true, true)
	if err != nil || !lib.HomeLib {
		t.Fatal("register", lib, err)
	}
	proj, _ := s.Store.AddWorkspace("proj", filepath.Join(root, "proj"), false, true)
	plain, _ := s.Store.AddWorkspace("plain", filepath.Join(root, "plain"), false, true)
	str := func(v string) *string { return &v }
	yes, no := true, false

	if _, err := s.Store.PatchWorkspace(proj.ID, WorkspacePatch{Home: str(plain.ID)}); err == nil || !strings.Contains(err.Error(), "还不是 home 库") {
		t.Fatal("linked an unregistered workspace:", err)
	}
	if _, err := s.Store.PatchWorkspace(proj.ID, WorkspacePatch{Home: str(lib.ID)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.PatchWorkspace(lib.ID, WorkspacePatch{HomeLib: &no}); err == nil || !strings.Contains(err.Error(), "proj") {
		t.Fatal("unregistered a home library still in use:", err)
	}
	if _, err := s.Store.PatchWorkspace(proj.ID, WorkspacePatch{HomeLib: &yes}); err == nil {
		t.Fatal("a project with a home repo became a home library")
	}
	if _, err := s.Store.PatchWorkspace(lib.ID, WorkspacePatch{Home: str(lib.ID)}); err == nil {
		t.Fatal("home library linked to a home repo")
	}
	// an existing workspace can be registered, then linked
	if w, err := s.Store.PatchWorkspace(plain.ID, WorkspacePatch{HomeLib: &yes}); err != nil || !w.HomeLib {
		t.Fatal(w, err)
	}
	if _, err := s.Store.PatchWorkspace(proj.ID, WorkspacePatch{Home: str(plain.ID)}); err != nil {
		t.Fatal("switch home:", err)
	}
	if w, err := s.Store.PatchWorkspace(lib.ID, WorkspacePatch{HomeLib: &no}); err != nil || w.HomeLib {
		t.Fatal("unregister unused home library:", w, err)
	}

	// the panel API takes home_lib on create and patch
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	h := s.AdminHandler(os.DirFS(root))
	os.MkdirAll(filepath.Join(root, "lib2"), 0o755)
	do := func(method, path, body string) map[string]any {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	out := do("POST", "/api/workspaces", `{"path":"`+filepath.Join(root, "lib2")+`","home_lib":true}`)
	wsOut, _ := out["workspace"].(map[string]any)
	if out["ok"] != true || wsOut["home_lib"] != true {
		t.Fatal("POST home_lib", out)
	}
	if out := do("PATCH", "/api/workspaces/"+proj.ID, `{"home":"`+wsOut["id"].(string)+`"}`); out["ok"] != true {
		t.Fatal("PATCH home", out)
	}
	if out := do("PATCH", "/api/workspaces/"+wsOut["id"].(string), `{"home_lib":false}`); out["ok"] == true {
		t.Fatal("PATCH unregistered a home library in use", out)
	}
}

// State from before 2.10.0 has no home_lib: a workspace some project links
// as home becomes a registered home library on load, and stays one.
func TestHomeLibMigration(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := map[string]any{
		"workspaces": []map[string]any{
			{"id": "aa", "name": "home", "path": "/x/home", "created": now},
			{"id": "bb", "name": "proj", "path": "/x/proj", "home": "aa", "created": now.Add(time.Second)},
			{"id": "cc", "name": "other", "path": "/x/other", "created": now.Add(2 * time.Second)},
		},
		"tokens": []any{},
	}
	raw, _ := json.Marshal(old)
	os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Workspace("aa").HomeLib || s.Workspace("bb").HomeLib || s.Workspace("cc").HomeLib {
		t.Fatal("migration", s.Workspace("aa"), s.Workspace("bb"), s.Workspace("cc"))
	}
	if s.Workspace("bb").Home != "aa" {
		t.Fatal("link lost")
	}
	saved, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if !strings.Contains(string(saved), `"home_lib": true`) {
		t.Fatal("migration not saved:\n" + string(saved))
	}
	s2, _ := OpenStore(dir)
	if !s2.Workspace("aa").HomeLib {
		t.Fatal("not kept after reload")
	}
}
