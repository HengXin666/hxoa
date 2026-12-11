package server

import (
	"crypto/hmac"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pushReceiver is a fake AIOA: it checks every signature and hands the
// bodies over in order.
func pushReceiver(t *testing.T, secret string) (*httptest.Server, chan PushMsg) {
	t.Helper()
	got := make(chan PushMsg, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !hmac.Equal([]byte(r.Header.Get(PushSigHeader)), []byte(PushSign(secret, body))) {
			t.Errorf("bad signature %q on %s", r.Header.Get(PushSigHeader), body)
			w.WriteHeader(401)
			return
		}
		var m PushMsg
		if err := json.Unmarshal(body, &m); err != nil {
			t.Errorf("bad body %s", body)
		}
		if strings.Contains(string(body), `"secret"`) || strings.Contains(string(body), "hx_") {
			t.Errorf("push leaks a secret: %s", body)
		}
		if r.Header.Get(PushTypeHeader) != m.Type {
			t.Errorf("event header %q for %q", r.Header.Get(PushTypeHeader), m.Type)
		}
		got <- m
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

// next waits for a pushed message of the given type (and token event),
// skipping heartbeats in between when looking for a token event.
func next(t *testing.T, got chan PushMsg, typ, event string) PushMsg {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-got:
			if m.Type == typ && (event == "" || m.Event == event) {
				return m
			}
		case <-deadline:
			t.Fatalf("no %s %s pushed", typ, event)
		}
	}
}

func TestPush(t *testing.T) {
	const key = "0123456789abcdef-push"
	recv, got := pushReceiver(t, key)
	s, root := remoteServer(t)
	s.Events = NewEventLog(filepath.Join(t.TempDir(), "events"), s.Store)
	admin, _, _ := s.Store.AddAdminToken("aioa")
	os.MkdirAll(filepath.Join(root, "proj"), 0o755)
	ws, _ := s.Store.AddWorkspace("proj", filepath.Join(root, "proj"), false, true)

	if w, _ := adminDo(s, "PUT", "/v1/admin/push", admin, `{"url":"ftp://x","secret":"`+key+`"}`); w.Code != 400 {
		t.Fatal("bad url accepted", w.Code)
	}
	if w, _ := adminDo(s, "PUT", "/v1/admin/push", admin, `{"url":"`+recv.URL+`","secret":"short"}`); w.Code != 400 {
		t.Fatal("short secret accepted", w.Code)
	}
	// AIOA registers itself: a heartbeat follows at once
	if w, _ := adminDo(s, "PUT", "/v1/admin/push", admin, `{"url":"`+recv.URL+`","secret":"`+key+`"}`); w.Code != 200 {
		t.Fatal("register", w.Code, w.Body.String())
	}
	hb := next(t, got, "heartbeat", "")
	if hb.Server != ServerVersion || hb.PublicURL != "https://hx.example" || len(hb.Workspaces) != 1 || hb.Workspaces[0].ID != ws.ID || hb.Activity == nil || hb.Reach == nil {
		t.Fatalf("heartbeat: %+v", hb)
	}
	w, out := adminDo(s, "GET", "/v1/admin/push", admin, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), key) || out["push"].(map[string]any)["has_secret"] != true {
		t.Fatal("push status", w.Code, w.Body.String())
	}

	_, out = adminDo(s, "POST", "/v1/admin/workspaces/"+ws.ID+"/tokens", admin, `{"label":"bot","ro":true}`)
	tokID := out["token"].(map[string]any)["id"].(string)
	if m := next(t, got, "token", "created"); m.Token.ID != tokID || !m.Token.RO || m.Workspace.ID != ws.ID {
		t.Fatalf("created: %+v", m)
	}
	tok, _ := s.Store.TokenByID(tokID)
	if code, _, _ := agentCall(t, s, tok, "/v1/hello", ""); code != 200 {
		t.Fatal("hello", code)
	}
	if m := next(t, got, "token", "connected"); m.Token.ID != tokID {
		t.Fatalf("connected: %+v", m)
	}
	// a second hello is not a new connection
	agentCall(t, s, tok, "/v1/hello", "")
	s.pushTick(time.Now())
	hb = next(t, got, "heartbeat", "")
	if hb.Workspaces[0].Online != 1 || hb.Workspaces[0].OnlineID[0] != tokID {
		t.Fatalf("online count: %+v", hb.Workspaces)
	}
	agentCall(t, s, tok, "/v1/bye", `{}`)
	next(t, got, "token", "bye")

	// back, then silent past the online window: offline on the next tick
	agentCall(t, s, tok, "/v1/hello", "")
	next(t, got, "token", "connected")
	s.Store.OnlineFor = time.Millisecond
	time.Sleep(5 * time.Millisecond)
	s.pushTick(time.Now())
	if m := next(t, got, "token", "offline"); m.Token.ID != tokID {
		t.Fatalf("offline: %+v", m)
	}
	adminDo(s, "DELETE", "/v1/admin/tokens/"+tokID, admin, "")
	next(t, got, "token", "deleted")

	// turning pushing off stops the messages
	adminDo(s, "PUT", "/v1/admin/push", admin, `{"url":""}`)
	if s.Store.Push().URL != "" {
		t.Fatal("push not cleared")
	}
}

// A full queue drops instead of blocking the request that made the event.
func TestPushNeverBlocks(t *testing.T) {
	s, root := remoteServer(t)
	s.Store.SetPush(PushConfig{URL: "http://127.0.0.1:1/", Secret: "0123456789abcdef"})
	s.push.q = make(chan PushMsg) // nobody reads it
	s.push.online = map[string]bool{}
	ws, _ := s.Store.AddWorkspace("p", root, false, true)
	tok, _ := s.Store.AddToken(ws.ID, "a")
	done := make(chan struct{})
	go func() {
		for i := 0; i < 10; i++ {
			s.tokenEvent("created", tok, ws)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("tokenEvent blocked on a full queue")
	}
	if s.pushStatus().Dropped != 10 {
		t.Fatal("drops not counted", s.pushStatus().Dropped)
	}
}
