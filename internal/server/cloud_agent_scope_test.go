package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

// A token minted for a cloud agent cannot use the plugin; replies stay with their sender.
func TestCloudTokenBarredAndRepliesScoped(t *testing.T) {
	s, h, tok := cloudOnWithGateway(t)
	code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/sessions", `{"agent":"hark1","workspace":".","text":"go","wait":5}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	minted, _ := s.Store.TokenByID(out["token_id"].(string))
	for _, p := range []string{"/v1/cloud/agents", "/v1/cloud/workspaces", "/a2a/b/hark1/.well-known/agent-card.json"} {
		if code, o := cloudDo(h, minted.Secret, "GET", p, ""); code != 403 || !strings.Contains(o["error"].(string), "cloud-") {
			t.Fatal(p, code, o)
		}
	}
	other, _ := s.Store.AddToken(tok.Workspace, "other")
	q := "/v1/cloud/reply?account=" + out["account"].(string) + "&session=" + out["session"].(string) + "&message_id=" + out["message_id"].(string)
	if code, _ := cloudDo(h, tok.Secret, "GET", q, ""); code != 200 {
		t.Fatal("sender reads its reply", code)
	}
	if code, o := cloudDo(h, other.Secret, "GET", q, ""); code != 404 || !strings.Contains(o["error"].(string), "本令牌") {
		t.Fatal(code, o)
	}
	if code, o := cloudDo(h, other.Secret, "GET", "/v1/cloud/wait?ids="+out["message_id"].(string), ""); code != 404 {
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
