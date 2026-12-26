package server

import (
	"errors"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// The structured plan of a lane: versioned items the agent moves with
// hxoa step, revised after every user input. What each item consumed is
// counted from the lane's ops while it is the current item.

const (
	planRevsMax = 30
	slowFactor  = 2.5
	slowMin     = 10 * time.Minute
)

// PlanRev is one version of the plan: the user input it answers, why, and
// what changed against the version before.
type PlanRev struct {
	V        int       `json:"v"`
	At       time.Time `json:"at"`
	Input    string    `json:"input,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	NoChange bool      `json:"nochange,omitempty"`
	Added    []string  `json:"added,omitempty"`
	Dropped  []string  `json:"dropped,omitempty"`
	Changed  []string  `json:"changed,omitempty"` // "id: how, files"
	Moved    bool      `json:"moved,omitempty"`
}

// ActSpec is the plan as the detail page shows it.
type ActSpec struct {
	Issue   string    `json:"issue"`
	Arch    string    `json:"arch"`
	V       int       `json:"v"`
	Revs    []PlanRev `json:"revs"`
	Pending string    `json:"pending,omitempty"` // a user input no revision answered yet
}

type planItem struct {
	proto.PlanItem
	v, cv      int // version that added it, and that last changed it
	state      stepState
	start, end time.Time
	at         time.Time // last start, so the newest started item takes the stats
	note       string
	dropped    string
	stats      StepStats
}

type lanePlan struct {
	issue, arch string
	items       []*planItem // plan order; dropped ones stay for the history
	revs        []PlanRev
	pending     string
	loose       StepStats // activity while no item was started
	looseAt     time.Time
}

func (p *lanePlan) item(id string) *planItem {
	for _, it := range p.items {
		if it.ID == id {
			return it
		}
	}
	return nil
}

// revise applies a new version of the plan, or records that an input left it unchanged.
func (p *lanePlan) revise(at time.Time, c Ckpt) {
	v := len(p.revs) + 1
	if len(p.revs) > 0 {
		v = p.revs[len(p.revs)-1].V + 1
	}
	r := PlanRev{V: v, At: at, Input: c.Input, Reason: c.Reason, NoChange: c.NoChange}
	p.pending = ""
	if c.NoChange || c.Plan == nil {
		r.NoChange = true
		p.addRev(r)
		return
	}
	p.issue, p.arch = c.Plan.Issue, c.Plan.Arch
	var next []*planItem
	var oldOrder, newOrder []string
	for _, it := range p.items {
		if it.state != stepDropped {
			oldOrder = append(oldOrder, it.ID)
		}
	}
	for _, x := range c.Plan.Items {
		it := p.item(x.ID)
		switch {
		case it == nil || it.state == stepDropped:
			it = &planItem{PlanItem: x, v: v, cv: v, state: stepPending}
			if len(p.revs) > 0 {
				r.Added = append(r.Added, x.ID)
			}
		default:
			if ch := itemChanges(it.PlanItem, x); ch != "" {
				r.Changed = append(r.Changed, x.ID+": "+ch)
				it.PlanItem, it.cv = x, v
			}
			newOrder = append(newOrder, x.ID)
		}
		next = append(next, it)
	}
	for _, it := range p.items {
		if !slices.ContainsFunc(next, func(n *planItem) bool { return n.ID == it.ID }) {
			if it.state != stepDropped {
				it.state, it.dropped, it.cv = stepDropped, firstOf(c.Reason, "计划修订时删掉"), v
				r.Dropped = append(r.Dropped, it.ID)
			}
			next = append(next, it)
		}
	}
	kept := slices.DeleteFunc(oldOrder, func(id string) bool { return !slices.Contains(newOrder, id) })
	r.Moved = !slices.Equal(kept, newOrder)
	p.items = next
	p.addRev(r)
}

func (p *lanePlan) addRev(r PlanRev) {
	p.revs = append(p.revs, r)
	if len(p.revs) > planRevsMax {
		p.revs = append([]PlanRev(nil), p.revs[len(p.revs)-planRevsMax:]...)
	}
}

func itemChanges(a, b proto.PlanItem) string {
	var f []string
	if a.Title != b.Title {
		f = append(f, "title")
	}
	if a.How != b.How {
		f = append(f, "how")
	}
	if !slices.Equal(a.Files, b.Files) {
		f = append(f, "files")
	}
	if a.Check != b.Check {
		f = append(f, "check")
	}
	return strings.Join(f, ", ")
}

var errNoItem = errors.New("no such item")

// move sets an item's state; done and blocked return its stats for the log.
func (p *lanePlan) move(at time.Time, c Ckpt, saved *StepStats) (*StepStats, error) {
	it := p.item(c.Item)
	if it == nil || it.state == stepDropped {
		return nil, errNoItem
	}
	it.note = clip(c.Decision, 200)
	switch c.Status {
	case "start":
		if it.state == stepDone {
			it.stats.add("rework", "")
		}
		if it.start.IsZero() {
			it.start = at
		}
		it.state, it.at, it.end = stepCurrent, at, time.Time{}
		return nil, nil
	case "blocked":
		it.state = stepBlocked
	default:
		it.state, it.end = stepDone, at
		if it.start.IsZero() {
			it.start = at
		}
	}
	if saved != nil {
		it.stats = *saved.clone()
	}
	return it.stats.clone(), nil
}

// open is the item the lane's ops count toward: the last one started.
func (p *lanePlan) open() *planItem {
	var cur *planItem
	for _, it := range p.items {
		if it.state == stepCurrent && (cur == nil || it.at.After(cur.at)) {
			cur = it
		}
	}
	return cur
}

func (p *lanePlan) tally(kind, item string, at time.Time) {
	if it := p.open(); it != nil {
		it.stats.add(kind, item)
		return
	}
	if p.loose.empty() {
		p.looseAt = at
	}
	p.loose.add(kind, item)
}

func (p *lanePlan) tallyFail(kind, item string) {
	if it := p.open(); it != nil {
		it.stats.fail(kind, item)
		return
	}
	p.loose.fail(kind, item)
}

// finished: every item is done or dropped, so the next task needs a new plan.
func (p *lanePlan) finished() bool {
	return !slices.ContainsFunc(p.items, func(it *planItem) bool { return it.state != stepDone && it.state != stepDropped })
}

// laneGate is what the pstack gate needs from a lane's plan.
type laneGate struct {
	plan, finished, active bool
	pending, mode          string
}

// planIssue is the issue of the lane's current plan, "" when it has none.
func (a *activity) planIssue(k actKey) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.m[k]; e != nil && e.st.plan != nil {
		return e.st.plan.issue
	}
	return ""
}

func (a *activity) gate(k actKey) laneGate {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.m[k]
	if e == nil {
		return laneGate{}
	}
	g := laneGate{mode: e.st.mode}
	if p := e.st.plan; p != nil {
		g.plan, g.finished, g.active, g.pending = true, p.finished(), p.open() != nil, p.pending
	}
	return g
}

// legacy is the plan as the cards and the stall check read it: titles and how many are done.
func (p *lanePlan) legacy(at time.Time) *ActPlan {
	out := &ActPlan{Steps: []string{}, At: at}
	for _, it := range p.items {
		if it.state == stepDropped {
			continue
		}
		out.Steps = append(out.Steps, it.Title)
		if it.state == stepDone {
			out.Done++
		}
	}
	return out
}

func (p *lanePlan) spec() *ActSpec {
	s := &ActSpec{Issue: p.issue, Arch: p.arch, Revs: append([]PlanRev{}, p.revs...), Pending: p.pending}
	if n := len(p.revs); n > 0 {
		s.V = p.revs[n-1].V
	}
	return s
}

// steps lists the items with plan against actual, and flags drift: files
// written outside the planned ones, and items far slower than the rest.
func (p *lanePlan) steps(now time.Time) []ActStep {
	out := make([]ActStep, 0, len(p.items)+1)
	var durs []time.Duration
	for _, it := range p.items {
		if it.state == stepDone && !it.start.IsZero() {
			durs = append(durs, it.end.Sub(it.start))
		}
	}
	med := median(durs)
	for _, it := range p.items {
		x := it.PlanItem
		s := ActStep{ID: it.ID, Title: it.Title, Plan: &x, State: it.state, Src: "plan", V: it.v, CV: it.cv, Note: firstOf(it.note, it.dropped)}
		if !it.start.IsZero() {
			s.Start = tp(it.start)
			end := now
			if it.state != stepCurrent {
				end = it.end
				s.End = tp(it.end)
			}
			if d := end.Sub(it.start); med > 0 && d > slowMin && float64(d) > slowFactor*float64(med) {
				s.Drift = append(s.Drift, "slow")
			}
		}
		if !it.stats.empty() {
			s.Stats = it.stats.clone()
			s.Summary = stepSummary(s.Stats)
			s.Off = offPlan(s.Stats.Top["write"], it.Files)
			if len(s.Off) > 0 {
				s.Drift = append(s.Drift, "off_files")
			}
		}
		out = append(out, s)
	}
	if !p.loose.empty() {
		st := p.loose.clone()
		out = append(out, ActStep{ID: "", Title: "没挂到计划项的活动", State: stepDone, Src: "loose", Start: tp(p.looseAt), Stats: st, Summary: stepSummary(st), Drift: []string{"unplanned"}})
	}
	return out
}

// offPlan is the written files under none of the planned files or directories.
func offPlan(written []StatItem, planned []string) []string {
	if len(planned) == 0 {
		return nil
	}
	var out []string
	for _, w := range written {
		f := path.Clean(w.V)
		if !slices.ContainsFunc(planned, func(p string) bool {
			p = path.Clean(strings.TrimSuffix(p, "/"))
			ok, _ := path.Match(p, f)
			return ok || f == p || strings.HasPrefix(f, p+"/") || path.Base(f) == p
		}) {
			out = append(out, w.V)
		}
	}
	return out
}

func median(d []time.Duration) time.Duration {
	if len(d) < 2 {
		return 0
	}
	s := slices.Clone(d)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}
