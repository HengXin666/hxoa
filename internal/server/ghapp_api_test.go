package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func ghAppCall(t *testing.T, h http.Handler, method string) (ghAppView, string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, "/api/gh-app", nil))
	if w.Code != 200 {
		t.Fatalf("%s /api/gh-app: %d %s", method, w.Code, w.Body)
	}
	var out struct {
		GhApp ghAppView `json:"gh_app"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.GhApp, w.Body.String()
}

func panelOf(t *testing.T, s *Server) http.Handler {
	t.Helper()
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	return s.AdminHandler(os.DirFS(t.TempDir()))
}

func TestPanelShowsAppWithoutSecrets(t *testing.T) {
	s := appServer(t)
	h := panelOf(t, s)
	v, raw := ghAppCall(t, h, "GET")
	if !v.Configured || v.App == nil || v.App.Slug != "hx-agent" || v.App.AppID != 42 || v.App.Bot != "hx-agent[bot]" || v.Error != "" {
		t.Fatalf("configured app: %+v", v)
	}
	if v.Token == nil || v.Token.All || len(v.Token.Repos) != 1 || v.Token.Expires.IsZero() {
		t.Fatalf("token: %+v", v.Token)
	}
	if strings.Contains(raw, testToken) || strings.Contains(raw, "PRIVATE KEY") || !strings.Contains(raw, v.App.KeyPath) {
		t.Fatalf("the panel gets the key path only, never the token or the key: %s", raw)
	}
}

func TestPanelTurnsAppOff(t *testing.T) {
	s := appServer(t)
	h := panelOf(t, s)
	v, _ := ghAppCall(t, h, "DELETE")
	if v.Configured || v.App != nil || v.Token != nil {
		t.Fatalf("off should leave no app: %+v", v)
	}
	if _, err := os.Stat(v.Path); !os.IsNotExist(err) {
		t.Fatalf("github-app.json should be gone: %v", err)
	}
	if r := s.ghAppRunFor(t.TempDir(), "", ""); r != nil {
		t.Fatalf("commands should run as the owner after off: %+v", r)
	}
	if v, _ = ghAppCall(t, h, "DELETE"); v.Configured {
		t.Fatalf("a second off is a no-op: %+v", v)
	}
}

func TestPanelShowsBrokenConfig(t *testing.T) {
	s := appServer(t)
	os.WriteFile(s.ghAppSource().Path, []byte("{"), 0o600)
	v, _ := ghAppCall(t, panelOf(t, s), "GET")
	if !v.Configured || v.App != nil || v.Error == "" {
		t.Fatalf("a broken file is configured with an error: %+v", v)
	}
}

func TestPanelSetsCoauthors(t *testing.T) {
	s := appServer(t)
	old := ghOwnerLookup
	t.Cleanup(func() { ghOwnerLookup = old })
	ghOwnerLookup = func(context.Context) (string, error) { return "Owner <1+owner@users.noreply.github.com>", nil }
	h := panelOf(t, s)
	put := func(body string) (int, ghAppView) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("PUT", "/api/gh-app/coauthors", strings.NewReader(body)))
		var out struct {
			GhApp ghAppView `json:"gh_app"`
		}
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.GhApp
	}
	if v, _ := ghAppCall(t, h, "GET"); !v.CoauthorsDefault || len(v.Coauthors) != 1 || v.Coauthors[0] != "Owner <1+owner@users.noreply.github.com>" {
		t.Fatalf("default is the owner: %+v", v)
	}
	if code, v := put(`{"coauthors":["A <a@b.c>"," B C <b@c.d> "]}`); code != 200 || v.CoauthorsDefault || strings.Join(v.Coauthors, "|") != "A <a@b.c>|B C <b@c.d>" {
		t.Fatalf("set two: %d %+v", code, v)
	}
	if r := s.ghAppRunFor(t.TempDir(), "", ""); strings.Join(r.coauthors, "|") != "A <a@b.c>|B C <b@c.d>" || r.token == "" {
		t.Fatalf("the next command credits them and still has the App: %+v", r)
	}
	if code, _ := put(`{"coauthors":["no email"]}`); code != 400 {
		t.Fatalf("a bad entry is refused: %d", code)
	}
	if code, _ := put(`{"coauthors":["A <a@b.c>\nCo-authored-by: X <x@y.z>"]}`); code != 400 {
		t.Fatalf("a newline is refused: %d", code)
	}
	if code, v := put(`{"coauthors":[]}`); code != 200 || len(v.Coauthors) != 0 || v.CoauthorsDefault {
		t.Fatalf("off: %d %+v", code, v)
	}
	if code, v := put(`{"coauthors":null}`); code != 200 || !v.CoauthorsDefault || len(v.Coauthors) != 1 {
		t.Fatalf("back to the owner: %d %+v", code, v)
	}
}
