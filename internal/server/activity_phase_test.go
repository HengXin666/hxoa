package server

import (
	"strings"
	"testing"
	"time"
)

func phaseNames(x AgentActivity) string {
	var out []string
	for _, p := range x.Phases {
		out = append(out, string(p.Phase))
	}
	return strings.Join(out, " ")
}

// One task walked end to end: the lane reads as the phases the owner would name.
func TestPhasesOfATask(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1", Agent: "", WS: "proj"}
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	run := func(m int, cmd string, dur int, res execOutcome) {
		id := a.execStart(w, at(m), cmd, "", false)
		a.execEnd(w.key(), id, at(m+dur), time.Duration(dur)*time.Minute, res)
	}

	a.op(w, at(0), "read", "", "AGENTS.md", "")
	a.ckpt(w, at(1), Ckpt{Phase: "mode", Decision: "feature"}, nil)
	a.op(w, at(2), "write", "replace", "a.go", "a.go")
	a.op(w, at(3), "read", "", "b.go", "") // reading while coding stays coding
	a.op(w, at(4), "write", "replace", "b.go", "b.go")
	run(5, "nice -n 19 go test ./...", 2, execFailed)
	a.op(w, at(8), "write", "replace", "a.go", "a.go") // fixing a red test is still coding
	run(9, "go test ./...", 1, execOK)
	run(11, "git push -u origin feat/37-x", 0, execOK)
	run(12, "gh pr create --title x --body 'Closes #37'", 0, execOK)
	a.ckpt(w, at(13), Ckpt{Phase: "blind-review", Decision: "盲审第 1 轮"}, nil)
	a.op(w, at(30), "write", "replace", "a.go", "a.go") // sent back
	run(32, "go test ./...", 1, execOK)
	run(34, "git push", 0, execOK)
	run(35, "gh pr checks 38 --watch", 6, execOK)
	run(42, "gh pr merge 38 --squash", 0, execOK)

	x := findAgent(t, a.snapshot(at(43)), "t1:")
	want := "read code verify code verify ship review rework verify ship merge"
	if got := phaseNames(x); got != want {
		t.Fatalf("phases\n got %s\nwant %s", got, want)
	}
	if x.Reviews != 1 || x.Reworks != 1 {
		t.Fatalf("loops: reviews %d reworks %d", x.Reviews, x.Reworks)
	}
	if v := x.Phases[2]; v.Fail != 1 || !v.End.Equal(at(7)) {
		t.Fatalf("failed verify: %+v", v)
	}
	if s := x.Phases[5]; !s.Start.Equal(at(11)) || !s.End.Equal(at(12)) {
		t.Fatalf("ship span: %+v", s)
	}
	if r := x.Phases[6]; !r.Hint || r.Detail != "盲审第 1 轮" {
		t.Fatalf("review from checkpoint: %+v", r)
	}
	if c := x.Phases[9]; !c.End.Equal(at(41)) || !strings.Contains(c.Detail, "gh pr checks") {
		t.Fatalf("CI wait: %+v", c)
	}
}

func TestPhaseHints(t *testing.T) {
	for _, c := range []struct {
		ck   Ckpt
		want phaseKind
		hint bool
	}{
		{Ckpt{Phase: "phase", Decision: "review 第二轮"}, phReview, true},
		{Ckpt{Phase: "blocked", Decision: "等用户确认方案"}, phBlocked, true},
		{Ckpt{Phase: "等待用户", Decision: "x"}, phBlocked, true},
		{Ckpt{Phase: "verify", Decision: "go test 通过"}, phVerify, true},
		{Ckpt{Phase: "prepare", Decision: "x"}, phRead, false}, // "pr" must be a whole word
		{Ckpt{Phase: "decision", Decision: "x"}, phRead, false},
		{Ckpt{Phase: "task1", Decision: "x"}, phRead, false},
	} {
		s := ckptSig(c.ck)
		if s.kind != c.want || s.hint != c.hint {
			t.Errorf("%+v: %s hint=%v, want %s hint=%v", c.ck, s.kind, s.hint, c.want, c.hint)
		}
	}
	for cmd, want := range map[string]phaseKind{
		"git push origin HEAD:main":              phMerge,
		"cd x && git push -u origin feat/main-y": phShip,
		"gh run watch 123":                       phShip,
		"gh pr diff 12 | head":                   phReview,
		"npm run build && git status":            phVerify,
		"grep -rn foo .":                         phRead,
	} {
		if got := execSig(cmd).kind; got != want {
			t.Errorf("%q: %s, want %s", cmd, got, want)
		}
	}
}

// Blocked lasts while the lane waits; the next read means it picked up again.
func TestBlockedThenResume(t *testing.T) {
	var a activity
	w := actWho{Tok: "t2", Agent: "cr", WS: "proj"}
	a.op(w, t0, "write", "write", "a.go", "a.go")
	a.ckpt(w, t0.Add(time.Minute), Ckpt{Phase: "blocked", Decision: "等用户给 token"}, nil)
	x := findAgent(t, a.snapshot(t0.Add(50*time.Minute)), "t2:cr")
	if got := phaseNames(x); got != "code blocked" {
		t.Fatalf("waiting: %s", got)
	}
	a.op(w, t0.Add(55*time.Minute), "read", "", "a.go", "")
	if got := phaseNames(findAgent(t, a.snapshot(t0.Add(56*time.Minute)), "t2:cr")); got != "code blocked read" {
		t.Fatalf("resumed: %s", got)
	}
}
