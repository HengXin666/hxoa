package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func remoteServer(t *testing.T) (*Server, string) {
	t.Helper()
	store, err := OpenStore(syncDataDir(t))
	if err != nil {
		t.Fatal(err)
	}
	tun := NewTunnelManager(store, "127.0.0.1:7070", "https://hx.example", "")
	return &Server{Store: store, Tunnel: tun}, t.TempDir()
}

// syncDataDir is a data dir for a test Server. The sync loop (startSync)
// never stops and can still be writing sync/ when the test ends, which makes
// t.TempDir's cleanup fail with "directory not empty"; this one retries.
func syncDataDir(t *testing.T) string {
	d, err := os.MkdirTemp("", "hxoad-data-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 50 && os.RemoveAll(d) != nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return d
}

func adminDo(s *Server, method, path, token, body string) (*httptest.ResponseRecorder, map[string]any) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.9:1234"
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func TestRemoteAdmin(t *testing.T) {
	s, root := remoteServer(t)
	if w, _ := adminDo(s, "GET", "/v1/admin/state", "", ""); w.Code != 401 {
		t.Fatal("no token", w.Code)
	}
	secret, a, err := s.Store.AddAdminToken("aioa")
	if err != nil || !strings.HasPrefix(secret, adminSecretPre) || a.Hash == "" {
		t.Fatal(err, secret)
	}
	raw, _ := os.ReadFile(filepath.Join(s.Store.DataDir(), "state.json"))
	if strings.Contains(string(raw), secret) {
		t.Fatal("secret stored in plain text")
	}
	if w, out := adminDo(s, "GET", "/v1/admin/hello", secret, ""); w.Code != 200 || out["admin"] != "aioa" {
		t.Fatal("hello", w.Code, out)
	}
	if w, _ := adminDo(s, "GET", "/admin/v1/hello", secret, ""); w.Code != 200 {
		t.Fatal("2.4.0 alias", w.Code)
	}
	if w, _ := adminDo(s, "POST", "/v1/admin/mkdir", secret, `{"parent":"`+root+`","name":"proj"}`); w.Code != 200 {
		t.Fatal("mkdir", w.Code, w.Body.String())
	}
	w, out := adminDo(s, "POST", "/v1/admin/workspaces", secret, `{"name":"p","path":"`+filepath.Join(root, "proj")+`","exec":false}`)
	if w.Code != 200 {
		t.Fatal("add workspace", w.Code, w.Body.String())
	}
	wsID := out["workspace"].(map[string]any)["id"].(string)
	w, out = adminDo(s, "POST", "/v1/admin/workspaces/"+wsID+"/tokens", secret, `{"label":"hark"}`)
	if w.Code != 200 || !strings.Contains(out["prompt"].(string), "https://hx.example") {
		t.Fatal("token", w.Code, out)
	}
	tokID := out["token"].(map[string]any)["id"].(string)
	if w, out := adminDo(s, "GET", "/v1/admin/tokens/"+tokID+"/prompt", secret, ""); w.Code != 200 || out["prompt"] == "" {
		t.Fatal("prompt", w.Code)
	}
	for _, p := range [][2]string{{"POST", "/v1/admin/admin-tokens"}, {"POST", "/v1/admin/tunnel/token"}, {"POST", "/v1/admin/account"}, {"GET", "/v1/admin/admin-tokens"}} {
		if w, _ := adminDo(s, p[0], p[1], secret, `{}`); w.Code != 403 {
			t.Fatal("should be refused", p, w.Code)
		}
	}
	if w, _ := adminDo(s, "DELETE", "/v1/admin/tokens/"+tokID, secret, ""); w.Code != 200 {
		t.Fatal("delete token", w.Code)
	}
	if w, _ := adminDo(s, "DELETE", "/v1/admin/workspaces/"+wsID, secret, ""); w.Code != 200 {
		t.Fatal("delete ws", w.Code)
	}
	s.Store.DeleteAdminToken(a.ID)
	if w, _ := adminDo(s, "GET", "/v1/admin/state", secret, ""); w.Code != 401 {
		t.Fatal("revoked token still works", w.Code)
	}
}

func TestRemoteAdminLockout(t *testing.T) {
	s, _ := remoteServer(t)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	for i := 0; i < remoteFailLimit; i++ {
		adminDo(s, "GET", "/v1/admin/state", "hxadm_wrong", "")
	}
	if w, _ := adminDo(s, "GET", "/v1/admin/state", secret, ""); w.Code != 429 {
		t.Fatal("expected lockout", w.Code)
	}
}

func TestRemoteTokenScope(t *testing.T) {
	s, root := remoteServer(t)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	os.MkdirAll(filepath.Join(root, "proj"), 0o755)
	_, out := adminDo(s, "POST", "/v1/admin/workspaces", secret, `{"name":"p","path":"`+filepath.Join(root, "proj")+`"}`)
	wsID := out["workspace"].(map[string]any)["id"].(string)
	if w, _ := adminDo(s, "POST", "/v1/admin/workspaces/"+wsID+"/tokens", secret, `{"label":"bad","paths":["../etc"]}`); w.Code != 400 {
		t.Fatal(".. accepted", w.Code)
	}
	w, out := adminDo(s, "POST", "/v1/admin/workspaces/"+wsID+"/tokens", secret, `{"label":"bot","paths":["docs/","/src/a","docs/x"," "],"ro":true}`)
	if w.Code != 200 {
		t.Fatal("create", w.Code, w.Body.String())
	}
	tok := out["token"].(map[string]any)
	tokID := tok["id"].(string)
	if tok["ro"] != true || len(tok["paths"].([]any)) != 2 || tok["paths"].([]any)[0] != "docs" || tok["paths"].([]any)[1] != "src/a" {
		t.Fatal("scope not kept", tok)
	}
	got, _ := s.Store.TokenByID(tokID)
	if !got.RO || len(got.Paths) != 2 {
		t.Fatal("store", got)
	}
	// PATCH changes only what it names
	if w, out := adminDo(s, "PATCH", "/v1/admin/tokens/"+tokID, secret, `{"ro":false}`); w.Code != 200 || out["token"].(map[string]any)["secret"] != nil {
		t.Fatal("patch ro", w.Code, out)
	}
	if got, _ = s.Store.TokenByID(tokID); got.RO || len(got.Paths) != 2 {
		t.Fatal("patch ro touched paths", got)
	}
	if w, _ := adminDo(s, "PATCH", "/v1/admin/tokens/"+tokID, secret, `{"paths":[],"pstack":"off"}`); w.Code != 200 {
		t.Fatal("patch paths", w.Code)
	}
	if got, _ = s.Store.TokenByID(tokID); got.Paths != nil || got.Pstack != PstackOff {
		t.Fatal("patch paths/pstack", got)
	}
	if w, _ := adminDo(s, "PATCH", "/v1/admin/tokens/"+tokID, secret, `{"paths":["a/../.."]}`); w.Code != 400 {
		t.Fatal("patch ..", w.Code)
	}
	if w, _ := adminDo(s, "PATCH", "/v1/admin/tokens/ffff", secret, `{"ro":true}`); w.Code != 404 {
		t.Fatal("patch missing", w.Code)
	}
}

// Remote admin reads state without connection secrets; the local panel
// still gets them.
func TestRemoteStateHasNoSecrets(t *testing.T) {
	s, root := remoteServer(t)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	ws, err := s.Store.AddWorkspace("p", root, false, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := s.Store.AddToken(ws.ID, "hark")
	w, out := adminDo(s, "GET", "/v1/admin/state", secret, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), tok.Secret) || strings.Contains(w.Body.String(), `"secret"`) {
		t.Fatalf("remote state leaks secrets: %d %s", w.Code, w.Body.String())
	}
	got := out["workspaces"].([]any)[0].(map[string]any)["tokens"].([]any)[0].(map[string]any)
	if got["id"] != tok.ID || got["label"] != "hark" {
		t.Fatal("token missing from remote state", got)
	}
	mux := http.NewServeMux()
	s.apiRoutes(mux)
	lw := httptest.NewRecorder()
	mux.ServeHTTP(lw, httptest.NewRequest("GET", "/api/state", nil))
	if !strings.Contains(lw.Body.String(), tok.Secret) {
		t.Fatal("local panel lost the secret")
	}
}

func TestRemoteObserve(t *testing.T) {
	s, _ := remoteServer(t)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	if w, out := adminDo(s, "GET", "/v1/admin/observe", secret, ""); w.Code != 200 || out["sessions"] == nil {
		t.Fatal("observe", w.Code, w.Body.String())
	}
	if w, _ := adminDo(s, "POST", "/v1/admin/observe/baseline", secret, "{}"); w.Code != 403 {
		t.Fatal("baseline reachable remotely", w.Code)
	}
}

// Remote admin (HX-AIOA's hxoa plugin) reads the copy hint switch and the git
// remotes from the state, and turns the switch off and on.
func TestRemoteCopyHint(t *testing.T) {
	s, root := remoteServer(t)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	ws, err := s.Store.AddWorkspace("p", root, false, true)
	if err != nil {
		t.Fatal(err)
	}
	host := os.Getenv("HXOA_TEST_REMOTE_HOST")
	if host == "" {
		host = "git.example.com"
	}
	s.Store.SetRemotes(ws.ID, []Remote{{Name: "origin", URL: "git@" + host + ":t/r.git", Host: host, Path: "t/r"}}, time.Now())
	tok, _ := s.Store.AddToken(ws.ID, "hark")
	state := func() map[string]any {
		t.Helper()
		w, out := adminDo(s, "GET", "/v1/admin/state", secret, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return out["workspaces"].([]any)[0].(map[string]any)
	}
	got := state()
	if _, set := got["no_copy_hint"]; set {
		t.Fatal("copy hint off by default", got)
	}
	if rs, _ := got["remotes"].([]any); len(rs) != 1 || rs[0].(map[string]any)["host"] != host {
		t.Fatal("remotes missing from remote state", got)
	}
	for _, on := range []bool{false, true} {
		body := `{"copy_hint":false}`
		if on {
			body = `{"copy_hint":true}`
		}
		if w, _ := adminDo(s, "PATCH", "/v1/admin/workspaces/"+ws.ID, secret, body); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if off, _ := state()["no_copy_hint"].(bool); off == on {
			t.Fatalf("copy_hint=%v not stored", on)
		}
		p := s.Prompt(s.Store.Workspace(ws.ID), tok)
		if strings.Contains(p, "hxoa pull <空目录>") != on || !strings.Contains(p, "--login "+tok.Secret) {
			t.Fatalf("copy_hint=%v prompt:\n%s", on, p)
		}
	}
}
