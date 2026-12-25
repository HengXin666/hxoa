package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const watchKey = "0123456789abcdef-watch"

// fakeBotArk serves a messages list the test edits; fail makes it answer 500.
type fakeBotArk struct {
	mu   sync.Mutex
	msgs []map[string]any
	fail bool
	srv  *httptest.Server
}

func newFakeBotArk(t *testing.T) *fakeBotArk {
	b := &fakeBotArk{msgs: []map[string]any{
		{"id": "m1", "role": "user", "text": "hi"},
		{"id": "m2", "role": "assistant", "jobStatus": "running", "text": "", "toolCalls": []any{map[string]any{"name": "bash", "status": "running"}}},
	}}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer botark-tok" {
			t.Errorf("poll auth %q", r.Header.Get("Authorization"))
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.fail {
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"messages": b.msgs})
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *fakeBotArk) edit(f func(m []map[string]any)) {
	b.mu.Lock()
	f(b.msgs)
	b.mu.Unlock()
}

// fakeHook is CF's hook endpoint: it verifies the signature the way CF
// does, hmac over `${ts}.${raw}`, lowercase hex with a sha256= prefix.
type fakeHook struct {
	mu     sync.Mutex
	bodies []map[string]any
	status int
	reply  string
	srv    *httptest.Server
}

func newFakeHook(t *testing.T) *fakeHook {
	h := &fakeHook{status: 200, reply: `{"ok":true}`}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		ts := r.Header.Get("X-Webhook-Timestamp")
		mac := hmac.New(sha256.New, []byte(watchKey))
		mac.Write([]byte(ts + "." + string(raw)))
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if r.Header.Get("X-Webhook-Signature") != want {
			t.Errorf("bad signature %q", r.Header.Get("X-Webhook-Signature"))
		}
		if n, err := strconv.ParseInt(ts, 10, 64); err != nil || time.Since(time.Unix(n, 0)).Abs() > time.Minute {
			t.Errorf("bad timestamp %q", ts)
		}
		if r.Header.Get("X-Webhook-Id") != "gw-hook" || r.Header.Get("X-Webhook-Delivery") == "" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("headers %v", r.Header)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Errorf("body %s", raw)
		}
		h.mu.Lock()
		st, rep := h.status, h.reply
		h.bodies = append(h.bodies, m)
		h.mu.Unlock()
		w.WriteHeader(st)
		io.WriteString(w, rep)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeHook) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.bodies)
}

func (h *fakeHook) last() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bodies[len(h.bodies)-1]
}

// watchServer has a scheduler that never ticks on its own; tests drive
// tick with their own clock.
func watchServer(t *testing.T) (*Server, string) {
	s, _ := remoteServer(t)
	s.turns.tickEvery = time.Hour
	admin, _, _ := s.Store.AddAdminToken("aioa")
	return s, admin
}

func watchBody(b *fakeBotArk, h *fakeHook, extra string) string {
	until := time.Now().Add(time.Hour).UnixMilli()
	return `{"id":"gw:mid","url":"` + b.srv.URL + `/api/v1/accounts/A/projects/P/messages?limit=50","token":"botark-tok",` +
		`"every_s":5,"until":` + strconv.FormatInt(until, 10) + `,` + extra +
		`"hook":{"url":"` + h.srv.URL + `/hook/GW","id":"gw-hook","secret":"` + watchKey + `"},` +
		`"body":{"type":"message.completed","replyTo":"mid","botId":"bot","status":"done","final":false}}`
}

func TestWatchCallbacks(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)

	for _, bad := range []string{
		`{"id":"","url":"http://x/","hook":{"url":"http://y/","secret":"` + watchKey + `"},"until":9999999999999}`,
		`{"id":"a","url":"ftp://x/","hook":{"url":"http://y/","secret":"` + watchKey + `"},"until":9999999999999}`,
		`{"id":"a","url":"http://x/","hook":{"url":"y","secret":"` + watchKey + `"},"until":9999999999999}`,
		`{"id":"a","url":"http://x/","hook":{"url":"http://y/","secret":"short"},"until":9999999999999}`,
		`{"id":"a","url":"http://x/","hook":{"url":"http://y/","secret":"` + watchKey + `"},"until":1000}`,
		`{"id":"` + strings.Repeat("x", 201) + `","url":"http://x/","hook":{"url":"http://y/","secret":"` + watchKey + `"},"until":9999999999999}`,
	} {
		if w, _ := adminDo(s, "PUT", "/v1/admin/watch", admin, bad); w.Code != 400 {
			t.Fatal("accepted", bad, w.Code)
		}
	}
	w, out := adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, `"quiet_s":20,`))
	if w.Code != 200 || out["watch"].(map[string]any)["id"] != "gw:mid" {
		t.Fatal("put", w.Code, w.Body.String())
	}
	// until is capped at now+6h and every_s clamped
	adminDo(s, "PUT", "/v1/admin/watch", admin, `{"id":"cap","url":"http://127.0.0.1:1/","every_s":1,"until":9999999999999,"hook":{"url":"http://127.0.0.1:1/","secret":"`+watchKey+`"}}`)
	s.turns.mu.Lock()
	c := s.turns.m["cap"].Spec
	s.turns.mu.Unlock()
	if c.Every != 5 || *c.Quiet != 120 || c.Until > time.Now().Add(6*time.Hour).UnixMilli() {
		t.Fatalf("defaults: %+v", c)
	}
	adminDo(s, "DELETE", "/v1/admin/watch/cap", admin, "")

	w, out = adminDo(s, "GET", "/v1/admin/watch", admin, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "botark-tok") || strings.Contains(w.Body.String(), watchKey) || strings.Contains(w.Body.String(), "limit=50") {
		t.Fatal("get leaks", w.Body.String())
	}
	if ws := out["watches"].([]any); len(ws) != 1 || ws[0].(map[string]any)["id"] != "gw:mid" {
		t.Fatal("list", w.Body.String())
	}

	t0 := time.Now()
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	s.turns.tick(at(0))
	if h.count() != 0 {
		t.Fatal("first poll called back")
	}
	s.turns.tick(at(2)) // not due yet
	s.turns.tick(at(5))
	if h.count() != 0 {
		t.Fatal("no change called back")
	}
	b.edit(func(m []map[string]any) { m[1]["text"] = "streaming..." })
	s.turns.tick(at(10))
	if h.count() != 0 {
		t.Fatal("text change called back")
	}
	b.edit(func(m []map[string]any) {
		m[1]["toolCalls"] = []any{map[string]any{"name": "bash", "status": "done"}}
	})
	s.turns.tick(at(15))
	if h.count() != 1 {
		t.Fatal("change: callbacks", h.count())
	}
	got := h.last()
	if got["type"] != "message.completed" || got["replyTo"] != "mid" || got["via"] != "hxoad" || got["id"] == "" || got["createdAt"] == nil || got["watch"] != nil {
		t.Fatalf("body %v", got)
	}
	// the callback carries the messages this poll got (HX-AIOA #1427), so CF does not fetch them again
	carried, _ := got["messages"].([]any)
	if len(carried) != 2 || carried[1].(map[string]any)["id"] != "m2" || carried[1].(map[string]any)["text"] != "streaming..." {
		t.Fatalf("messages %v", got["messages"])
	}
	s.turns.tick(at(20))
	s.turns.tick(at(30))
	if h.count() != 1 {
		t.Fatal("early quiet", h.count())
	}
	s.turns.tick(at(35)) // 20s since the change at 15
	if h.count() != 2 {
		t.Fatal("quiet callback", h.count())
	}
	s.turns.tick(at(40))
	s.turns.tick(at(60))
	s.turns.tick(at(80))
	if h.count() != 2 {
		t.Fatal("quiet sent twice", h.count())
	}
	if w, _ := adminDo(s, "DELETE", "/v1/admin/watch/gw:mid", admin, ""); w.Code != 200 {
		t.Fatal("delete", w.Code)
	}
	if w, _ := adminDo(s, "DELETE", "/v1/admin/watch/gw:mid", admin, ""); w.Code != 200 {
		t.Fatal("delete missing", w.Code)
	}
	if len(s.turns.list()) != 0 {
		t.Fatal("not deleted")
	}
}

func TestWatchLostAfterFails(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, ""))
	t0 := time.Now()
	s.turns.tick(t0)
	b.mu.Lock()
	b.fail = true
	b.mu.Unlock()
	for i := 1; i <= 4; i++ {
		s.turns.tick(t0.Add(time.Duration(5*i) * time.Second))
	}
	if h.count() != 0 || s.turns.list()[0].Fails != 4 {
		t.Fatal("before lost", h.count(), s.turns.list())
	}
	s.turns.tick(t0.Add(25 * time.Second))
	if h.count() != 1 || h.last()["watch"] != "lost" || h.last()["replyTo"] != "mid" || h.last()["messages"] != nil {
		t.Fatal("lost callback", h.count())
	}
	if len(s.turns.list()) != 0 {
		t.Fatal("lost watch kept")
	}
}

func TestWatchStopAndRetry(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, `"quiet_s":0,`))
	t0 := time.Now()
	s.turns.tick(t0)
	b.edit(func(m []map[string]any) { m[1]["jobStatus"] = "done" })
	h.mu.Lock()
	h.status = 503
	h.mu.Unlock()
	s.turns.tick(t0.Add(5 * time.Second))
	if h.count() != 1 || len(s.turns.list()) != 1 {
		t.Fatal("first try", h.count())
	}
	h.mu.Lock()
	h.status, h.reply = 200, `{"ok":true,"watching":false}`
	h.mu.Unlock()
	s.turns.tick(t0.Add(10 * time.Second)) // still pending: sent again
	if h.count() != 2 {
		t.Fatal("retry", h.count())
	}
	if len(s.turns.list()) != 0 {
		t.Fatal("watching:false kept the watch")
	}
}

func TestWatchUntil(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, ""))
	s.turns.tick(time.Now().Add(2 * time.Hour))
	if len(s.turns.list()) != 0 {
		t.Fatal("expired watch kept")
	}
}

func TestWatchPersist(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, ""))
	t0 := time.Now()
	s.turns.tick(t0)
	p := filepath.Join(s.Store.DataDir(), "watches.json")
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal("watches.json", err, fi)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "botark-tok") || !strings.Contains(string(raw), `"last_fp"`) {
		t.Fatal("not saved", string(raw))
	}

	// a restarted hxoad resumes with the recorded fingerprint
	store, err := OpenStore(s.Store.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	s2 := &Server{Store: store, Tunnel: NewTunnelManager(store, "127.0.0.1:7070", "https://hx.example", "")}
	s2.turns.tickEvery = time.Hour
	s2.startWatch()
	if l := s2.turns.list(); len(l) != 1 || l[0].ID != "gw:mid" {
		t.Fatal("not reloaded", l)
	}
	s2.turns.tick(t0.Add(5 * time.Second))
	if h.count() != 0 {
		t.Fatal("reload treated the first poll as a change")
	}
	b.edit(func(m []map[string]any) { m[1]["error"] = "boom" })
	s2.turns.tick(t0.Add(10 * time.Second))
	if h.count() != 1 {
		t.Fatal("change after reload", h.count())
	}
	adminDo(s2, "DELETE", "/v1/admin/watch/gw:mid", admin, "")
	raw, _ = os.ReadFile(p)
	if strings.Contains(string(raw), "botark-tok") {
		t.Fatal("deleted watch still saved")
	}
}

// The real scheduler with a short tick and unit.
func TestWatchLoop(t *testing.T) {
	s, _ := remoteServer(t)
	s.turns.tickEvery = 5 * time.Millisecond
	s.turns.unit = time.Millisecond
	admin, _, _ := s.Store.AddAdminToken("aioa")
	b, h := newFakeBotArk(t), newFakeHook(t)
	if w, _ := adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, `"quiet_s":0,`)); w.Code != 200 {
		t.Fatal("put", w.Code)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(s.turns.list()) == 0 || s.turns.list()[0].LastPoll == 0 {
		if time.Now().After(deadline) {
			t.Fatal("never polled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.edit(func(m []map[string]any) { m[0]["role"] = "system" })
	for h.count() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no callback from the loop")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if h.count() != 1 {
		t.Fatal("callbacks", h.count())
	}
}

func TestWatchCarryCap(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, `"quiet_s":0,`))
	t0 := time.Now()
	s.turns.tick(t0)
	b.edit(func(m []map[string]any) {
		m[1]["jobStatus"] = "done"
		m[1]["text"] = strings.Repeat("x", watchCarryMax)
	})
	s.turns.tick(t0.Add(5 * time.Second))
	if h.count() != 1 || h.last()["messages"] != nil || h.last()["replyTo"] != "mid" {
		t.Fatal("over the cap: callback without messages", h.count())
	}
}

func TestWatchFingerprint(t *testing.T) {
	a, am, err := watchFingerprint([]byte(`[{"id":"1","role":"assistant","text":"a","media":[1]}]`))
	b, bm, _ := watchFingerprint([]byte(`{"messages":[{"id":"1","role":"assistant","content":"bbb","artifacts":[2]}]}`))
	c, _, _ := watchFingerprint([]byte(`{"messages":[{"id":"1","role":"assistant","artifacts":[2,3]}]}`))
	if err != nil || a != b || a == c {
		t.Fatal("fingerprint", err, a, b, c)
	}
	// the messages array as polled, whichever shape the page has (HX-AIOA #1427)
	if string(am) != `[{"id":"1","role":"assistant","text":"a","media":[1]}]` || string(bm) != `[{"id":"1","role":"assistant","content":"bbb","artifacts":[2]}]` {
		t.Fatalf("messages %s %s", am, bm)
	}
	if _, _, err := watchFingerprint([]byte(`{"messages":null}`)); err == nil {
		t.Fatal("null messages accepted")
	}
	if _, _, err := watchFingerprint([]byte(`{"x":1}`)); err == nil {
		t.Fatal("no messages accepted")
	}
}
