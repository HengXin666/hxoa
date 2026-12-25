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
	"sync/atomic"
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

// heartbeats collects the heartbeats pushed within d.
func heartbeats(got chan PushMsg, d time.Duration) []PushMsg {
	var out []PushMsg
	end := time.After(d)
	for {
		select {
		case m := <-got:
			if m.Type == "heartbeat" {
				out = append(out, m)
			}
		case <-end:
			return out
		}
	}
}

func keepaliveServer(t *testing.T, url, key string, keepalive int) (*Server, string) {
	t.Helper()
	s, root := remoteServer(t)
	if _, err := s.Store.SetPush(PushConfig{URL: url, Secret: key, Keepalive: keepalive}); err != nil {
		t.Fatal(err)
	}
	s.startPush()
	return s, root
}

// An unchanged heartbeat goes out once per keepalive; a change, a force or
// a keepalive of 0 sends it at once (#116).
func TestPushKeepalive(t *testing.T) {
	const key = "0123456789abcdef-push"
	recv, got := pushReceiver(t, key)
	s, root := keepaliveServer(t, recv.URL, key, 120)
	t0 := time.Now()
	for i := 0; i < 4; i++ {
		s.pushTick(t0.Add(time.Duration(i) * time.Second))
	}
	if hb := heartbeats(got, 300*time.Millisecond); len(hb) != 1 || hb[0].Keepalive != 120 {
		t.Fatalf("identical ticks sent %d heartbeats: %+v", len(hb), hb)
	}
	s.pushTick(t0.Add(121 * time.Second))
	if hb := heartbeats(got, 300*time.Millisecond); len(hb) != 1 {
		t.Fatal("keepalive elapsed, heartbeats:", len(hb))
	}
	os.MkdirAll(filepath.Join(root, "p"), 0o755)
	s.Store.AddWorkspace("p", filepath.Join(root, "p"), false, true)
	s.pushTick(t0.Add(122 * time.Second))
	if hb := heartbeats(got, 300*time.Millisecond); len(hb) != 1 || len(hb[0].Workspaces) != 1 {
		t.Fatalf("change not sent: %+v", hb)
	}
	s.pushTick(t0.Add(123 * time.Second))
	if hb := heartbeats(got, 300*time.Millisecond); len(hb) != 0 {
		t.Fatal("unchanged sent again", len(hb))
	}
	s.pushForce() // pokes the loop, which ticks
	if hb := heartbeats(got, time.Second); len(hb) != 1 {
		t.Fatal("force not sent", len(hb))
	}

	if _, err := s.Store.SetPush(PushConfig{URL: recv.URL, Secret: key, Keepalive: 5}); err == nil {
		t.Fatal("keepalive below the interval accepted")
	}
	if _, err := s.Store.SetPush(PushConfig{URL: recv.URL, Secret: key}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.pushTick(t0.Add(time.Duration(200+i) * time.Second))
	}
	if hb := heartbeats(got, 300*time.Millisecond); len(hb) != 3 {
		t.Fatal("keepalive 0 should send every tick, got", len(hb))
	}
}

// A failed heartbeat POST is resent on the next tick even if unchanged.
func TestPushKeepaliveResendsAfterFailure(t *testing.T) {
	const key = "0123456789abcdef-push"
	got := make(chan PushMsg, 8)
	var calls atomic.Int32
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(500)
			return
		}
		var m PushMsg
		json.NewDecoder(r.Body).Decode(&m)
		got <- m
	}))
	t.Cleanup(recv.Close)
	s, _ := keepaliveServer(t, recv.URL, key, 120)
	t0 := time.Now()
	s.pushTick(t0)
	for deadline := time.Now().Add(5 * time.Second); s.pushStatus().LastErr == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("first POST never failed")
		}
	}
	s.pushTick(t0.Add(time.Second))
	if hb := heartbeats(got, time.Second); len(hb) != 1 {
		t.Fatal("not resent after failure", len(hb))
	}
}

// The relay dials with the connection id from the push URL.
func TestRelayDialURLConnID(t *testing.T) {
	u := &relayUp{hub: "https://x", hxoa: pushConn("https://x/api/v1/hxoa/abc/push")}
	if d := u.dialURL(); !strings.Contains(d, "&hxoa=abc") {
		t.Fatal(d)
	}
	u = &relayUp{hub: "https://x", hxoa: pushConn("https://x/hook")}
	if d := u.dialURL(); strings.Contains(d, "hxoa=") {
		t.Fatal(d)
	}
}
