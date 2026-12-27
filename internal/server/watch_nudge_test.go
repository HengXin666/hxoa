package server

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// nudgeDo posts a gateway callback the way the AIOA Worker forwards it.
func nudgeDo(s *Server, query, body, secret string, ts time.Time, delivery string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", nudgePath+"?"+query, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.9:1234"
	t := strconv.FormatInt(ts.Unix(), 10)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Webhook-Id", "gw-hook")
	r.Header.Set("X-Webhook-Timestamp", t)
	r.Header.Set("X-Webhook-Delivery", delivery)
	r.Header.Set("X-Webhook-Signature", "sha256=00,"+WatchSign(secret, t, []byte(body)))
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	return w
}

// nudgeWait polls cond for up to a second (the nudge polls on its own goroutine).
func nudgeWait(cond func() bool) bool {
	for i := 0; i < 100; i++ {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

func TestWatchNudge(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	if w, _ := adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, "")); w.Code != 200 {
		t.Fatal("put", w.Code, w.Body.String())
	}
	t0 := time.Now()
	s.turns.tick(t0) // first look only records
	body := `{"type":"message.completed","replyTo":"mid","status":"done","final":false}`
	q := "gw=gw&watch=gw%3Amid"

	// not watched, wrong secret, stale timestamp, mismatched gw: refused, no poll
	if w := nudgeDo(s, "gw=gw&watch=gw%3Aother", body, watchKey, t0, "d0"); w.Code != 404 {
		t.Fatal("unknown watch", w.Code)
	}
	if w := nudgeDo(s, q, body, "another-secret-123456", t0, "d0"); w.Code != 401 {
		t.Fatal("bad signature", w.Code)
	}
	if w := nudgeDo(s, q, body, watchKey, t0.Add(-6*time.Minute), "d0"); w.Code != 401 {
		t.Fatal("stale", w.Code)
	}
	if w := nudgeDo(s, "gw=x&watch=gw%3Amid", body, watchKey, t0, "d0"); w.Code != 400 {
		t.Fatal("gw mismatch", w.Code)
	}

	// a change: the nudge polls now and calls back once, carrying the messages
	b.edit(func(m []map[string]any) { m[1]["jobStatus"] = "done" })
	if w := nudgeDo(s, q, body, watchKey, t0, "d1"); w.Code != 202 {
		t.Fatal("nudge", w.Code, w.Body.String())
	}
	if !nudgeWait(func() bool { return h.count() == 1 }) {
		t.Fatal("nudge did not call back", h.count())
	}
	if got := h.last(); got["via"] != "hxoad" || got["messages"] == nil {
		t.Fatalf("callback %v", got)
	}
	// the same delivery again polls nothing
	b.edit(func(m []map[string]any) { m[1]["media"] = []any{"img"} })
	if w := nudgeDo(s, q, body, watchKey, t0, "d1"); w.Code != 200 || !strings.Contains(w.Body.String(), "duplicate") {
		t.Fatal("duplicate", w.Code, w.Body.String())
	}
	time.Sleep(100 * time.Millisecond)
	if h.count() != 1 {
		t.Fatal("duplicate delivery polled", h.count())
	}
	// a fresh delivery polls, but the change lands inside the 10 s merge
	// window (HX-AIOA #23241): held, then the first tick after the window
	// sends it with the newest messages
	if w := nudgeDo(s, q, body, watchKey, t0, "d2"); w.Code != 202 {
		t.Fatal("nudge 2", w.Code)
	}
	time.Sleep(100 * time.Millisecond)
	if h.count() != 1 {
		t.Fatal("change inside the merge window called back at once", h.count())
	}
	b.edit(func(m []map[string]any) { m[1]["text"] = "later" })
	s.turns.tick(time.Now().Add(11 * time.Second))
	if h.count() != 2 {
		t.Fatal("held change not sent after the window", h.count())
	}
	if c := h.last()["messages"].([]any); c[1].(map[string]any)["text"] != "later" {
		t.Fatalf("held callback did not carry the newest messages %v", c)
	}
	// no change since the last poll: polls but sends nothing
	if w := nudgeDo(s, q, body, watchKey, t0, "d3"); w.Code != 202 {
		t.Fatal("nudge 3", w.Code)
	}
	time.Sleep(100 * time.Millisecond)
	if h.count() != 2 {
		t.Fatal("unchanged nudge called back", h.count())
	}
	st := s.nudges.snapshot()
	if st.OK != 3 || st.Dup != 1 || st.Denied != 2 || st.Missing != 1 {
		t.Fatalf("stats %+v", st)
	}
	if w, _ := adminDo(s, "GET", "/v1/admin/watch", admin, ""); !strings.Contains(w.Body.String(), `"nudge"`) {
		t.Fatal("stats not shown", w.Body.String())
	}
}

func TestWatchNudgeBusy(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, ""))
	now := time.Now()
	s.turns.mu.Lock()
	e := s.turns.m["gw:mid"]
	e.busy, e.nextPoll = true, now.Add(time.Hour)
	s.turns.mu.Unlock()
	s.turns.nudge("gw:mid", now)
	s.turns.mu.Lock()
	again := e.nextPoll.IsZero()
	s.turns.mu.Unlock()
	if !again {
		t.Fatal("a nudge during a poll should ask the next tick to poll")
	}
	s.turns.nudge("missing", now) // no watch: nothing happens
}
