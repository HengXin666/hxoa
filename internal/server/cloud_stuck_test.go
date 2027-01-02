package server

import (
	"strings"
	"testing"
)

// A dispatched agent's failing call reaches its dispatcher's view like a working one.
func TestCloudFailingOpReachesDispatcher(t *testing.T) {
	s, h, admin, f, _ := cloudSetup(t)
	cloudOn(t, admin, cloudBotark(t, s, f).URL)
	ws, _ := s.Store.AddWorkspace("W2", t.TempDir(), false, false)
	a, _ := s.Store.AddToken(ws.ID, "a")
	code, out := cloudDo(h, a.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":".","text":"do it"}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	b, _ := s.Store.TokenByID(out["token_id"].(string))
	if code, _ := cloudDo(h, b.Secret, "GET", "/v1/read?path=nope.md", ""); code == 200 {
		t.Fatal("read of a missing file worked")
	}
	_, st := cloudDo(h, a.Secret, "GET", "/v1/cloud/status", "")
	it := st["items"].([]any)[0].(map[string]any)
	if pr, _ := it["progress"].(map[string]any); pr == nil || !strings.Contains(pr["last_op"].(string), "read nope.md") {
		t.Fatal(st)
	}
}
