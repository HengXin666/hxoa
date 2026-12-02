package server

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// pstack state machine read from the event log: every event that means a
// pstack step maps to one stage, runs of one stage collapse into a step.

// Stages in the order a task is meant to walk them.
var FlowStages = []string{"entry", "playbook", "design", "build", "verify", "commit", "ship"}

// FlowStep is a run of events in one stage.
type FlowStep struct {
	Stage  string    `json:"stage"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	N      int       `json:"n"`
	Detail []string  `json:"detail,omitempty"` // playbook names, skills, repos, commands
}

// Flow is one session's walk through the stages.
type Flow struct {
	Steps []FlowStep     `json:"steps"`
	Edges map[string]int `json:"edges"` // "from>to", from "start" for the first step
	Flags []string       `json:"flags,omitempty"`
}

var (
	verifyCmd = regexp.MustCompile(`\b(go (test|vet)|npm (run )?(test|typecheck|build|lint|check)|pnpm (run )?(test|build|typecheck)|yarn (test|build)|npx (tsc|vitest|playwright)|tsc\b|pytest|vitest|cargo (test|check|clippy|build)|gradlew? .*(test|compile|assemble|check)|make (test|check)|bun test|ctest)\b`)
	shipCmd   = regexp.MustCompile(`\bgit push\b|\bgh pr (create|merge)\b`)
)

// runKinds says which stages an exec command line stands for.
func runKinds(cmd string) []string {
	var out []string
	if verifyCmd.MatchString(cmd) {
		out = append(out, "verify")
	}
	if shipCmd.MatchString(cmd) {
		out = append(out, "ship")
	}
	return out
}

// stageOf maps an event to a stage and a detail, or "" for none.
func stageOf(e *Event) (string, string) {
	switch e.Op {
	case "write":
		if e.Repo != nil {
			return "build", e.Repo.Name
		}
		return "build", ""
	case "commit":
		if e.Code != nil && *e.Code != 0 {
			return "", ""
		}
		if e.Repo != nil {
			return "commit", e.Repo.Name
		}
		return "commit", ""
	case "run":
		return e.Act, clip(e.Cmd, 80)
	case "ckpt":
		if e.Ckpt == nil {
			return "", ""
		}
		if isVerify(e.Ckpt) {
			return "verify", "ckpt"
		}
		return "design", "ckpt " + e.Ckpt.Phase
	case "read", "exec":
		c := e.Class
		if c == nil || c.Kind != "skill" || !strings.Contains(filepath2slash(e.Real), "/.agents/pstack/skills/") {
			return "", ""
		}
		if c.Skill == "poteto-mode" {
			p := filepath2slash(e.Real)
			if i := strings.Index(p, "/poteto-mode/playbooks/"); i >= 0 {
				return "playbook", strings.TrimSuffix(path.Base(p), ".md")
			}
			if c.Role == "skill_md" || path.Base(p) == "worker.md" {
				return "entry", path.Base(p)
			}
			return "", ""
		}
		if c.Role != "skill_md" {
			return "", ""
		}
		return "design", c.Skill
	}
	return "", ""
}

func filepath2slash(p string) string { return strings.ReplaceAll(p, "\\", "/") }

// FlowOf builds the walk; nil when no event is a pstack step.
func FlowOf(evs []Event) *Flow {
	list := make([]Event, len(evs))
	copy(list, evs)
	// A push in the same command as a commit is logged when the command
	// starts, the commit when it ends: move the push after the commit.
	for i := range list {
		if list[i].Op != "run" || list[i].Act != "ship" {
			continue
		}
		for j := range list {
			if list[j].Op == "commit" && list[j].Cmd == list[i].Cmd && list[j].TS.After(list[i].TS) {
				list[i].TS = list[j].TS.Add(time.Nanosecond)
				break
			}
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].TS.Before(list[j].TS) })

	f := &Flow{Edges: map[string]int{}}
	for i := range list {
		st, d := stageOf(&list[i])
		if st == "" {
			continue
		}
		n := len(f.Steps)
		if n > 0 && f.Steps[n-1].Stage == st {
			s := &f.Steps[n-1]
			s.End, s.N = list[i].TS, s.N+1
			if d != "" && !hasStr(s.Detail, d) && len(s.Detail) < 8 {
				s.Detail = append(s.Detail, d)
			}
			continue
		}
		step := FlowStep{Stage: st, Start: list[i].TS, End: list[i].TS, N: 1}
		if d != "" {
			step.Detail = []string{d}
		}
		from := "start"
		if n > 0 {
			from = f.Steps[n-1].Stage
		}
		f.Edges[from+">"+st]++
		f.Steps = append(f.Steps, step)
	}
	if len(f.Steps) == 0 {
		return nil
	}
	f.Flags = flowFlags(f.Steps)
	return f
}

// flowFlags are the record-only rule breaks of one walk.
func flowFlags(steps []FlowStep) []string {
	var flags []string
	entered, playbook, built, dirty := false, false, false, false
	add := func(s string) {
		if !hasStr(flags, s) {
			flags = append(flags, s)
		}
	}
	for _, s := range steps {
		switch s.Stage {
		case "entry":
			entered = true
		case "playbook":
			playbook = true
		case "build":
			if !built {
				if !entered {
					add("build_before_entry")
				} else if !playbook {
					add("no_playbook")
				}
			}
			built, dirty = true, true
		case "verify":
			dirty = false
		case "commit":
			if dirty {
				add("commit_unverified")
			}
		}
	}
	if dirty && !hasStr(flags, "commit_unverified") {
		add("unverified_end")
	}
	return flags
}

func hasStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
