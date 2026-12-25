package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestStateLegacyAgentKind (#124): an AIOA agent-N token minted before temp
// shows as temp with no recycle time, and so does its paired home token; a
// user-labelled one stays the user's
func TestStateLegacyAgentKind(t *testing.T) {
	s, root := remoteServer(t)
	secret, _, _ := s.Store.AddAdminToken("aioa")
	for _, n := range []string{"repo", "home"} {
		os.MkdirAll(filepath.Join(root, n), 0o755)
	}
	ws, _ := s.Store.AddWorkspace("repo", filepath.Join(root, "repo"), false, false)
	home, _ := s.Store.AddWorkspace("home", filepath.Join(root, "home"), false, false)
	now := time.Now()
	s.Store.mu.Lock()
	add := func(t *Token) { s.Store.tokens[t.Secret] = t }
	add(&Token{ID: "a11", Secret: "hx_a11", Workspace: ws.ID, Label: "agent-11", Created: now, Home: "h11"})
	add(&Token{ID: "h11", Secret: "hx_h11", Workspace: home.ID, Label: "agent-11", Created: now, Auto: true})
	add(&Token{ID: "me", Secret: "hx_me", Workspace: ws.ID, Label: "agent-x", Created: now, Home: "hme"})
	add(&Token{ID: "hme", Secret: "hx_hme", Workspace: home.ID, Label: "mine", Created: now, Auto: true})
	s.Store.mu.Unlock()

	_, st := adminDo(s, "GET", "/v1/admin/state", secret, "")
	kinds, temps := map[string]string{}, map[string]float64{}
	for _, wv := range st["workspaces"].([]any) {
		w := wv.(map[string]any)
		temps[w["name"].(string)] = w["temp_tokens"].(float64)
		for _, tv := range w["tokens"].([]any) {
			m := tv.(map[string]any)
			kinds[m["id"].(string)] = m["kind"].(string)
			if m["id"] == "a11" && m["recycle_at"] != nil {
				t.Fatal("legacy agent token got a recycle time")
			}
		}
	}
	if kinds["a11"] != "temp" || kinds["h11"] != "temp" || kinds["me"] != "user" || kinds["hme"] != "user" {
		t.Fatal("kinds", kinds)
	}
	if temps["repo"] != 1 || temps["home"] != 1 {
		t.Fatal("temp_tokens", temps)
	}
	if rep := s.RecycleSweep(true, now.Add(30*24*time.Hour)); rep.TempTokens != 2 {
		t.Fatal("legacy agent token counted for recycling (only the two auto ones are)", rep.TempTokens)
	}
}
