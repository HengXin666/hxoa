package server

import (
	"testing"
	"time"
)

func TestCoverageAndSkills(t *testing.T) {
	t0 := time.Now()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	evs := []Event{
		{TS: at(0), Op: "read", Via: "login", Real: "/h/AGENTS.md", Class: &Class{Kind: "agents_md", Layer: "home"}},
		{TS: at(1), Op: "read", Path: "s/x/refs/a.md", Class: &Class{Kind: "skill", Skill: "x", Role: "reference", Scope: "/h"}},
		{TS: at(2), Op: "read", Path: "s/x/SKILL.md", Class: &Class{Kind: "skill", Skill: "x", Role: "skill_md", Scope: "/h"}},
		{TS: at(3), Op: "write", Path: "a.go", Repo: &RepoRef{Area: "infra", Name: "r", Root: "/r"},
			Need: []Need{{Layer: "home", Real: "/h/AGENTS.md"}, {Layer: "repo", Real: "/r/AGENTS.md"}}},
		{TS: at(4), Op: "read", Class: &Class{Kind: "rules", Scope: "/h"}},
		{TS: at(5), Op: "ckpt", Ckpt: &Ckpt{Phase: "verify", Decision: "tests pass"}},
	}
	chains := Chains(evs)
	cells := Coverage(evs, chains)
	want := map[string]string{"home": "delivered", "area": "none", "repo": "missed", "sub": "none", "rules": "late"}
	for k, v := range want {
		if cells[k] != v {
			t.Errorf("cell %s = %s, want %s", k, cells[k], v)
		}
	}
	sk := SkillsOf(evs)
	if len(sk) != 1 || sk[0].Order != "late" || len(sk[0].Files) != 2 {
		t.Fatalf("skills = %+v", sk)
	}
	if c := ckptsOf(evs); len(c) != 1 || c[0].Phase != "verify" {
		t.Fatalf("ckpts = %+v", c)
	}
	if v := Verified(evs); v != "ok" {
		t.Errorf("verified = %s, want ok", v)
	}
	if v := Verified(append(evs, Event{TS: at(6), Op: "write"})); v != "stale" {
		t.Errorf("verified after a later write = %s, want stale", v)
	}
	if r := reposOf(evs); len(r) != 1 || r[0] != "infra/r" {
		t.Fatalf("repos = %v", r)
	}
}

func TestClassifyPstackSkill(t *testing.T) {
	c := (&layout{}).classify("/h/.agents/pstack/skills/arena/SKILL.md", RepoRef{})
	if c.Kind != "skill" || c.Skill != "arena" || c.Role != "skill_md" || c.Scope != "/h" {
		t.Fatalf("class = %+v", c)
	}
}
