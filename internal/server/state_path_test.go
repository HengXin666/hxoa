package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A workspace moves to another existing directory through the panel API, with
// no restart; a missing or taken directory is refused and nothing changes.
func TestPatchWorkspacePath(t *testing.T) {
	s, root := remoteServer(t)
	for _, d := range []string{"old", "new", "other"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	ws, _ := s.Store.AddWorkspace("w", filepath.Join(root, "old"), false, true)
	s.Store.AddWorkspace("other", filepath.Join(root, "other"), false, true)
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	h := s.AdminHandler(os.DirFS(root))
	patch := func(path string) (int, map[string]any) {
		b, _ := json.Marshal(map[string]string{"path": path})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/workspaces/"+ws.ID, strings.NewReader(string(b))))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	cur := func() string { return s.Store.Workspace(ws.ID).Path }

	for _, bad := range []string{filepath.Join(root, "missing"), filepath.Join(root, "other"), "/"} {
		if code, out := patch(bad); code != 400 || out["ok"] != false {
			t.Fatalf("%s accepted: %d %v", bad, code, out)
		}
	}
	if cur() != filepath.Join(root, "old") {
		t.Fatal("a refused move changed the path:", cur())
	}
	if code, out := patch(filepath.Join(root, "new") + "/"); code != 200 {
		t.Fatalf("move refused: %d %v", code, out)
	}
	if cur() != filepath.Join(root, "new") {
		t.Fatal("path not moved:", cur())
	}
}
