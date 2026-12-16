package server

import "testing"

func TestActivitySessionsSplitLanes(t *testing.T) {
	var a activity
	p := actPlace{"hxoa", "/w/hxoa", true}
	one := actWho{Tok: "t1", Label: "hark", Sess: "s1", WS: "hxoa", Client: "2.19.0", Pstack: "enforce"}
	two := actWho{Tok: "t1", Label: "hark", Sess: "s2", WS: "HX-Home", Home: true}
	p.on(&one)
	p.on(&two)
	a.op(one, t0, "read", "", "a.go", "")
	a.op(two, t0, "read", "", "AGENTS.md", "")
	snap := a.snapshot(t0)
	if n := len(snap.Agents); n != 2 {
		t.Fatalf("parallel sessions on one token: %d lanes, want 2", n)
	}
	x := findAgent(t, snap, "t1:@s2")
	if x.Space != "hxoa" || x.Root != "/w/hxoa" || x.WS != "HX-Home" || !x.Attach || x.Session != "s2" {
		t.Fatalf("home request filed outside its connection's workspace: %+v", x)
	}
	// a replayed event carries no client fields; the lane keeps what a live request told it
	a.op(actWho{Tok: "t1", Label: "hark", Sess: "s1", WS: "hxoa"}, t0, "read", "", "b.go", "")
	if y := findAgent(t, a.snapshot(t0), "t1:@s1"); y.Client != "2.19.0" || y.Pstack != "enforce" || y.Space != "hxoa" {
		t.Fatalf("lane lost its connection fields: %+v", y)
	}
	// clients without a session keep the old id
	a.op(actWho{Tok: "t2", Label: "codex"}, t0, "read", "", "c.go", "")
	findAgent(t, a.snapshot(t0), "t2:")
}
