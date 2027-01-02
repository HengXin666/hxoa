package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent"
)

// tokenKind is the kind the panel's state lists for token id.
func tokenKind(t *testing.T, s *Server, id string) string {
	t.Helper()
	secret, _, err := s.Store.AddAdminToken("panel-" + randHex(4))
	if err != nil {
		t.Fatal(err)
	}
	_, st := adminDo(s, "GET", "/v1/admin/state", secret, "")
	for _, wv := range st["workspaces"].([]any) {
		for _, tv := range wv.(map[string]any)["tokens"].([]any) {
			if m := tv.(map[string]any); m["id"] == id {
				return m["kind"].(string)
			}
		}
	}
	return ""
}

// A cloud agent's token is a temporary connection; once the recycler takes
// it, reconnect mints a new temporary one with the same scope.
func TestCloudTokenIsTempAndRecycledThenReissued(t *testing.T) {
	s, h, admin, f, tok := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":true,"text":"look at docs","wait":5}`)
	if code != 200 || out["token_id"] == nil {
		t.Fatal(code, out)
	}
	old := out["token_id"].(string)
	if ot, _ := s.Store.TokenByID(old); ot == nil || !ot.Temp || ot.Keep {
		t.Fatalf("%+v", ot)
	}
	if k := tokenKind(t, s, old); k != "temp" {
		t.Fatal("panel kind", k)
	}

	past := time.Now().Add(-8 * 24 * time.Hour)
	s.Store.mu.Lock()
	for _, x := range s.Store.tokens {
		if x.ID == old {
			x.Created, x.LastSeen = past, past
		}
	}
	s.Store.mu.Unlock()
	rep := s.RecycleSweep(false, time.Now())
	if len(rep.Items) != 1 || rep.Items[0].ID != old || rep.Items[0].Action != "recycle" {
		t.Fatalf("%+v", rep.Items)
	}
	if ot, _ := s.Store.TokenByID(old); ot != nil {
		t.Fatal("recycler left the token")
	}
	if rep.UserTokens != 1 || rep.TempTokens != 1 {
		t.Fatal("the dispatcher's own token is the user's", rep.UserTokens, rep.TempTokens)
	}

	code, r := cloudDo(h, tok.Secret, "POST", "/v1/cloud/reconnect", `{"agent":"hark1"}`)
	if code != 200 || r["reissued"] != true || r["token_id"] == old {
		t.Fatal(code, r)
	}
	nt, nws := s.Store.TokenByID(r["token_id"].(string))
	if nt == nil || !nt.Temp || nws.ID != tok.Workspace || !nt.RO || len(nt.Paths) != 1 || nt.Paths[0] != "docs" {
		t.Fatalf("%+v", nt)
	}
	if k := tokenKind(t, s, nt.ID); k != "temp" {
		t.Fatal("panel kind", k)
	}
}

// Tokens cloud links name from before become temp once at plugin start;
// one the owner then keeps as theirs stays so, and other tokens are untouched.
func TestCloudTempMigration(t *testing.T) {
	s, root := remoteServer(t)
	os.MkdirAll(filepath.Join(root, "w"), 0o755)
	ws, _ := s.Store.AddWorkspace("W", filepath.Join(root, "w"), false, false)
	me, _ := s.Store.AddToken(ws.ID, "me")
	old, _ := s.Store.AddToken(ws.ID, "cloud-hark1")
	other, _ := s.Store.AddToken(ws.ID, "cloud-mine")
	links := map[string]any{"links": map[string]any{
		old.ID:  map[string]any{"tok": me.ID, "gw": "g", "key": "acc1/s1", "agent": "hark1", "ws": ws.ID, "at": time.Now().UnixMilli()},
		"gone1": map[string]any{"tok": me.ID, "gw": "g", "key": "acc1/s2", "agent": "hark2", "ws": ws.ID, "at": time.Now().UnixMilli()},
	}}
	b, _ := json.Marshal(links)
	if err := os.WriteFile(filepath.Join(s.Store.DataDir(), cloudagent.PendingFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	svc, _, err := s.cloud()
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	kind := func(id string) bool { x, _ := s.Store.TokenByID(id); return x.Temp }
	if !kind(old.ID) || kind(me.ID) || kind(other.ID) {
		t.Fatal("migration", kind(old.ID), kind(me.ID), kind(other.ID))
	}
	if k := tokenKind(t, s, old.ID); k != "temp" {
		t.Fatal("panel kind", k)
	}

	no := false
	s.Store.SetTokenKind(old.ID, &no, nil)
	s.tempCloudTokens(svc)
	again, err := cloudagent.New(s.Store.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	s.tempCloudTokens(again)
	if kind(old.ID) || kind(me.ID) || kind(other.ID) {
		t.Fatal("migration ran twice", kind(old.ID))
	}
}
