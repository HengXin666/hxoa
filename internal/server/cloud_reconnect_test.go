package server

import (
	"strings"
	"testing"
)

// A deleted token is reissued with the same workspace, paths and read only,
// and the re-sent prompt is exactly the panel's prompt for the new token; a
// token that still exists is sent again as it is.
func TestCloudReconnectReissuesSameScope(t *testing.T) {
	s, h, admin, f, tok := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	_, gw := cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":true,"text":"look at docs","wait":5}`)
	if code != 200 || out["pending"] != false {
		t.Fatal(code, out)
	}
	old, sess := out["token_id"].(string), out["session"].(string)
	s.Store.DeleteToken(old)

	code, r := cloudDo(h, tok.Secret, "POST", "/v1/cloud/reconnect", `{"agent":"hark1"}`)
	if code != 200 || r["reissued"] != true || r["session"] != sess || r["token_id"] == old || r["task_id"] != nil {
		t.Fatal(code, r)
	}
	nt, nws := s.Store.TokenByID(r["token_id"].(string))
	if nt == nil || nws.ID != tok.Workspace || !nt.RO || len(nt.Paths) != 1 || nt.Paths[0] != "docs" || !strings.HasPrefix(nt.Label, "cloud-Hark") {
		t.Fatalf("%+v", nt)
	}
	sent := f.Sent()
	if last := sent[len(sent)-1]; last.Session != sess || last.Text != s.tokenPrompt(nws, nt) {
		t.Fatalf("%+v", last)
	}

	code, r2 := cloudDo(admin, "", "POST", "/api/cloud-agent/reconnect", `{"gateway":"`+gw["gateway"].(map[string]any)["id"].(string)+`","account":"acc1","session":"`+sess+`"}`)
	if code != 200 || r2["reissued"] != nil || r2["token_id"] != nt.ID || len(f.Sent()) != len(sent)+1 {
		t.Fatal(code, r2)
	}

	_, st := cloudDo(admin, "", "GET", "/api/cloud-agent/gateways/"+gw["gateway"].(map[string]any)["id"].(string)+"/workspace", "")
	found := false
	for _, g := range append(st["groups"].([]any), st["ungrouped"]) {
		for _, a := range g.(map[string]any)["agents"].([]any) {
			ag := a.(map[string]any)
			if ag["id"] == "hark1" {
				found = ag["reconnectable"] == true && ag["reconnect_session"] == sess && ag["auto_reconnects"] == float64(0)
			}
		}
	}
	if !found {
		t.Fatal("the panel row says it can reconnect", st)
	}

	code, bad := cloudDo(h, tok.Secret, "POST", "/v1/cloud/reconnect", `{"account":"acc1","session":"s0"}`)
	if code != 404 || !strings.Contains(bad["error"].(string), "cloud new/exec") {
		t.Fatal(code, bad)
	}
}
