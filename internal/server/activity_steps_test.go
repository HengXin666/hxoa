package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

func stepLine(x AgentActivity) string {
	var out []string
	for _, s := range x.Steps {
		out = append(out, string(s.State[0])+":"+s.Title)
	}
	return strings.Join(out, " ")
}

// A playbook-seeded lane: checkpoints tick items off in order, each closed
// step keeps what it consumed and reads as one line.
func TestStepsFromCheckpoints(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1", WS: "proj"}
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	run := func(m int, cmd string, res execOutcome) {
		id := a.execStart(w, at(m), cmd, "", false)
		a.execEnd(w.key(), id, at(m), 0, res)
	}

	a.op(w, at(0), "read", "", "AGENTS.md", "")
	a.ckpt(w, at(1), Ckpt{Phase: "mode", Decision: "feature", Steps: []string{"trace", "implement", "verify", "open PR"}}, nil)
	a.op(w, at(2), "read", "", "internal/server/a.go", "")
	a.ckpt(w, at(5), Ckpt{Phase: "design", Decision: "shape chosen"}, nil)
	a.op(w, at(6), "write", "replace", "internal/server/a.go", "internal/server/a.go")
	a.op(w, at(7), "write", "replace", "internal/server/b.go", "internal/server/b.go")
	run(8, "nice -n 19 ionice -c3 go test ./...", execFailed)
	a.op(w, at(9), "write", "replace", "internal/server/a.go", "internal/server/a.go")
	run(10, "nice -n 19 ionice -c3 go test ./...", execOK)
	run(11, "ls", execOK)
	closed, _ := a.ckpt(w, at(12), Ckpt{Phase: "impl", Decision: "a and b written"}, nil)
	run(13, "go vet ./...", execOK)

	x := findAgent(t, a.snapshot(at(14)), "t1:")
	if got, want := stepLine(x), "d:mode: feature d:trace d:implement c:verify p:open PR"; got != want {
		t.Fatalf("steps\n got %s\nwant %s", got, want)
	}
	impl := x.Steps[2]
	if impl.Stats.N["write"] != 3 || len(impl.Stats.Top["write"]) != 2 || impl.Stats.N["test"] != 2 || impl.Stats.N["test_fail"] != 1 || impl.Stats.N["cmd"] != 3 {
		t.Fatalf("implement stats: %+v", impl.Stats)
	}
	if want := "改 2 个文件 (internal/server/), go test ./... ×2 (1 失败)"; impl.Summary != want {
		t.Fatalf("summary\n got %s\nwant %s", impl.Summary, want)
	}
	if impl.Note != "a and b written" || !impl.Start.Equal(at(5)) || !impl.End.Equal(at(12)) {
		t.Fatalf("implement span: %+v", impl)
	}
	if closed == nil || closed.N["write"] != 3 {
		t.Fatalf("closed stats for the log: %+v", closed)
	}
	if cur := x.Steps[3]; cur.Stats.N["build"] != 1 || cur.Phase != phVerify || !cur.Start.Equal(at(12)) {
		t.Fatalf("current step: %+v", cur)
	}
}

// --step maps a checkpoint to its item; after that only --step moves the
// cursor, so finer checkpoints in between do not tick items off.
func TestStepsExplicit(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1"}
	a.ckpt(w, t0, Ckpt{Phase: "plan", Decision: "a; b; c", Steps: []string{"a", "b", "c"}}, nil)
	a.op(w, t0.Add(time.Minute), "write", "write", "x.go", "x.go")
	a.ckpt(w, t0.Add(2*time.Minute), Ckpt{Phase: "impl", Decision: "a and b", Step: 2}, nil)
	a.op(w, t0.Add(3*time.Minute), "write", "write", "y.go", "y.go")
	a.ckpt(w, t0.Add(4*time.Minute), Ckpt{Phase: "fix", Decision: "small fix"}, nil)
	x := findAgent(t, a.snapshot(t0.Add(5*time.Minute)), "t1:")
	if got, want := stepLine(x), "d:b d:small fix c:c"; got != want {
		t.Fatalf("steps\n got %s\nwant %s", got, want)
	}
}

// With no checkpoint the lane's phases are its steps, each with its own stats.
func TestStepsFallBackToPhases(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1"}
	a.op(w, t0, "read", "", "a.go", "")
	a.op(w, t0.Add(time.Minute), "write", "write", "a.go", "a.go")
	id := a.execStart(w, t0.Add(2*time.Minute), "go test ./...", "", false)
	x := findAgent(t, a.snapshot(t0.Add(2*time.Minute)), "t1:")
	var got []string
	for _, s := range x.Steps {
		got = append(got, string(s.Phase)+"/"+string(s.State))
	}
	if strings.Join(got, " ") != "read/done code/done verify/current" || x.Steps[1].Summary != "改 1 个文件" {
		t.Fatalf("phase steps: %v %+v", got, x.Steps)
	}
	a.execEnd(w.key(), id, t0.Add(3*time.Minute), time.Minute, execOK)
}

// A restart replays the log: a closed step's stats come from its checkpoint
// line, including counts the log has no other event for.
func TestStepsReplay(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ev := func(ago time.Duration, e Event) Event {
		e.TS, e.Tok, e.Label, e.WS = now.Add(-ago), "t1", "hark", "proj"
		return e
	}
	saved := &StepStats{N: map[string]int{"cmd": 7, "write": 2}, Top: map[string][]StatItem{"write": {{V: "a.go", N: 1}, {V: "b.go", N: 1}}}}
	evs := []Event{
		ev(5*time.Minute, Event{Op: "ckpt", Ckpt: &Ckpt{Phase: "mode", Decision: "feature", Steps: []string{"one", "two"}}}),
		ev(4*time.Minute, Event{Op: "write", Act: "write", Path: "a.go"}),
		ev(3*time.Minute, Event{Op: "ckpt", Ckpt: &Ckpt{Phase: "impl", Decision: "one done"}, Stats: saved}),
	}
	var sb strings.Builder
	for _, e := range evs {
		b, _ := json.Marshal(e)
		sb.Write(append(b, '\n'))
	}
	os.WriteFile(filepath.Join(dir, now.Format("2006-01-02")+".jsonl"), []byte(sb.String()), 0o600)

	var a activity
	a.replay(dir, nil, now)
	x := findAgent(t, a.snapshot(now), "t1:")
	if got, want := stepLine(x), "d:one c:two"; got != want {
		t.Fatalf("steps\n got %s\nwant %s", got, want)
	}
	if s := x.Steps[0].Stats; s.N["cmd"] != 7 || s.N["write"] != 2 || x.Steps[0].Summary != "改 2 个文件" {
		t.Fatalf("replayed stats: %+v %q", s, x.Steps[0].Summary)
	}
}

func TestPlaybookSteps(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".agents/pstack/skills/poteto-mode/playbooks")
	os.MkdirAll(dir, 0o700)
	md := "### Feature\n\nIntro.\n\n1. Trace the affected subsystem.\n2. `architect` for the shape.\n   - nested\n3. Delegate code-writing to a subagent (default x). More.\n4. If the design is contested, `interrogate` before shipping.\n5. Run **Opening a PR**.\n"
	os.WriteFile(filepath.Join(dir, "feature.md"), []byte(md), 0o600)
	got := strings.Join(playbookSteps(home, "Feature"), "|")
	want := "Trace the affected subsystem|architect for the shape|Delegate code-writing to a subagent|If the design is contested, interrogate before shipping|Run Opening a PR"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if playbookSteps(home, "../x") != nil || playbookSteps("", "feature") != nil {
		t.Fatal("bad names or no home must give nothing")
	}
}

func TestShortCmd(t *testing.T) {
	for in, want := range map[string]string{"nice -n 19 ionice -c3 go test ./...": "go test ./...", "env A=1 npm run build": "npm run build", "go vet": "go vet"} {
		if got := shortCmd(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func planCkpt(items ...proto.PlanItem) Ckpt {
	return Ckpt{Phase: "plan", Decision: "plan", Plan: &proto.PlanSpec{Issue: "#7", Arch: "x", Items: items}}
}

func pi(id string, files ...string) proto.PlanItem {
	return proto.PlanItem{ID: id, Title: "T" + id, How: "h", Files: files, Check: "c"}
}

// Revisions keep a version history with what changed, and items keep their
// progress across them; an insert is not a move; a no-change revision
// answers the pending input.
func TestPlanRevisions(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1"}
	a.ckpt(w, t0, planCkpt(pi("a", "srv/"), pi("b"), pi("c")), nil)
	a.ckpt(w, t0.Add(time.Minute), Ckpt{Phase: "step", Decision: "go", Item: "a", Status: "start"}, nil)
	a.ckpt(w, t0.Add(2*time.Minute), Ckpt{Phase: "input", Decision: "去掉 c, 加 d"}, nil)
	if g := a.gate(w.key()); g.pending == "" || !g.active || g.finished {
		t.Fatalf("gate after input: %+v", g)
	}
	c := planCkpt(pi("a", "srv/", "ui/"), pi("d"), pi("b"))
	c.Input, c.Reason = "去掉 c, 加 d", "用户改需求"
	a.ckpt(w, t0.Add(3*time.Minute), c, nil)
	nc := Ckpt{Phase: "plan", Decision: "不变", NoChange: true, Input: "好的", Reason: "只是确认"}
	a.ckpt(w, t0.Add(4*time.Minute), nc, nil)

	x := findAgent(t, a.snapshot(t0.Add(5*time.Minute)), "t1:")
	if x.Spec == nil || x.Spec.V != 3 || x.Spec.Pending != "" || len(x.Spec.Revs) != 3 {
		t.Fatalf("spec: %+v", x.Spec)
	}
	r := x.Spec.Revs[1]
	if strings.Join(r.Added, ",") != "d" || strings.Join(r.Dropped, ",") != "c" || strings.Join(r.Changed, ",") != "a: files" || r.Moved || r.Input != "去掉 c, 加 d" {
		t.Fatalf("v2: %+v", r)
	}
	if !x.Spec.Revs[2].NoChange {
		t.Fatalf("v3: %+v", x.Spec.Revs[2])
	}
	if got := stepLine(x); got != "c:Ta p:Td p:Tb d:Tc" {
		t.Fatalf("steps %s", got)
	}
	if s := x.Steps[1]; s.V != 2 || x.Steps[0].CV != 2 || x.Steps[3].Note != "用户改需求" {
		t.Fatalf("versions: %+v %+v", x.Steps[1], x.Steps[3])
	}
	if x.Plan == nil || len(x.Plan.Steps) != 3 {
		t.Fatalf("legacy plan: %+v", x.Plan)
	}
}

// Ops count toward the started item; writes outside its planned files,
// activity with no item started and a slow item are flagged.
func TestPlanItemStats(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1"}
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	a.ckpt(w, at(0), planCkpt(pi("a", "srv/"), pi("b", "ui/"), pi("c")), nil)
	a.op(w, at(1), "write", "write", "notes.md", "notes.md") // before any item
	a.ckpt(w, at(2), Ckpt{Phase: "step", Decision: "start", Item: "a", Status: "start"}, nil)
	a.op(w, at(3), "write", "write", "srv/x.go", "srv/x.go")
	a.op(w, at(4), "write", "write", "docs/y.md", "docs/y.md")
	id := a.execStart(w, at(5), "go test ./...", "", false)
	a.execEnd(w.key(), id, at(6), time.Minute, execFailed)
	st, _ := a.ckpt(w, at(7), Ckpt{Phase: "step", Decision: "srv 写完", Item: "a", Status: "done"}, nil)
	if st == nil || st.N["write"] != 2 || st.N["test_fail"] != 1 {
		t.Fatalf("done stats: %+v", st)
	}
	a.ckpt(w, at(8), Ckpt{Phase: "step", Decision: "start", Item: "b", Status: "start"}, nil)
	a.ckpt(w, at(10), Ckpt{Phase: "step", Decision: "ui", Item: "b", Status: "done"}, nil)
	a.ckpt(w, at(11), Ckpt{Phase: "step", Decision: "start", Item: "c", Status: "start"}, nil)
	a.op(w, at(12), "write", "write", "c.go", "c.go")

	x := findAgent(t, a.snapshot(at(60)), "t1:")
	sa := x.Steps[0]
	if sa.State != stepDone || strings.Join(sa.Off, ",") != "docs/y.md" || !slices.Contains(sa.Drift, "off_files") || sa.Note != "srv 写完" {
		t.Fatalf("item a: %+v", sa)
	}
	if sc := x.Steps[2]; sc.State != stepCurrent || !slices.Contains(sc.Drift, "slow") {
		t.Fatalf("item c: %+v", sc)
	}
	if l := x.Steps[3]; l.Src != "loose" || l.Stats.N["write"] != 1 {
		t.Fatalf("loose: %+v", l)
	}
	if _, err := a.ckpt(w, at(61), Ckpt{Phase: "step", Decision: "x", Item: "nope", Status: "done"}, nil); err == nil {
		t.Fatal("unknown item accepted")
	}
}
