package server

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Live view of what each (token, sub-agent) is doing, served as /api/activity.

const (
	actWorkingFor = 2 * time.Minute  // an op this recent means working
	actQuietAfter = 30 * time.Minute // no op for this long means quiet
	actLaneTTL    = 2 * time.Hour    // a lane with nothing running and no op for this long is dropped
	actExecTTL    = 30 * time.Minute // a finished exec leaves recent this long after it ends, as its job does
	actRecentMax  = 40
	actFilesMax   = 30
	actSparkMins  = 30
	actCmdMax     = 200
	actLongExec   = 5 * time.Minute  // a command running this long needs a look
	actStallAfter = 10 * time.Minute // no op for this long with the plan unfinished needs a look
)

type actState string

const (
	stateWorking actState = "working"
	stateIdle    actState = "idle"
	stateQuiet   actState = "quiet"
)

// actKey is one lane: a token, its sub-agent and the login session it runs in.
type actKey struct{ tok, agent, sess string }

// actWho is the connection an op belongs to. Space and Root are the token's own
// workspace; WS is the one this request touched.
type actWho struct {
	Tok, Label, Agent, Sess, WS string
	Home                        bool
	Space, Root                 string
	Client, Pstack, Branch      string
	Attach                      bool
}

func (w actWho) key() actKey { return actKey{w.Tok, w.Agent, w.Sess} }

// merge keeps what an earlier op knew when this one (a replayed event) does not carry it.
func (w actWho) merge(old actWho) actWho {
	for _, f := range [][2]*string{{&w.Client, &old.Client}, {&w.Pstack, &old.Pstack}, {&w.Branch, &old.Branch}} {
		if *f[0] == "" {
			*f[0] = *f[1]
		}
	}
	if w.Space == "" {
		w.Space, w.Root, w.Attach = old.Space, old.Root, old.Attach
	}
	return w
}

// laneID is tok:agent, with @session for clients that send one.
func (k actKey) id() string {
	if k.sess == "" {
		return k.tok + ":" + k.agent
	}
	return k.tok + ":" + k.agent + "@" + k.sess
}

// Activity is the reply of GET /api/activity and /v1/admin/activity.
type Activity struct {
	Now    time.Time       `json:"now"`
	Agents []AgentActivity `json:"agents"`
}

type AgentActivity struct {
	ID    string `json:"id"`
	WS    string `json:"ws"`
	Home  bool   `json:"home"`
	Tok   string `json:"tok"`
	Label string `json:"label"`
	Agent string `json:"agent"`
	// Session is the login session; parallel sessions on one token are separate lanes
	Session string `json:"session,omitempty"`
	// Space and Root are the connection's own workspace, the tree the overview groups by
	Space   string      `json:"space,omitempty"`
	Root    string      `json:"root,omitempty"`
	Client  string      `json:"client,omitempty"`
	Pstack  string      `json:"pstack,omitempty"`
	Attach  bool        `json:"attach"`
	Branch  string      `json:"branch,omitempty"`
	State   actState    `json:"state"`
	Current *ActCurrent `json:"current,omitempty"`
	Plan    *ActPlan    `json:"plan,omitempty"`
	Ckpt    *ActCkpt    `json:"ckpt,omitempty"`
	Ops     int         `json:"ops"`
	Writes  int         `json:"writes"`
	Files   []string    `json:"files"`
	Repos   []string    `json:"repos"`
	Started time.Time   `json:"started"`
	Last    time.Time   `json:"last"`
	Recent  []ActItem   `json:"recent"`
	Spark   []int       `json:"spark"`
	// Ckpts and Fails count since the lane began, so the panel can diff them against what the owner last saw
	Ckpts     int       `json:"ckpts"`
	Fails     int       `json:"fails"`
	Attention []ActAttn `json:"attention"`
	LastErr   *ActAttn  `json:"last_err,omitempty"`
	Links     []ActLink `json:"links"`
	// Phases is what it has been doing, oldest first; the last one is now.
	Phases  []ActPhase `json:"phases"`
	Reviews int        `json:"reviews"`
	Reworks int        `json:"reworks"`
	// Steps is its todo: done, the current step, then pending items.
	Steps []ActStep `json:"steps"`
	// Spec is its structured plan with the revision history; nil until declared.
	Spec *ActSpec `json:"spec,omitempty"`
}

type ActCurrent struct {
	Op     string    `json:"op"`
	Target string    `json:"target"`
	Since  time.Time `json:"since"`
}

type ActPlan struct {
	Steps []string  `json:"steps"`
	Done  int       `json:"done"`
	At    time.Time `json:"at"`
}

type ActCkpt struct {
	Phase    string    `json:"phase"`
	Decision string    `json:"decision"`
	Result   string    `json:"result,omitempty"`
	At       time.Time `json:"at"`
}

type ActItem struct {
	ID     int       `json:"id"` // unique across lanes, stable for the item's life
	At     time.Time `json:"at"`
	Op     string    `json:"op"`
	Act    string    `json:"act,omitempty"`
	Target string    `json:"target"`
	Dur    *int64    `json:"dur,omitempty"` // ms, exec only
	OK     *bool     `json:"ok,omitempty"`
}

type actExec struct {
	seq    int
	kind   phaseKind
	check  string // test or build, for the step stats
	line   string // the check's command
	op     string
	target string
	since  time.Time
}

type actEntry struct {
	who     actWho
	ops     int
	writes  int
	files   []string // newest first
	repos   []string
	started time.Time
	last    time.Time
	plan    *ActPlan
	ckpt    *ActCkpt
	running []actExec
	recent  []ActItem     // newest first
	perMin  map[int64]int // unix minute -> ops
	ckpts   int
	fails   int
	faults  map[attnKind]ActAttn // event-borne reasons still open
	lastErr *ActAttn
	refs    []actRef // newest first
	dir     string   // last directory it worked in, for mentions that name no repository
	ph      lanePhases
	st      laneSteps
}

func (e *actEntry) state(now time.Time) actState {
	switch idle := now.Sub(e.last); {
	case len(e.running) > 0 || idle < actWorkingFor:
		return stateWorking
	case idle < actQuietAfter:
		return stateIdle
	}
	return stateQuiet
}

// activity is the registry. The zero value is ready to use.
type activity struct {
	mu       sync.Mutex
	m        map[actKey]*actEntry
	seq      int
	replayed sync.Once
	gh       *ghLinks
}

// entry finds or creates the entry; the caller holds a.mu.
func (a *activity) entry(w actWho, at time.Time) *actEntry {
	if a.m == nil {
		a.m = map[actKey]*actEntry{}
	}
	e := a.m[w.key()]
	if e == nil {
		e = &actEntry{started: at, perMin: map[int64]int{}}
		e.st.since = at
		a.m[w.key()] = e
	}
	e.who = w.merge(e.who)
	if at.Before(e.started) {
		e.started = at
	}
	return e
}

// count records one op at at and returns the id it gave the item; the caller holds a.mu.
func (a *activity) count(e *actEntry, at time.Time, it ActItem) int {
	a.seq++
	it.ID = a.seq
	e.ops++
	if at.After(e.last) {
		e.last = at
	}
	m := at.Unix() / 60
	e.perMin[m]++
	if len(e.perMin) > 2*actSparkMins {
		for k := range e.perMin {
			if k <= m-actSparkMins {
				delete(e.perMin, k)
			}
		}
	}
	e.recent = append([]ActItem{it}, e.recent...)
	if len(e.recent) > actRecentMax {
		e.recent = e.recent[:actRecentMax]
	}
	return it.ID
}

func (e *actEntry) wrote(path string) {
	if path == "" {
		return
	}
	e.files = pushFront(e.files, path, actFilesMax)
}

func (e *actEntry) touchedRepo(repo string) {
	if repo != "" && !hasStr(e.repos, repo) {
		e.repos = append(e.repos, repo)
	}
}

// pushFront moves s to the front, keeping at most max entries.
func pushFront(list []string, s string, max int) []string {
	out := []string{s}
	for _, x := range list {
		if x != s && len(out) < max {
			out = append(out, x)
		}
	}
	return out
}

// op records anything but exec and ckpt. file is the written path, if any.
func (a *activity) op(w actWho, at time.Time, op, act, target, file string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.entry(w, at)
	a.count(e, at, ActItem{At: at, Op: op, Act: act, Target: target})
	switch op {
	case "write":
		e.writes++
		e.wrote(file)
		e.ph.see(at, phaseSig{kind: phCode, strong: true, detail: file})
		e.tally("write", file)
	case "read", "commit":
		e.ph.see(at, phaseSig{kind: phRead, detail: target})
		e.tally(op, target)
	}
	if op == "write" || op == "commit" {
		e.clear(attnDenied)
	}
}

// execStart records a command starting; the returned id goes to execEnd.
func (a *activity) execStart(w actWho, at time.Time, cmd, dir string, bg bool) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.entry(w, at)
	e.dir = dir
	e.noteRefs(refsIn(cmd, false), dir, at)
	act := ""
	if bg {
		act = "bg"
	}
	id := a.count(e, at, ActItem{At: at, Op: "exec", Act: act, Target: clip(cmd, actCmdMax)})
	sig := execSig(cmd)
	e.ph.see(at, sig)
	check, line := e.tallyExec(cmd, sig)
	e.running = append(e.running, actExec{seq: id, kind: sig.kind, check: check, line: line, op: "exec", target: cmd, since: at})
	return id
}

// execEnd clears a running command and stamps its duration on the recent list;
// only a real failure opens a reason, a quiet exit still shows as not ok.
func (a *activity) execEnd(k actKey, id int, at time.Time, dur time.Duration, res execOutcome) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.m[k]
	if e == nil {
		return
	}
	for i, x := range e.running {
		if x.seq == id {
			e.running = append(e.running[:i:i], e.running[i+1:]...)
			if res == execFailed {
				e.fault(ActAttn{Kind: attnExecFailed, At: at, Text: x.target})
				e.ph.failed(x.kind, at)
				e.tallyFail("cmd", clip(x.target, 120))
				if x.check != "" {
					e.tallyFail(x.check, x.line)
				}
			} else {
				e.ph.ended(x.kind, at)
				e.clear(attnExecFailed)
			}
			break
		}
	}
	if at.After(e.last) {
		e.last = at
	}
	ok := res == execOK
	for i := range e.recent {
		if e.recent[i].ID == id {
			ms := dur.Milliseconds()
			e.recent[i].Dur, e.recent[i].OK = &ms, &ok
			break
		}
	}
}

// ckpt records a checkpoint: it closes the open step, plan steps replace the
// plan, Step advances it; plan revisions, user inputs and item moves go to
// the structured plan. It returns the stats of the step it closed for the
// event log; saved, when replaying, is what that log recorded.
func (a *activity) ckpt(w actWho, at time.Time, c Ckpt, saved *StepStats) (*StepStats, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.entry(w, at)
	if c.Phase == "step" {
		if e.st.plan == nil {
			return nil, fmt.Errorf("%w: 还没有计划, 先 hxoa plan", errNoItem)
		}
		if it := e.st.plan.item(c.Item); it == nil || it.state == stepDropped {
			return nil, fmt.Errorf("%w: 计划里没有 %q (先 hxoa plan 修订)", errNoItem, c.Item)
		}
	}
	a.count(e, at, ActItem{At: at, Op: "ckpt", Act: c.Phase, Target: c.Decision})
	e.ckpts++
	refText := []string{c.Decision, c.Why, c.Evidence, c.Result}
	if c.Plan != nil {
		refText = append(refText, c.Plan.Issue)
	}
	e.noteRefs(refsIn(strings.Join(refText, "\n"), true), "", at)
	e.ckpt = &ActCkpt{Phase: c.Phase, Decision: c.Decision, Result: c.Result, At: at}
	e.ph.see(at, ckptSig(c))
	ph := phaseKind("")
	if p := e.ph.cur(); p != nil {
		ph = p.Phase
	}
	var closed *StepStats
	switch {
	case c.Phase == "step":
		closed, _ = e.st.plan.move(at, c, saved)
	case c.Phase == "input":
		if e.st.plan != nil {
			e.st.plan.pending = c.Decision
		}
	case c.Phase == "plan" && (c.Plan != nil || c.NoChange):
		if e.st.plan == nil {
			e.st.plan = &lanePlan{}
		}
		e.st.plan.revise(at, c)
		e.plan = e.st.plan.legacy(at)
	default:
		closed = e.st.close(at, c, ph, e.ph.reworks, saved)
	}
	if modePhases[c.Phase] {
		e.st.mode = strings.ToLower(firstLine(c.Decision))
	}
	if e.st.plan != nil && c.Phase == "step" {
		e.plan = e.st.plan.legacy(at)
	}
	if len(c.Steps) > 0 && c.Phase == "plan" && c.Plan == nil {
		e.plan = &ActPlan{Steps: append([]string(nil), c.Steps...), At: at}
	}
	if c.Step > 0 && e.plan != nil {
		if d := min(c.Step, len(e.plan.Steps)); d > e.plan.Done {
			e.plan.Done = d
		}
		e.plan.At = at
	}
	return closed, nil
}

// sweep drops expired execs and idle lanes; the caller holds a.mu.
// A running exec goes only once its job must be gone: jobs are killed at
// maxTimeout and forgotten actExecTTL after they end.
func (a *activity) sweep(now time.Time) {
	for k, e := range a.m {
		e.running = slices.DeleteFunc(e.running, func(x actExec) bool {
			return now.Sub(x.since) > maxTimeout*time.Second+actExecTTL
		})
		e.recent = slices.DeleteFunc(e.recent, func(it ActItem) bool {
			if it.Op != "exec" || slices.ContainsFunc(e.running, func(x actExec) bool { return x.seq == it.ID }) {
				return false
			}
			end := it.At
			if it.Dur != nil {
				end = end.Add(time.Duration(*it.Dur) * time.Millisecond)
			}
			return now.Sub(end) > actExecTTL
		})
		if len(e.running) == 0 && now.Sub(e.last) > actLaneTTL {
			delete(a.m, k)
		}
	}
}

// snapshot sweeps, then returns the lanes in the order they first appeared,
// so a lane keeps its place however often its state or last op changes.
func (a *activity) snapshot(now time.Time) Activity {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweep(now)
	out := Activity{Now: now, Agents: []AgentActivity{}}
	if a.gh == nil {
		a.gh = newGhLinks()
	}
	for _, e := range a.m {
		out.Agents = append(out.Agents, e.view(now, a.gh))
	}
	sort.Slice(out.Agents, func(i, j int) bool {
		x, y := out.Agents[i], out.Agents[j]
		if !x.Started.Equal(y.Started) {
			return x.Started.Before(y.Started)
		}
		return x.ID < y.ID
	})
	return out
}

func (e *actEntry) view(now time.Time, gh *ghLinks) AgentActivity {
	v := AgentActivity{
		ID: e.who.key().id(), WS: e.who.WS, Home: e.who.Home, Tok: e.who.Tok, Label: e.who.Label, Agent: e.who.Agent,
		Session: e.who.Sess, Space: e.who.Space, Root: e.who.Root, Client: e.who.Client, Pstack: e.who.Pstack, Attach: e.who.Attach, Branch: e.who.Branch,
		State: e.state(now), Ops: e.ops, Writes: e.writes, Started: e.started, Last: e.last,
		Files: append([]string{}, e.files...), Repos: append([]string{}, e.repos...),
		Recent: make([]ActItem, len(e.recent)), Spark: make([]int, actSparkMins),
		Ckpts: e.ckpts, Fails: e.fails, Attention: e.attention(now), Links: e.links(gh),
		Phases: append([]ActPhase{}, e.ph.list...), Reviews: e.ph.reviews, Reworks: e.ph.reworks,
		Steps: e.steps(now),
	}
	if e.st.plan != nil {
		v.Spec = e.st.plan.spec()
	}
	if e.lastErr != nil {
		x := *e.lastErr
		v.LastErr = &x
	}
	copy(v.Recent, e.recent)
	// the newest running command is what it is doing now
	if n := len(e.running); n > 0 {
		x := e.running[n-1]
		v.Current = &ActCurrent{Op: x.op, Target: x.target, Since: x.since}
	}
	if e.plan != nil {
		p := *e.plan
		p.Steps = append([]string(nil), p.Steps...)
		v.Plan = &p
	}
	if e.ckpt != nil {
		c := *e.ckpt
		v.Ckpt = &c
	}
	m := now.Unix() / 60
	for i := range v.Spark {
		v.Spark[i] = e.perMin[m-int64(actSparkMins-1-i)]
	}
	return v
}
