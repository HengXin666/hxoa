package server

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// agentOf is the sub-agent named by the request; an invalid name counts as none.
func agentOf(r *http.Request) string {
	if a := r.Header.Get(proto.AgentHeader); proto.ValidAgent(a) {
		return a
	}
	return ""
}

// sessOf is the login session named by the request; an invalid id counts as none.
func sessOf(r *http.Request) string {
	if v := r.Header.Get(proto.SessionHeader); proto.ValidAgent(v) {
		return v
	}
	return ""
}

// actWhoOf files a request under the same token its events are logged under,
// in the workspace that token belongs to, so -H requests stay with their project.
func (s *Server) actWhoOf(c *reqCtx) actWho {
	b := s.eventBase(c, time.Time{})
	w := actWho{Tok: b.Tok, Label: b.Label, Agent: c.agent, Sess: c.sess, WS: c.ws.Name, Home: c.ws.HomeLib,
		Client: c.client, Pstack: string(c.pstack), Branch: c.branch}
	places(s.Store)[w.Tok].on(&w)
	return w
}

// actPlace is the workspace a token belongs to; -H requests point at the home repo instead.
type actPlace struct {
	space, root string
	attach      bool
}

func (p actPlace) on(w *actWho) { w.Space, w.Root, w.Attach = p.space, p.root, p.attach }

// places maps token ids to their own workspace.
func places(store *Store) map[string]actPlace {
	out := map[string]actPlace{}
	if store == nil {
		return out
	}
	ws, ts := store.Snapshot()
	byID := map[string]Workspace{}
	for _, x := range ws {
		byID[x.ID] = x
	}
	for _, t := range ts {
		if x, ok := byID[t.Workspace]; ok {
			out[t.ID] = actPlace{x.Name, x.Path, !x.NoAttach}
		}
	}
	return out
}

// actOp records a successful request other than exec, ckpt and job polls
// (those are fed by their handlers or are not work).
func (s *Server) actOp(c *reqCtx, op, target string, paths []string) {
	switch op {
	case "exec", "ckpt", "job", "ws-pull", "ws-beat", "ws-run":
		return
	case "ws-push":
		if c.obs != nil {
			w := s.actWhoOf(c)
			for _, f := range c.obs.files {
				s.activity.op(w, time.Now(), "write", copyAct, f, relOrAbs(c.root, absIn(c.root, f)))
			}
		}
		return
	}
	name, act, file := op, "", ""
	switch {
	case writeOps[op]:
		name, act = "write", op
		if len(paths) > 0 {
			file = relOrAbs(c.root, absIn(c.root, paths[len(paths)-1]))
		}
	case op == "hello":
		name = "connect"
	}
	s.activity.op(s.actWhoOf(c), time.Now(), name, act, clip(target, actCmdMax), file)
}

// actExec records a command start and returns the hook that records its end;
// the hook runs for foreground, background and detached commands alike.
func (s *Server) actExec(c *reqCtx, cmd, dir string, bg bool, prev func(*job)) (hook func(*job), failed func()) {
	w := s.actWhoOf(c)
	d := execDir(c.root, dir, cmd)
	act := ""
	if bg {
		act = "bg"
	}
	id := s.activity.execStart(w, time.Now(), cmd, d, act)
	hook = func(j *job) {
		if prev != nil {
			prev(j)
		}
		if strings.Contains(cmd, "gh ") {
			s.activity.addRefs(w.key(), refsIn(j.stdout.String()+"\n"+j.stderr.String(), false), d, j.ended)
		}
		s.activity.execEnd(w.key(), id, j.ended, j.ended.Sub(j.started), execResult(cmd, j.code))
	}
	failed = func() { s.activity.execEnd(w.key(), id, time.Now(), 0, execFailed) }
	return hook, failed
}

func absIn(root, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(root, filepath.FromSlash(cleanRel(p)))
}

// ckptFrom cleans a checkpoint request. Steps belong to phase plan only; an
// older client's plan is split from its decision when it has separators.
func ckptFrom(req *proto.CkptReq) (Ckpt, error) {
	c := Ckpt{Phase: clip(req.Phase, 80), Decision: clip(req.Decision, 500), Why: clip(req.Why, 500),
		Evidence: clip(req.Evidence, 300), Result: clip(req.Result, 300)}
	if strings.TrimSpace(req.Phase) == "plan" {
		c.Steps = proto.CleanSteps(req.Steps)
		if len(c.Steps) == 0 && strings.ContainsAny(req.Decision, ";；") {
			c.Steps = proto.SplitSteps(req.Decision)
		}
		for i, st := range c.Steps {
			c.Steps[i] = redact(st)
		}
	}
	if req.Step > 0 && req.Step <= 1000 {
		c.Step = req.Step
	}
	c.Input, c.Reason = clip(req.Input, 200), clip(req.Reason, 300)
	switch strings.TrimSpace(req.Phase) {
	case "plan":
		switch {
		case req.NoChange:
			if strings.TrimSpace(req.Reason) == "" {
				return c, errors.New("--nochange 要写为什么不用改")
			}
			c.NoChange = true
		case req.Plan != nil:
			if err := req.Plan.Check(); err != nil {
				return c, err
			}
			p := *req.Plan
			p.Items = append([]proto.PlanItem(nil), p.Items...)
			p.Clip()
			p.Arch = redact(p.Arch)
			for i := range p.Items {
				p.Items[i].How = redact(p.Items[i].How)
			}
			c.Plan = &p
		}
	case "step":
		if !proto.StepStatus[req.Status] || strings.TrimSpace(req.Item) == "" {
			return c, errors.New("hxoa step <id> start|done|blocked \"<这一步实际做了什么>\"")
		}
		c.Item, c.Status = clip(req.Item, 24), req.Status
	}
	return c, nil
}

// planVersion is the lane's plan version and a one-line count of its last change.
func (a *activity) planVersion(k actKey) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.m[k]
	if e == nil || e.st.plan == nil || len(e.st.plan.revs) == 0 {
		return ""
	}
	r := e.st.plan.revs[len(e.st.plan.revs)-1]
	if r.NoChange {
		return fmt.Sprintf("计划 v%d (未改)", r.V)
	}
	return fmt.Sprintf("计划 v%d: +%d -%d ~%d", r.V, len(r.Added), len(r.Dropped), len(r.Changed))
}

// enrich adds what only the event log works out (repositories, files a
// shell command wrote) to an entry a live request already made.
func (a *activity) enrich(e Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	x := a.m[actKey{e.Tok, e.Agent, e.Sess}]
	if x == nil {
		return
	}
	if e.Repo != nil && e.Repo.Name != "" {
		x.touchedRepo(e.Repo.Area + "/" + e.Repo.Name)
	}
	if e.Repo != nil && e.Repo.Root != "" && e.Op != "read" {
		x.dir = e.Repo.Root
	}
	if e.Op == "write" && e.Act == "shell" {
		x.writes++
		x.wrote(e.Path)
		x.ph.see(e.TS, phaseSig{kind: phCode, strong: true, detail: e.Path})
		x.tally("write", e.Path)
	}
	x.gateOutcome(e)
}

// replay rebuilds the registry from today's and yesterday's event files.
// Commands that read no tracked file left no event, so replayed op counts
// are a lower bound.
func (a *activity) replay(dir string, store *Store, now time.Time) {
	y := now.AddDate(0, 0, -1)
	since := time.Date(y.Year(), y.Month(), y.Day(), 0, 0, 0, 0, now.Location())
	home, at := map[string]bool{}, places(store)
	if store != nil {
		ws, _ := store.Snapshot()
		for _, w := range ws {
			home[w.Name] = w.HomeLib
		}
	}
	type execID struct {
		k   actKey
		sec int64
		cmd string
	}
	seen := map[execID]bool{}
	for _, e := range ReadEvents(dir, since) {
		w := actWho{Tok: e.Tok, Label: e.Label, Agent: e.Agent, Sess: e.Sess, WS: e.WS, Home: home[e.WS]}
		at[e.Tok].on(&w)
		isExec := e.Op == "exec" || e.Op == "run" || (e.Op == "write" && e.Act == "shell")
		if isExec {
			id := execID{w.key(), e.TS.Unix(), e.Cmd}
			if !seen[id] {
				seen[id] = true
				a.mu.Lock()
				x := a.entry(w, e.TS)
				a.count(x, e.TS, ActItem{At: e.TS, Op: "exec", Target: clip(e.Cmd, actCmdMax)})
				x.noteRefs(refsIn(e.Cmd, false), execDir(e.Root, "", e.Cmd), e.TS)
				sig := execSig(e.Cmd)
				x.ph.see(e.TS, sig)
				check, line := x.tallyExec(e.Cmd, sig)
				if e.Code != nil && execResult(e.Cmd, *e.Code) == execFailed {
					x.ph.failed(sig.kind, e.TS)
					x.tallyFail("cmd", clip(e.Cmd, 120))
					if check != "" {
						x.tallyFail(check, line)
					}
				}
				a.mu.Unlock()
			}
		}
		switch {
		case e.Op == "ckpt" && e.Ckpt != nil:
			a.ckpt(w, e.TS, *e.Ckpt, e.Stats)
		case e.Op == "connect":
			a.op(w, e.TS, "connect", "", "", "")
		case e.Op == "read":
			a.op(w, e.TS, "read", "", e.Path, "")
		case e.Op == "write" && e.Act != "shell":
			a.op(w, e.TS, "write", e.Act, e.Path, e.Path)
		case e.Op == "commit":
			a.op(w, e.TS, "commit", "", e.Cmd, "")
		}
		a.enrich(e)
	}
}

// activityRoute is shared by the panel and remote admin (auth is the caller's).
func (s *Server) activityRoute(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/activity", func(w http.ResponseWriter, r *http.Request) {
		v := s.activity.snapshot(time.Now())
		v.Remotes = spaceRemotes(s.Store)
		writeJSON(w, 200, v)
	})
}

// startActivity replays the event log once and taps it for later events.
func (s *Server) startActivity() {
	s.activity.replayed.Do(func() {
		if s.Events == nil {
			return
		}
		s.Events.Flush()
		s.activity.replay(s.Events.Dir(), s.Store, time.Now())
		s.Events.addTap(s.activity.enrich)
	})
	if s.Store != nil && s.activity.fateIn == nil {
		s.activity.mu.Lock()
		s.activity.fateIn = func() fateIn { return fateIn{mon: s.Store.Monitor(), bye: s.Store.Byes()} }
		s.activity.mu.Unlock()
	}
}
