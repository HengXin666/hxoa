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
	if len(sent) != 2 {
		t.Fatal(sent)
	}
	msg := sent[0].Text
	// exactly the panel's prompt for that token and nothing else; the task is the second message
	if want := s.tokenPrompt(nws, nt); msg != want {
		t.Fatalf("first message:\n%s\n--- want ---\n%s", msg, want)
	}
	if sent[1].Text != cloudagent.TaskLead+"\n\nlook at docs" || out["reply"].(map[string]any)["text"] != "echo: look at docs" {
		t.Fatal(sent[1].Text, out)
	}
	head := msg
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
	if code != 200 || len(out["messages"].([]any)) != 4 {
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

// The task waits until the agent signs in with the minted token: the first
// hxoa call with it sends the task, once, and the caller's id and reply are
// the task's.
func TestCloudTaskAfterTokenLogin(t *testing.T) {
	s, h, admin, f, _ := cloudSetup(t)
	f.Pause(true)
	bk := cloudBotark(t, s, f)
	cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	ws, _ := s.Store.AddWorkspace("W3", t.TempDir(), false, false)
	me, _ := s.Store.AddToken(ws.ID, "me3")
	code, out := cloudDo(h, me.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","text":"do it"}`)
	if code != 200 || out["connecting"] == nil || !strings.HasPrefix(out["message_id"].(string), "task-") {
		t.Fatal(code, out)
	}
	mid, sess := out["message_id"].(string), out["session"].(string)
	if n := len(f.Sent()); n != 1 {
		t.Fatal("task before login", n)
	}
	_, st := cloudDo(h, me.Secret, "GET", "/v1/cloud/status", "")
	if it := st["items"].([]any)[0].(map[string]any); it["connecting"] == nil || it["message_id"] != mid {
		t.Fatal(it)
	}
	nt, _ := s.Store.TokenByID(out["token_id"].(string))
	for i := 0; i < 3; i++ {
		cloudDo(h, nt.Secret, "POST", "/v1/hello", "{}")
	}
	for end := time.Now().Add(3 * time.Second); len(f.Sent()) < 2 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	time.Sleep(50 * time.Millisecond)
	if p := f.Sent(); len(p) != 2 || p[1].Text != cloudagent.TaskLead+"\n\ndo it" {
		t.Fatalf("%+v", p)
	}
	f.Step()
	f.Step()
	f.Step()
	f.Step()
	code, rep := cloudDo(h, me.Secret, "GET", "/v1/cloud/reply?account=acc1&session="+sess+"&message_id="+mid+"&wait=3", "")
	if code != 200 || rep["pending"] != false || rep["reply"].(map[string]any)["text"] != "echo: do it" || rep["message_id"] == nil {
		t.Fatal(code, rep)
	}
}

// Text an agent sends to BotArk is unmasked in full (a natural alias and a
// strict connection too); the connection prompt is hxoad's own and keeps
// the real names; what comes back to the agent stays masked.
func TestCloudOutboundUnmasked(t *testing.T) {
	s, h, admin, f, _ := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	const real, alias = "HengXin666/hxoa", "zeta/widget"
	if _, err := s.Store.SetMask([]MaskRule{{Secret: real, Alias: alias}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ws, _ := s.Store.AddWorkspace("W4", dir, false, false)
	me, _ := s.Store.AddToken(ws.ID, "me4")
	code, out := cloudDo(h, me.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","title":"`+alias+`","text":"fix issue 3 of `+alias+`","wait":5}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	p := f.Sent()
	if len(p) != 2 {
		t.Fatalf("%+v", p)
	}
	if !strings.Contains(p[0].Text, "https://git.mutij.internal/"+real) || strings.Contains(p[0].Text, alias) {
		t.Fatal("the connection prompt must carry the real release URL:", p[0].Text)
	}
	if p[1].Text != cloudagent.TaskLead+"\n\nfix issue 3 of "+real {
		t.Fatal(p[1].Text)
	}
	if rep := out["reply"].(map[string]any)["text"].(string); rep != "echo: fix issue 3 of "+alias {
		t.Fatal("the reply shown to the agent stays masked:", rep)
	}
	sess := out["session"].(string)
	// a send on a strict connection, and an A2A part, are unmasked too
	on := true
	if _, err := s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Strict: &on}); err != nil {
		t.Fatal(err)
	}
	code, out = cloudDo(h, me.Secret, "POST", "/v1/cloud/send", `{"account":"acc1","session":"`+sess+`","text":"now `+alias+`"}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"message/send","params":{"message":{"role":"user","contextId":"` + sess + `","parts":[{"kind":"text","text":"a2a ` + alias + `"}]}}}`
	if code, out = cloudDo(h, me.Secret, "POST", "/a2a/b/hark1", body); code != 200 || out["error"] != nil {
		t.Fatal(code, out)
	}
	p = f.Sent()
	if len(p) != 4 || p[2].Text != "now "+real || p[3].Text != "a2a "+real {
		t.Fatalf("%+v", p[2:])
	}
	_, log := cloudDo(h, me.Secret, "GET", "/v1/cloud/messages?account=acc1&session="+sess, "")
	if raw, _ := json.Marshal(log); strings.Contains(string(raw), real) {
		t.Fatal("the log shown to the agent must stay masked:", string(raw))
	}
}
