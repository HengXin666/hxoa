package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func kinds(x AgentActivity) (out []attnKind) {
	for _, a := range x.Attention {
		out = append(out, a.Kind)
	}
	return out
}

func TestActivityAttentionExec(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1", Agent: "w1"}
	lane := func(at time.Time) AgentActivity { return findAgent(t, a.snapshot(at), "t1:w1") }

	id := a.execStart(w, t0, "npm test", "", false)
	a.execEnd(w.key(), id, t0.Add(time.Second), time.Second, execFailed)
	x := lane(t0.Add(2 * time.Second))
	if k := kinds(x); len(k) != 1 || k[0] != attnExecFailed || x.Attention[0].Text != "npm test" || x.Fails != 1 {
		t.Fatalf("failed exec: %+v", x.Attention)
	}
	id = a.execStart(w, t0.Add(time.Minute), "npm test", "", false)
	a.execEnd(w.key(), id, t0.Add(2*time.Minute), time.Minute, execOK)
	x = lane(t0.Add(2 * time.Minute))
	if len(x.Attention) != 0 || x.LastErr == nil || x.LastErr.Kind != attnExecFailed || x.Fails != 1 {
		t.Fatalf("a passing exec closes it, the last error stays: %+v %+v", x.Attention, x.LastErr)
	}

	a.execStart(w, t0.Add(3*time.Minute), "go test ./...", "", true)
	if k := kinds(lane(t0.Add(7 * time.Minute))); len(k) != 0 {
		t.Fatalf("4 minutes is not long yet: %v", k)
	}
	x = lane(t0.Add(9 * time.Minute))
	if k := kinds(x); len(k) != 1 || k[0] != attnLongExec || !x.Attention[0].At.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("long exec: %+v", x.Attention)
	}
}

func TestActivityAttentionStalledPlan(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1"}
	a.ckpt(w, t0, Ckpt{Phase: "plan", Decision: "a; b", Steps: []string{"a", "b"}}, nil)
	a.ckpt(w, t0, Ckpt{Phase: "impl", Decision: "a", Step: 1}, nil)
	if k := kinds(findAgent(t, a.snapshot(t0.Add(9*time.Minute)), "t1:")); len(k) != 0 {
		t.Fatalf("not quiet long enough: %v", k)
	}
	x := findAgent(t, a.snapshot(t0.Add(11*time.Minute)), "t1:")
	if k := kinds(x); len(k) != 1 || k[0] != attnStalled || x.Attention[0].Text != "b" || x.Ckpts != 2 {
		t.Fatalf("stalled: %+v ckpts %d", x.Attention, x.Ckpts)
	}
	a.ckpt(w, t0.Add(12*time.Minute), Ckpt{Phase: "verify", Decision: "b", Step: 2}, nil)
	if k := kinds(findAgent(t, a.snapshot(t0.Add(30*time.Minute)), "t1:")); len(k) != 0 {
		t.Fatalf("a finished plan is not stalled: %v", k)
	}
}

// Commit gate and pstack outcomes arrive through the event tap, as live
// events and on replay alike.
func TestActivityAttentionGate(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1", Agent: "w1"}
	a.op(w, t0, "connect", "", "", "")
	no, yes := false, true
	ev := func(at time.Duration, e Event) { e.TS, e.Tok, e.Agent = t0.Add(at), "t1", "w1"; a.enrich(e) }
	lane := func() AgentActivity { return findAgent(t, a.snapshot(t0.Add(time.Minute)), "t1:w1") }

	ev(time.Second, Event{Op: "gate", OK: &no, Failed: []string{"lint", "test"}})
	ev(2*time.Second, Event{Op: "pstack", Act: "mode", Via: string(PstackEnforce), Path: "a.go"})
	ev(3*time.Second, Event{Op: "pstack", Act: "mode", Via: string(PstackHint), Path: "b.go"})
	x := lane()
	if k := kinds(x); len(k) != 2 || k[0] != attnGateFailed || k[1] != attnDenied || !strings.Contains(x.Attention[0].Text, "lint, test") ||
		!strings.Contains(x.Attention[1].Text, "a.go") || x.Fails != 2 {
		t.Fatalf("gate and pstack: %+v", x.Attention)
	}
	ev(4*time.Second, Event{Op: "gate", OK: &no, Skipped: true})
	a.op(w, t0.Add(5*time.Second), "write", "patch", "a.go", "a.go")
	if k := kinds(lane()); len(k) != 2 || k[0] != attnGateFailed || k[1] != attnSkipCheck {
		t.Fatalf("a write closes the denial, a skip stays: %v", k)
	}
	ev(6*time.Second, Event{Op: "gate", OK: &yes})
	if x := lane(); len(x.Attention) != 0 || x.LastErr == nil || x.LastErr.Kind != attnSkipCheck {
		t.Fatalf("a passing gate closes both: %+v %+v", x.Attention, x.LastErr)
	}
}

// Every item carries an id unique across lanes, and attention is never null.
func TestActivityItemIDs(t *testing.T) {
	var a activity
	a.op(actWho{Tok: "t1"}, t0, "read", "", "a", "")
	a.op(actWho{Tok: "t2"}, t0, "read", "", "a", "")
	a.execStart(actWho{Tok: "t1"}, t0, "ls", "", false)
	seen := map[int]bool{}
	for _, x := range a.snapshot(t0).Agents {
		for _, it := range x.Recent {
			if it.ID == 0 || seen[it.ID] {
				t.Fatalf("id %d reused or zero", it.ID)
			}
			seen[it.ID] = true
		}
		b, _ := json.Marshal(x)
		if !strings.Contains(string(b), `"attention":[]`) {
			t.Fatalf("attention not an empty list: %s", b)
		}
	}
}

// Exit 1 from a search, a compare or a test is an answer, not a failure: it
// stays in the op stream as not ok but opens no reason and adds no fail.
func TestActivityQuietExits(t *testing.T) {
	cases := []struct {
		cmd  string
		code int
		attn bool
	}{
		{"grep -rn foo internal", 1, false},
		{"grep -rn foo internal", 2, true},
		{"cd web/ui && rg useRoute src", 1, false},
		{"FOO=1 git diff --stat | grep -c x", 1, false},
		{"diff a b", 1, false},
		{"[ -f go.mod ]", 1, false},
		{"rg foo | head -1", 1, true},
		{"npm test", 1, true},
	}
	for _, c := range cases {
		var a activity
		w := actWho{Tok: "t1", Agent: "w1"}
		id := a.execStart(w, t0, c.cmd, "", false)
		a.execEnd(w.key(), id, t0.Add(time.Second), time.Second, execResult(c.cmd, c.code))
		x := findAgent(t, a.snapshot(t0.Add(2*time.Second)), "t1:w1")
		if got := len(x.Attention) > 0; got != c.attn || (x.Fails > 0) != c.attn {
			t.Fatalf("%q exit %d: attention %+v fails %d", c.cmd, c.code, x.Attention, x.Fails)
		}
		if r := x.Recent[len(x.Recent)-1]; r.OK == nil || *r.OK {
			t.Fatalf("%q exit %d still shows as not ok in the stream: %+v", c.cmd, c.code, r)
		}
	}
}
