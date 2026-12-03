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
	Fail   int       `json:"fail,omitempty"`   // verify: checks that exited non-zero
}

// Flow is one session's walk through the stages.
type Flow struct {
	Steps []FlowStep     `json:"steps"`
	Edges map[string]int `json:"edges"` // "from>to", from "start" for the first step
	Flags []string       `json:"flags,omitempty"`
}

var (
	verifyCmd = regexp.MustCompile(`:\w*(Test|Shot|Check)\b|--screenshot\b|\bnode --test\b|\b(go (test|vet|build)|npm (run )?(test|typecheck|build|lint|check)|pnpm (run )?(test|build|typecheck)|yarn (test|build)|npx (tsc|vitest|playwright)|tsc\b|pytest|vitest|cargo (test|check|clippy|build)|gradlew? .*(test|compile|assemble|check)|make (test|check)|bun test|ctest)\b`)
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
		if e.Code != nil && *e.Code != 0 {
			if e.Act == "ship" || e.Act == "commit" {
				return "", ""
			}
			return e.Act, "失败 " + clip(e.Cmd, 72)
		}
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
	f, _ := flowOf(evs)
	return f
}

// flowOf also returns when each flag was first raised.
func flowOf(evs []Event) (*Flow, []flagHit) {
	list := make([]Event, len(evs))
	copy(list, evs)
	sort.SliceStable(list, func(i, j int) bool { return list[i].TS.Before(list[j].TS) })

	f := &Flow{Edges: map[string]int{}}
	g := flagger{}
	for i := range list {
		st, d := stageOf(&list[i])
		if st == "" {
			continue
		}
		failed := list[i].Code != nil && *list[i].Code != 0
		g.see(st, failed, list[i].TS)
		n := len(f.Steps)
		if n > 0 && f.Steps[n-1].Stage == st {
			s := &f.Steps[n-1]
			s.End, s.N = list[i].TS, s.N+1
			if failed {
				s.Fail++
			}
			if d != "" && !hasStr(s.Detail, d) && len(s.Detail) < 8 {
				s.Detail = append(s.Detail, d)
			}
			continue
		}
		step := FlowStep{Stage: st, Start: list[i].TS, End: list[i].TS, N: 1}
		if failed {
			step.Fail = 1
		}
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
		return nil, nil
	}
	f.Flags = g.done()
	return f, g.hits
}

// flagger collects the record-only rule breaks of one walk, event by event:
// a failed check does not count as verifying.
type flagger struct {
	entered, playbook, built, dirty bool
	flags                           []string
	hits                            []flagHit
	at                              time.Time
}

// flagHit is a flag and the event that raised it.
type flagHit struct {
	Flag string
	At   time.Time
}

func (g *flagger) add(s string) {
	if !hasStr(g.flags, s) {
		g.flags = append(g.flags, s)
		g.hits = append(g.hits, flagHit{s, g.at})
	}
}

func (g *flagger) see(stage string, failed bool, at time.Time) {
	g.at = at
	switch stage {
	case "entry":
		g.entered = true
	case "playbook":
		g.playbook = true
	case "build":
		if !g.built {
			if !g.entered {
				g.add("build_before_entry")
			} else if !g.playbook {
				g.add("no_playbook")
			}
		}
		g.built, g.dirty = true, true
	case "verify":
		if !failed {
			g.dirty = false
		}
	case "commit":
		if g.dirty {
			g.add("commit_unverified")
		}
	}
}

func (g *flagger) done() []string {
	if g.dirty && !hasStr(g.flags, "commit_unverified") {
		g.add("unverified_end")
	}
	return g.flags
}

func hasStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
