package server

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// A lane's todo: steps cut by its checkpoints, each with what it consumed.
// Items come from `hxoa ckpt plan` or the numbered steps of the playbook
// named by `hxoa ckpt mode`; a lane with no checkpoint shows its phases.

const (
	stepTopMax   = 12 // distinct items kept per stats list
	stepsDoneMax = 40
	stepsPhases  = 12 // phases shown as steps when a lane has no checkpoint
)

type stepState string

const (
	stepDone    stepState = "done"
	stepCurrent stepState = "current"
	stepPending stepState = "pending"
	stepBlocked stepState = "blocked"
	stepDropped stepState = "dropped"
)

// StepStats is what a step consumed. N counts by kind (cmd, read, write,
// test, test_fail, build, build_fail, commit, rework); Top keeps the most
// frequent items of a kind. New kinds need no schema change.
type StepStats struct {
	N   map[string]int        `json:"n"`
	Top map[string][]StatItem `json:"top,omitempty"`
}

type StatItem struct {
	V    string `json:"v"`
	N    int    `json:"n"`
	Fail int    `json:"fail,omitempty"`
}

// ActStep is one todo item. Src says where it came from: ckpt (closed by a
// checkpoint), plan (a planned item), phase (no checkpoint, a phase) or
// loose (activity while no item of the structured plan was started).
type ActStep struct {
	ID      string          `json:"id,omitempty"` // structured plan item
	Plan    *proto.PlanItem `json:"plan,omitempty"`
	V       int             `json:"v,omitempty"`  // plan version that added it
	CV      int             `json:"cv,omitempty"` // and that last changed it
	Drift   []string        `json:"drift,omitempty"`
	Off     []string        `json:"off,omitempty"` // written files outside the planned ones
	Title   string          `json:"title,omitempty"`
	Note    string          `json:"note,omitempty"` // the closing checkpoint's decision, or the phase's latest signal
	State   stepState       `json:"state"`
	Src     string          `json:"src"`
	Phase   phaseKind       `json:"phase,omitempty"`
	Start   *time.Time      `json:"start,omitempty"`
	End     *time.Time      `json:"end,omitempty"`
	Stats   *StepStats      `json:"stats,omitempty"`
	Summary string          `json:"summary,omitempty"`
}

func (s *StepStats) empty() bool { return s == nil || len(s.N) == 0 }

func (s *StepStats) add(kind, item string) {
	if s.N == nil {
		s.N = map[string]int{}
	}
	s.N[kind]++
	if item == "" {
		return
	}
	if s.Top == nil {
		s.Top = map[string][]StatItem{}
	}
	l := s.Top[kind]
	for i := range l {
		if l[i].V == item {
			l[i].N++
			return
		}
	}
	if len(l) >= stepTopMax {
		low := 0
		for i := range l {
			if l[i].N <= l[low].N {
				low = i
			}
		}
		l = append(l[:low:low], l[low+1:]...)
	}
	s.Top[kind] = append(l, StatItem{V: item, N: 1})
}

func (s *StepStats) fail(kind, item string) {
	if s.N == nil {
		s.N = map[string]int{}
	}
	s.N[kind+"_fail"]++
	for i, x := range s.Top[kind] {
		if x.V == item {
			s.Top[kind][i].Fail++
			return
		}
	}
}

func (s *StepStats) clone() *StepStats {
	if s == nil {
		return nil
	}
	c := &StepStats{N: make(map[string]int, len(s.N))}
	for k, v := range s.N {
		c.N[k] = v
	}
	if s.Top != nil {
		c.Top = make(map[string][]StatItem, len(s.Top))
		for k, v := range s.Top {
			l := append([]StatItem(nil), v...)
			sort.SliceStable(l, func(i, j int) bool { return l[i].N > l[j].N })
			c.Top[k] = l
		}
	}
	return c
}

// laneSteps is a lane's todo and the step in progress.
type laneSteps struct {
	done     []ActStep
	open     StepStats
	since    time.Time // the open step began at the last checkpoint, or the lane's first op
	rw0      int       // the lane's rework count when the open step began
	todo     []string
	cursor   int  // todo items before it are done
	explicit bool // --step was used since the todo was set, so only --step moves the cursor
	ckpts    int
	plan     *lanePlan // the structured plan, once declared
	mode     string    // the last mode checkpoint's playbook
}

// close ends the open step at a checkpoint and returns its stats for the
// event log. saved, from a replayed event, replaces the rebuilt counts.
func (l *laneSteps) close(at time.Time, c Ckpt, ph phaseKind, reworks int, saved *StepStats) *StepStats {
	setup := c.Phase == "plan" || modePhases[c.Phase]
	var out *StepStats
	if !setup || !l.open.empty() {
		st := l.open.clone()
		if d := reworks - l.rw0; d > 0 {
			st.N["rework"] += d
		}
		if saved != nil {
			st = saved.clone()
		}
		s := ActStep{Title: c.Phase, Note: c.Decision, State: stepDone, Src: "ckpt", Phase: ph, Start: tp(l.since), End: tp(at), Stats: st}
		if setup && c.Phase != "plan" {
			s.Title = c.Phase + ": " + clip(firstLine(c.Decision), 40)
		} else if !setup {
			i := l.cursor
			if c.Step > 0 {
				i, l.explicit = c.Step-1, true
			}
			if i < len(l.todo) && (c.Step > 0 || !l.explicit) {
				s.Title, l.cursor = l.todo[i], max(l.cursor, i+1)
			} else if t := clip(firstLine(c.Decision), 60); t != "" {
				// an unplanned step reads as what it did, not as a phase name like "step"
				s.Title = t
				if t == c.Decision {
					s.Note = ""
				}
			}
		}
		l.done = append(l.done, s)
		if len(l.done) > stepsDoneMax {
			l.done = append([]ActStep(nil), l.done[len(l.done)-stepsDoneMax:]...)
		}
		l.ckpts++
		out = st
	}
	l.open, l.since, l.rw0 = StepStats{}, at, reworks
	if len(c.Steps) > 0 {
		l.todo, l.cursor, l.explicit = append([]string(nil), c.Steps...), 0, false
	}
	return out
}

// view lists the steps: closed ones, the open one, then pending items.
func (e *actEntry) steps(now time.Time) []ActStep {
	l := &e.st
	if l.plan != nil {
		return l.plan.steps(now)
	}
	cur := e.ph.cur()
	if l.ckpts == 0 && len(l.todo) == 0 {
		return e.phaseSteps(now)
	}
	out := make([]ActStep, 0, len(l.done)+len(l.todo)+1)
	for _, s := range l.done {
		s.Stats = s.Stats.clone()
		s.Summary = stepSummary(s.Stats)
		out = append(out, s)
	}
	next := l.cursor
	if next < len(l.todo) || !l.open.empty() {
		s := ActStep{State: stepCurrent, Src: "phase", Start: tp(l.since), Stats: l.open.clone()}
		if d := e.ph.reworks - l.rw0; d > 0 {
			s.Stats.N["rework"] += d
		}
		if next < len(l.todo) {
			s.Title, s.Src = l.todo[next], "plan"
			next++
		}
		if cur != nil && (!l.open.empty() || !cur.Start.Before(l.since)) {
			s.Phase, s.Note = cur.Phase, cur.Detail
		}
		s.Summary = stepSummary(s.Stats)
		out = append(out, s)
	}
	for _, t := range l.todo[min(next, len(l.todo)):] {
		out = append(out, ActStep{Title: t, State: stepPending, Src: "plan"})
	}
	return out
}

// phaseSteps shows the latest phases as steps for a lane with no checkpoint.
func (e *actEntry) phaseSteps(now time.Time) []ActStep {
	list := e.ph.list[max(0, len(e.ph.list)-stepsPhases):]
	out := make([]ActStep, 0, len(list))
	for i, p := range list {
		s := ActStep{State: stepDone, Src: "phase", Phase: p.Phase, Note: p.Detail, Start: tp(p.Start), End: tp(p.End), Stats: p.stats.clone()}
		if i == len(list)-1 && (e.state(now) == stateWorking || p.Phase == phBlocked) {
			s.State, s.End = stepCurrent, nil
		}
		s.Summary = stepSummary(s.Stats)
		out = append(out, s)
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\n;；"); i >= 0 {
		return s[:i]
	}
	return s
}

func tp(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// tally counts an item on the open step and on the phase it landed in.
func (e *actEntry) tally(kind, item string) {
	if e.st.plan != nil {
		e.st.plan.tally(kind, item, e.last)
	} else {
		e.st.open.add(kind, item)
	}
	if c := e.ph.cur(); c != nil {
		if c.stats == nil {
			c.stats = &StepStats{}
		}
		c.stats.add(kind, item)
	}
}

func (e *actEntry) tallyFail(kind, item string) {
	if e.st.plan != nil {
		e.st.plan.tallyFail(kind, item)
	} else {
		e.st.open.fail(kind, item)
	}
	if c := e.ph.cur(); c != nil && c.stats != nil {
		c.stats.fail(kind, item)
	}
}

var testCmd = regexp.MustCompile(`(?i)\btest\b|pytest|vitest|playwright|:\w*Test\b|--screenshot|Shot\b|\bctest\b`)

// verifyKind splits a verify command into test or build; anything else is "".
func verifyKind(sig phaseSig) string {
	if sig.kind != phVerify {
		return ""
	}
	if testCmd.MatchString(sig.detail) {
		return "test"
	}
	return "build"
}

// tallyExec counts a command and, for a check, its kind; it returns the
// check's kind and line so its end can count a failure.
func (e *actEntry) tallyExec(cmd string, sig phaseSig) (string, string) {
	e.tally("cmd", clip(cmd, 120))
	k := verifyKind(sig)
	if k != "" {
		e.tally(k, sig.detail)
	}
	return k, sig.detail
}

// stepSummary is one line a glance can take in: what was written where, which
// checks ran and how they went, then rework and commits.
func stepSummary(s *StepStats) string {
	if s.empty() {
		return ""
	}
	var parts []string
	if w := s.Top["write"]; len(w) > 0 {
		p := fmt.Sprintf("改 %d 个文件", len(w))
		if d := commonDir(w); d != "" {
			p += " (" + d + "/)"
		}
		parts = append(parts, p)
	}
	for _, k := range []string{"test", "build"} {
		l := s.Top[k]
		for i, x := range l {
			if i == 2 {
				break
			}
			p := clip(shortCmd(x.V), 32)
			if x.N > 1 {
				p += fmt.Sprintf(" ×%d", x.N)
			}
			if x.Fail > 0 {
				p += fmt.Sprintf(" (%d 失败)", x.Fail)
			}
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		if n := len(s.Top["read"]); n > 0 {
			parts = append(parts, fmt.Sprintf("读 %d 个文件", n))
		}
		if n := s.N["cmd"]; n > 0 {
			parts = append(parts, fmt.Sprintf("跑 %d 条命令", n))
		}
	}
	if n := s.N["rework"]; n > 0 {
		parts = append(parts, fmt.Sprintf("返工 %d 次", n))
	}
	if n := s.N["commit"]; n > 0 {
		parts = append(parts, fmt.Sprintf("提交 %d 次", n))
	}
	return strings.Join(parts, ", ")
}

// shortCmd drops wrappers like nice and ionice, and their flags, so a check reads as itself.
func shortCmd(c string) string {
	f := strings.Fields(c)
	for len(f) > 1 {
		switch x := f[0]; {
		case x == "nice", x == "ionice", x == "time", x == "env", x == "sudo",
			strings.HasPrefix(x, "-"), strings.Contains(x, "="), isNum(x):
			f = f[1:]
			continue
		}
		break
	}
	return strings.Join(f, " ")
}

func isNum(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// commonDir is the deepest directory every written file sits in, at most two levels shown.
func commonDir(items []StatItem) string {
	var parts []string
	for i, x := range items {
		d := strings.Split(path.Dir(filepath.ToSlash(x.V)), "/")
		if i == 0 {
			parts = d
			continue
		}
		n := 0
		for n < len(parts) && n < len(d) && parts[n] == d[n] {
			n++
		}
		parts = parts[:n]
	}
	if len(parts) == 0 || parts[0] == "." || parts[0] == "" {
		return ""
	}
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, "/")
}

var (
	playbookStep = regexp.MustCompile(`^\d+\.\s+(.+)`)
	playbookName = regexp.MustCompile(`^[a-z0-9-]+$`)
	mdMarks      = strings.NewReplacer("**", "", "`", "", "__", "")
)

// playbookSteps reads the numbered steps of a pstack playbook in the home
// repo: each step's first sentence, so they fit a todo line.
func playbookSteps(home, name string) []string {
	f := strings.Fields(strings.ToLower(name))
	if home == "" || len(f) == 0 || !playbookName.MatchString(f[0]) {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(home, ".agents/pstack/skills/poteto-mode/playbooks", f[0]+".md"))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		m := playbookStep.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		s := mdMarks.Replace(m[1])
		for _, cut := range []string{". ", ": ", " ("} {
			if i := strings.Index(s, cut); i > 0 {
				s = s[:i]
			}
		}
		out = append(out, clip(strings.TrimSuffix(s, "."), 60))
		if len(out) == 20 {
			break
		}
	}
	return out
}
