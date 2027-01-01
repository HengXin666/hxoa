package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// cloudNotices makes one call as secret and returns the notices it carried.
func cloudNotices(h http.Handler, secret string) []string {
	r := httptest.NewRequest("GET", "/v1/cloud/gateways", nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	raw, _ := base64.StdEncoding.DecodeString(w.Header().Get(proto.NoticeHeader))
	var out []string
	json.Unmarshal(raw, &out)
	return out
}

func cloudOn(t *testing.T, admin http.Handler, base string) {
	t.Helper()
	if code, out := cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+base+`","token":"bak_good"}`); code != 200 {
		t.Fatal(code, out)
	}
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
}

// --workspace picks any workspace; read only carries over, paths pin the caller to its own.
func TestCloudWorkspaceSelection(t *testing.T) {
	s, h, admin, f, limited := cloudSetup(t)
	cloudOn(t, admin, cloudBotark(t, s, f).URL)
	other, err := s.Store.AddWorkspace("W2", t.TempDir(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	code, out := cloudDo(h, limited.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":"W2","text":"x"}`)
	if code != 403 || !strings.Contains(out["error"].(string), "--workspace .") || len(f.Sent()) != 0 {
		t.Fatal(code, out)
	}
	_, wl := cloudDo(h, limited.Secret, "GET", "/v1/cloud/workspaces", "")
	if l := wl["workspaces"].([]any); len(l) != 1 || l[0].(map[string]any)["own"] != true {
		t.Fatal(wl)
	}
	ro, _ := s.Store.AddToken(limited.Workspace, "ro")
	yes := true
	s.Store.SetTokenScope(ro.ID, nil, &yes)
	code, out = cloudDo(h, ro.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":"`+other.ID+`","text":"x"}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	nt, nws := s.Store.TokenByID(out["token_id"].(string))
	if nws.ID != other.ID || !nt.RO || len(nt.Paths) != 0 {
		t.Fatalf("%+v %+v", nt, nws)
	}
	rw, _ := s.Store.AddToken(limited.Workspace, "rw")
	code, out = cloudDo(h, rw.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":"W2"}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	if nt, _ := s.Store.TokenByID(out["token_id"].(string)); nt.RO {
		t.Fatal("rw caller minted a read only token")
	}
	if code, out = cloudDo(h, rw.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":"nope"}`); code != 404 || !strings.Contains(out["error"].(string), "hxoa cloud workspaces") {
		t.Fatal(code, out)
	}
	_, wl = cloudDo(h, rw.Secret, "GET", "/v1/cloud/workspaces", "")
	if l := wl["workspaces"].([]any); len(l) != 2 {
		t.Fatal(wl)
	}
}

// The dispatcher hears of its agent's plan and steps on its next call; status shows them.
func TestCloudProgressReachesDispatcher(t *testing.T) {
	s, h, admin, f, _ := cloudSetup(t)
	cloudOn(t, admin, cloudBotark(t, s, f).URL)
	ws, _ := s.Store.AddWorkspace("W2", t.TempDir(), false, false)
	a, _ := s.Store.AddToken(ws.ID, "a")
	code, out := cloudDo(h, a.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":".","text":"do it"}`)
	if code != 200 || out["pending"] != true {
		t.Fatal(code, out)
	}
	b, _ := s.Store.TokenByID(out["token_id"].(string))
	where := out["account"].(string) + "/" + out["session"].(string)
	plan := `{"phase":"plan","decision":"计划 2 项","plan":{"issue":"#1","arch":"x","items":[{"id":"p1","title":"读代码","how":"cat","check":"懂了"},{"id":"p2","title":"改","how":"patch","check":"测过"}]}}`
	if code, out := cloudDo(h, b.Secret, "POST", "/v1/ckpt", plan); code != 200 {
		t.Fatal(code, out)
	}
	cloudDo(h, b.Secret, "POST", "/v1/ckpt", `{"phase":"step","item":"p1","status":"start","decision":"start"}`)
	deadline := time.Now().Add(3 * time.Second)
	var all []string
	for time.Now().Before(deadline) && !strings.Contains(strings.Join(all, "\n"), "回复了") {
		all = append(all, cloudNotices(h, a.Secret)...)
		time.Sleep(20 * time.Millisecond)
	}
	j := strings.Join(all, "\n")
	if !strings.Contains(j, "云 Agent Hark ("+where+") 定了计划:\n  p1 读代码\n  p2 改") || !strings.Contains(j, "▶ p1 读代码") || !strings.Contains(j, "回复了") {
		t.Fatal(j)
	}
	_, st := cloudDo(h, a.Secret, "GET", "/v1/cloud/status", "")
	it := st["items"].([]any)[0].(map[string]any)
	if it["progress"].(map[string]any)["current"] != "p1" || it["state"] != "replied" {
		t.Fatal(st)
	}
}

// The panel reads a gateway's groups and sets which may be dispatched.
func TestCloudPanelGroups(t *testing.T) {
	s, h, admin, f, tok := cloudSetup(t)
	f.Groups = []map[string]any{{"id": "g1", "name": "工作"}}
	f.Bots[0]["groupId"] = "g1"
	cloudOn(t, admin, cloudBotark(t, s, f).URL)
	_, list := cloudDo(admin, "", "GET", "/api/cloud-agent", "")
	id := list["gateways"].([]any)[0].(map[string]any)["id"].(string)
	code, v := cloudDo(admin, "", "GET", "/api/cloud-agent/gateways/"+id+"/workspace", "")
	if code != 200 || v["ok"] != true || v["groups"].([]any)[0].(map[string]any)["agents"].([]any)[0].(map[string]any)["id"] != "hark1" {
		t.Fatal(code, v)
	}
	if code, _ := cloudDo(admin, "", "PUT", "/api/cloud-agent/gateways/"+id+"/groups", `{}`); code != 400 {
		t.Fatal("missing groups accepted", code)
	}
	code, v = cloudDo(admin, "", "PUT", "/api/cloud-agent/gateways/"+id+"/groups", `{"groups":[]}`)
	if code != 200 || v["ok"] != true || v["groups"].([]any)[0].(map[string]any)["allowed"] != false || v["ungrouped"].(map[string]any)["allowed"] != true {
		t.Fatal(code, v)
	}
	code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/send", `{"agent":"hark1","text":"x"}`)
	if code != 403 || !strings.Contains(out["error"].(string), "分组 工作 没开放调度") {
		t.Fatal(code, out)
	}
	if code, v = cloudDo(admin, "", "PUT", "/api/cloud-agent/gateways/"+id+"/groups", `{"groups":null}`); code != 200 || v["groups"].([]any)[0].(map[string]any)["allowed"] != true {
		t.Fatal(code, v)
	}
}
