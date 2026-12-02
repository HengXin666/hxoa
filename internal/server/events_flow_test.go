package server

import (
	"reflect"
	"testing"
	"time"
)

func TestFlowOf(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	skill := func(m int, real, name, role string) Event {
		return Event{TS: at(m), Op: "read", Real: real, Class: &Class{Kind: "skill", Skill: name, Role: role}}
	}
	ok := 0
	cmd := "go test ./... && git commit -m x && git push"
	evs := []Event{
		skill(0, "/h/.agents/pstack/skills/poteto-mode/SKILL.md", "poteto-mode", "skill_md"),
		skill(1, "/h/.agents/pstack/skills/poteto-mode/playbooks/feature.md", "poteto-mode", "reference"),
		skill(2, "/h/.agents/pstack/skills/architect/SKILL.md", "architect", "skill_md"),
		skill(2, "/h/.agents/skills/hx-tdd/SKILL.md", "hx-tdd", "skill_md"), // not pstack
		{TS: at(3), Op: "write", Repo: &RepoRef{Name: "hxoa"}},
		{TS: at(4), Op: "write", Repo: &RepoRef{Name: "hxoa"}},
		{TS: at(5), Op: "run", Act: "verify", Cmd: cmd},
		{TS: at(6), Op: "commit", Cmd: cmd, Code: &ok, Repo: &RepoRef{Name: "hxoa"}},
		{TS: at(6).Add(time.Millisecond), Op: "run", Act: "ship", Cmd: cmd, Code: &ok},
	}
	f := FlowOf(evs)
	var got []string
	for _, s := range f.Steps {
		got = append(got, s.Stage)
	}
	want := []string{"entry", "playbook", "design", "build", "verify", "commit", "ship"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stages %v", got)
	}
	if f.Steps[3].N != 2 || f.Steps[1].Detail[0] != "feature" || len(f.Flags) != 0 {
		t.Fatalf("flow %+v", f)
	}
	if f.Edges["start>entry"] != 1 || f.Edges["verify>commit"] != 1 {
		t.Fatalf("edges %v", f.Edges)
	}

	// writing before poteto-mode, then committing without a check
	bad := FlowOf([]Event{
		{TS: at(0), Op: "write"},
		{TS: at(1), Op: "commit", Code: &ok},
	})
	if !reflect.DeepEqual(bad.Flags, []string{"build_before_entry", "commit_unverified"}) {
		t.Fatalf("flags %v", bad.Flags)
	}
	// a failed check leaves the change unverified
	bad1 := 1
	fl := FlowOf([]Event{
		skill(0, "/h/.agents/pstack/skills/poteto-mode/SKILL.md", "poteto-mode", "skill_md"),
		{TS: at(1), Op: "write"},
		{TS: at(2), Op: "run", Act: "verify", Code: &bad1},
		{TS: at(3), Op: "commit", Code: &ok},
	})
	if !reflect.DeepEqual(fl.Flags, []string{"no_playbook", "commit_unverified"}) || fl.Steps[2].Fail != 1 {
		t.Fatalf("failed check %+v", fl)
	}
	if FlowOf([]Event{skill(0, "/r/.agents/skills/x/SKILL.md", "x", "skill_md")}) != nil {
		t.Fatal("non-pstack session has a flow")
	}
	if k := runKinds("cd web/ui && npm run build && git push origin main"); !reflect.DeepEqual(k, []string{"verify", "ship"}) {
		t.Fatalf("kinds %v", k)
	}
}
