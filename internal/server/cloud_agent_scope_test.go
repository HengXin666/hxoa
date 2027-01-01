package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// cloudOnWithGateway adds the fake as gateway b and switches the plugin on.
func cloudOnWithGateway(t *testing.T) (*Server, http.Handler, *Token) {
	s, h, admin, f, tok := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	if code, out := cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`); code != 200 {
		t.Fatal(code, out)
	}
	if code, out := cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b2","base":"`+bk.URL+`/","token":"bak_good"}`); code != 409 || !strings.Contains(out["error"].(string), "已经是") {
		t.Fatal("same BotArk twice", code, out)
	}
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	return s, h, tok
}

// A dispatched agent may dispatch in turn: own workspace only, its own sessions only, MaxDepth deep.
func TestCloudChainRules(t *testing.T) {
	s, h, tok := cloudOnWithGateway(t)
	s.Store.AddWorkspace("W2", t.TempDir(), false, false)
	newAs := func(secret, body string) (int, map[string]any) {
		return cloudDo(h, secret, "POST", "/v1/cloud/sessions", body)
	}
	code, a := newAs(tok.Secret, `{"agent":"hark1","text":"go"}`)
	if code != 200 || a["token_id"] == nil {
		t.Fatal("own workspace by default", code, a)
	}
	if code, o := newAs(tok.Secret, `{"agent":"hark1","text":"go","no_workspace":true}`); code != 200 || o["token_id"] != nil {
		t.Fatal("no_workspace", code, o)
	}
	b, _ := s.Store.TokenByID(a["token_id"].(string))
	if code, o := cloudDo(h, b.Secret, "GET", "/v1/cloud/agents", ""); code != 200 {
		t.Fatal("B lists agents", code, o)
	}
	if _, o := cloudDo(h, b.Secret, "GET", "/v1/cloud/workspaces", ""); len(o["workspaces"].([]any)) != 1 {
		t.Fatal("B sees only its workspace", o)
	}
	if code, o := newAs(b.Secret, `{"agent":"hark1","workspace":"W2","text":"x"}`); code != 403 || o["code"] != "denied" {
		t.Fatal("B to another workspace", code, o)
	}
	aSess := "account=" + a["account"].(string) + "&session=" + a["session"].(string)
	if code, _ := cloudDo(h, b.Secret, "GET", "/v1/cloud/messages?"+aSess, ""); code != 403 {
		t.Fatal("B reads A's session", code)
	}
	if code, _ := cloudDo(h, b.Secret, "POST", "/v1/cloud/send", `{"account":"acc1","session":"`+a["session"].(string)+`","text":"x"}`); code != 403 {
		t.Fatal("B sends into A's session", code)
	}
	if code, _ := cloudDo(h, b.Secret, "POST", "/v1/cloud/send", `{"agent":"hark1","text":"x"}`); code != 403 {
		t.Fatal("B sends to an agent's current session", code)
	}
	code, bc := newAs(b.Secret, `{"agent":"hark1","text":"go"}`)
	if code != 200 || bc["token_id"] == nil {
		t.Fatal("B dispatches C", code, bc)
	}
	if code, o := cloudDo(h, b.Secret, "POST", "/v1/cloud/send", `{"account":"acc1","session":"`+bc["session"].(string)+`","text":"more"}`); code != 200 {
		t.Fatal("B sends into its own session", code, o)
	}
	if _, o := cloudDo(h, b.Secret, "GET", "/v1/cloud/sessions?account=acc1", ""); len(o["sessions"].([]any)) != 1 {
		t.Fatal("B lists only its sessions", o)
	}
	c, _ := s.Store.TokenByID(bc["token_id"].(string))
	code, cd := newAs(c.Secret, `{"agent":"hark1","text":"go"}`)
	if code != 200 {
		t.Fatal("C dispatches D", code, cd)
	}
	d, _ := s.Store.TokenByID(cd["token_id"].(string))
	if code, o := newAs(d.Secret, `{"agent":"hark1","text":"go","no_workspace":true}`); code != 403 || !strings.Contains(o["error"].(string), "上限 3") {
		t.Fatal("depth 4", code, o)
	}
	if code, o := cloudDo(h, d.Secret, "POST", "/a2a/b/hark1", `{"jsonrpc":"2.0","id":1,"method":"message/send","params":{"message":{"parts":[{"kind":"text","text":"x"}]}}}`); code != 200 || !strings.Contains(o["error"].(map[string]any)["message"].(string), "上限 3") {
		t.Fatal("depth 4 over A2A", code, o)
	}
	svc, _, _ := s.cloud()
	svc.NotePlan(c.ID, []proto.CloudStep{{ID: "p1", Title: "读代码"}})
	st := svc.Status(context.Background(), tok.ID, "")
	var kids []proto.CloudChild
	for _, it := range st.Items {
		kids = append(kids, it.Children...)
	}
	if len(kids) != 1 || kids[0].Session != "acc1/"+bc["session"].(string) || !strings.Contains(kids[0].Line, "p1 读代码") {
		t.Fatalf("A sees B's child in one line: %+v", kids)
	}
	other, _ := s.Store.AddToken(tok.Workspace, "other")
	q := "/v1/cloud/reply?" + aSess + "&message_id=" + a["message_id"].(string)
	if code, o := cloudDo(h, other.Secret, "GET", q, ""); code != 404 || !strings.Contains(o["error"].(string), "本令牌") {
		t.Fatal(code, o)
	}
	if code, o := cloudDo(h, other.Secret, "GET", "/v1/cloud/wait?ids="+a["message_id"].(string), ""); code != 404 {
		t.Fatal(code, o)
	}
}

func TestCloudNoAuth(t *testing.T) {
	_, h, _ := cloudOnWithGateway(t)
	if code, o := cloudDo(h, "", "GET", "/v1/cloud/agents", ""); code != 401 || o["error"] != "缺少 Bearer 令牌: 请求头带 Authorization: Bearer <hxoa 连接令牌>" {
		t.Fatal(code, o)
	}
	if code, o := cloudDo(h, "hx_wrong", "GET", "/v1/cloud/agents", ""); code != 401 || o["error"] != "令牌无效或已被删除" {
		t.Fatal(code, o)
	}
	if code, o := cloudDo(h, "", "GET", "/v1/hello", ""); code != 401 || o["error"] != "令牌无效或已被删除" {
		t.Fatal("other routes keep their message", code, o)
	}
	card := func(cf string) int {
		r := httptest.NewRequest("GET", "/a2a/b/hark1/.well-known/agent-card.json", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		if cf != "" {
			r.Header.Set("Cf-Connecting-Ip", cf)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := card(""); c != 200 {
		t.Fatal("local card without auth", c)
	}
	if c := card("203.0.113.9"); c != 401 {
		t.Fatal("card through the tunnel needs Bearer", c)
	}
}

func TestTokenCreateNeedsLabel(t *testing.T) {
	s, _ := remoteServer(t)
	ws, _ := s.Store.AddWorkspace("W", t.TempDir(), false, false)
	mux := http.NewServeMux()
	s.apiRoutes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/workspaces/"+ws.ID+"/tokens", strings.NewReader(`{}`)))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "缺少 label") {
		t.Fatal(w.Code, w.Body.String())
	}
}

// Without a tunnel yet the connect hint uses the local address, and says so.
func TestCloudNewFallsBackToLocalBase(t *testing.T) {
	s, h, tok := cloudOnWithGateway(t)
	s.Tunnel = NewTunnelManager(s.Store, "127.0.0.1:7999", "", "")
	code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":".","text":"go"}`)
	if code != 200 || !strings.Contains(out["warning"].(string), "本机地址") {
		t.Fatal(code, out)
	}
	minted, _ := s.Store.TokenByID(out["token_id"].(string))
	svc, _, _ := s.cloud()
	tg, _ := svc.Session(context.Background(), "", out["account"].(string), out["session"].(string))
	list, _ := svc.Messages(context.Background(), tg, 5)
	if len(list) == 0 || !strings.Contains(list[0].Text, "http://127.0.0.1:7999") || strings.Contains(list[0].Text, minted.Secret) {
		t.Fatal("local base in the prompt, secret redacted on read", list)
	}
}
