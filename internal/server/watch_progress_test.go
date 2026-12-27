package server

import (
	"testing"
	"time"
)

// HX-AIOA #23111: a change that only moves tool calls waits 60 s after the
// last callback; a new message, status, error or attachment keeps the 10 s
// window and also carries the tool calls held so far.
func TestWatchProgressMerge(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, `"quiet_s":0,`))
	t0 := time.Now()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	poll := func(sec int) {
		s.turns.mu.Lock()
		e := s.turns.m["gw:mid"]
		e.busy = true
		s.turns.mu.Unlock()
		s.turns.step(e, at(sec))
	}
	tools := func(st ...string) {
		b.edit(func(m []map[string]any) {
			var tc []any
			for _, x := range st {
				tc = append(tc, map[string]any{"name": "bash", "status": x})
			}
			m[1]["toolCalls"] = tc
		})
	}
	poll(0) // first look only records
	tools("done")
	poll(1)
	if h.count() != 1 {
		t.Fatal("first change after quiet should go at once", h.count())
	}
	// tool calls keep moving: held past the 10 s window, sent at 60 s
	tools("done", "running")
	poll(12)
	tools("done", "done")
	poll(30)
	if h.count() != 1 {
		t.Fatal("tool-call-only change sent inside 60 s", h.count())
	}
	s.turns.mu.Lock()
	next := s.turns.m["gw:mid"].nextPoll
	s.turns.mu.Unlock()
	if next.After(at(61)) {
		t.Fatal("held progress would wait past 60 s", next.Sub(t0))
	}
	poll(61)
	if h.count() != 2 {
		t.Fatal("progress not sent after 60 s", h.count())
	}
	// progress pending, then the reply finishes: milestone goes at the 10 s window
	tools("done", "done", "running")
	poll(65)
	b.edit(func(m []map[string]any) { m[1]["jobStatus"] = "done" })
	poll(70)
	if h.count() != 2 {
		t.Fatal("milestone sent inside the 10 s window", h.count())
	}
	poll(71)
	if h.count() != 3 {
		t.Fatal("milestone held like progress", h.count())
	}
	c := h.last()["messages"].([]any)
	m := c[1].(map[string]any)
	if m["jobStatus"] != "done" || len(m["toolCalls"].([]any)) != 3 {
		t.Fatalf("milestone callback did not carry the latest messages %v", m)
	}
	// a new message is a milestone too
	b.edit(func(m []map[string]any) {})
	b.mu.Lock()
	b.msgs = append(b.msgs, map[string]any{"id": "m3", "role": "assistant", "jobStatus": "running"})
	b.mu.Unlock()
	poll(82)
	if h.count() != 4 {
		t.Fatal("new message held like progress", h.count())
	}
}

func TestWatchProgressMergeOff(t *testing.T) {
	s, admin := watchServer(t)
	b, h := newFakeBotArk(t), newFakeHook(t)
	adminDo(s, "PUT", "/v1/admin/watch", admin, watchBody(b, h, `"merge_s":0,"quiet_s":0,`))
	t0 := time.Now()
	s.turns.tick(t0)
	for i := 1; i <= 3; i++ {
		st := "done"
		if i%2 == 0 {
			st = "running"
		}
		b.edit(func(m []map[string]any) { m[1]["toolCalls"] = []any{map[string]any{"name": "bash", "status": st}} })
		s.turns.mu.Lock()
		e := s.turns.m["gw:mid"]
		e.busy = true
		s.turns.mu.Unlock()
		s.turns.step(e, t0.Add(time.Duration(i)*time.Second))
	}
	if h.count() != 3 {
		t.Fatal("merge_s 0 should send every tool-call change", h.count())
	}
}
