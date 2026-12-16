package server

import (
	"sort"
	"time"
)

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
	in := fateIn{}
	if a.fateIn != nil {
		in = a.fateIn()
		out.Monitor = in.mon.view()
	}
	for _, e := range a.m {
		v := e.view(now, a.gh)
		v.CI = a.gh.ci(v, now)
		f := fate(v, len(e.running) > 0, in, now)
		v.Fate = &f
		out.Agents = append(out.Agents, v)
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
