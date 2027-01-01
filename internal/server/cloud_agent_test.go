package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/cloudagent/botarkfake"
)

func cloudSetup(t *testing.T) (*Server, http.Handler, *http.ServeMux, *botarkfake.Fake, *Token) {
	t.Helper()
	cloudagent.PollEvery = 5 * time.Millisecond
	cloudagent.TurnQuiet, cloudagent.EmptyQuiet = 20*time.Millisecond, 50*time.Millisecond
	s, _ := remoteServer(t)
	ws, err := s.Store.AddWorkspace("W", t.TempDir(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := s.Store.AddToken(ws.ID, "me")
	ro, paths := true, []string{"docs"}
	if err := s.Store.SetTokenScope(tok.ID, &paths, &ro); err != nil {
		t.Fatal(err)
	}
	f := botarkfake.New("bak_good")
	f.AutoStep = 10 * time.Millisecond
	t.Cleanup(f.Start())
	admin := http.NewServeMux()
	s.cloudAgentAdminRoutes(admin)
	return s, s.AgentHandler(), admin, f, tok
}

// cloudBotark serves f and, at the end, closes the plugin's streams before the server.
func cloudBotark(t *testing.T, s *Server, f *botarkfake.Fake) *httptest.Server {
	bk := httptest.NewServer(f)
	t.Cleanup(func() {
		if svc, _, err := s.cloud(); err == nil {
			svc.Close()
		}
		bk.Close()
	})
	return bk
}

func cloudDo(h http.Handler, secret, method, path, body string) (int, map[string]any) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if secret != "" {
		r.Header.Set("Authorization", "Bearer "+secret)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestCloudAgentOffIs404(t *testing.T) {
	_, h, _, _, tok := cloudSetup(t)
	for _, p := range []string{"/v1/cloud/gateways", "/v1/cloud/agents", "/a2a/g/a/.well-known/agent-card.json"} {
		code, out := cloudDo(h, tok.Secret, "GET", p, "")
		if code != 404 || out["code"] != "not_found" || !strings.Contains(out["error"].(string), "「云 Agent」页") {
			t.Fatal(p, code, out)
		}
	}
	if code, _ := cloudDo(h, "hx_wrong", "GET", "/v1/cloud/gateways", ""); code != 401 {
		t.Fatal("no auth", code)
	}
}

func TestCloudAgentAdminAndNewSessionWithWorkspace(t *testing.T) {
	s, h, admin, f, tok := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	if code, out := cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_bad"}`); code == 200 {
		t.Fatal("bad token saved", out)
	}
	code, out := cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`); code != 200 {
		t.Fatal(code)
	}
	_, st := cloudDo(admin, "", "GET", "/api/cloud-agent?health=1", "")
	if raw, _ := json.Marshal(st); strings.Contains(string(raw), "bak_good") || st["enabled"] != true {
		t.Fatal(string(raw))
	}

	code, out = cloudDo(h, tok.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","title":"修登录页","workspace":true,"text":"look at docs","wait":5}`)
	if code != 200 || out["pending"] != false || out["token_id"] == nil {
		t.Fatal(code, out)
	}
	nt, nws := s.Store.TokenByID(out["token_id"].(string))
	if nt == nil || nws.ID != tok.Workspace || nt.Label != "cloud-Hark" || !nt.RO || len(nt.Paths) != 1 || nt.Paths[0] != "docs" {
		t.Fatalf("%+v", nt)
	}
	sent := f.Sent()
	if len(sent) != 1 {
		t.Fatal(sent)
	}
	msg := sent[0].Text
	// exactly the panel's prompt for that token, a blank line, then the task
	if want := s.tokenPrompt(nws, nt) + "\n\nlook at docs"; msg != want {
		t.Fatalf("first message:\n%s\n--- want ---\n%s", msg, want)
	}
	head := strings.TrimSuffix(msg, "\n\nlook at docs")
	if !strings.Contains(head, nt.Secret) || strings.Contains(head, tok.Secret) || strings.Contains(msg, "---") {
		t.Fatal(msg)
	}
	for _, relay := range []string{"hxoa 发给你", "云 Agent", "转发", "Hark", "修登录页"} {
		if strings.Contains(head, relay) {
			t.Fatalf("first message mentions %q: %s", relay, head)
		}
	}
	if !strings.Contains(head, "只读") {
		t.Fatal("connect prompt must carry the copied scope", head)
	}

	code, out = cloudDo(h, tok.Secret, "POST", "/v1/cloud/send", `{"agent":"nope","text":"x"}`)
	if code != 404 || !strings.Contains(out["error"].(string), "hark1") {
		t.Fatal(code, out)
	}
	code, out = cloudDo(h, tok.Secret, "GET", "/v1/cloud/messages?account=acc1&session="+sent[0].Session, "")
	if code != 200 || len(out["messages"].([]any)) != 2 {
		t.Fatal(code, out)
	}
	code, out = cloudDo(h, tok.Secret, "GET", "/a2a/b/hark1/.well-known/agent-card.json", "")
	if code != 200 || out["protocolVersion"] != "0.3.0" || !strings.HasSuffix(out["url"].(string), "/a2a/b/hark1") {
		t.Fatal(code, out)
	}
}

func TestCloudNoWorkspaceIsTaskOnly(t *testing.T) {
	if isPromptSection("cloud") {
		t.Fatal("the cloud section is gone: a new session opens with the connection prompt")
	}
	s, h, admin, f, tok := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","no_workspace":true,"text":"just the task"}`)
	if code != 200 || out["token_id"] != nil {
		t.Fatal(code, out)
	}
	if sent := f.Sent(); len(sent) != 1 || sent[0].Text != "just the task" {
		t.Fatalf("%+v", sent)
	}
}

// Each exec-style new session is its own BotArk project, never the agent's current one.
func TestCloudNewSessionIsNewEveryTime(t *testing.T) {
	s, h, admin, f, tok := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","no_workspace":true,"text":"t"}`)
		if code != 200 || out["session"] == "s0" || seen[out["session"].(string)] {
			t.Fatal(code, out)
		}
		seen[out["session"].(string)] = true
	}
	for _, p := range f.Sent() {
		if p.Session == "s0" {
			t.Fatal("sent to the current session", p)
		}
	}
}
