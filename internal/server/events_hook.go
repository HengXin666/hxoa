package server

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// obsCtx is what a handler leaves for the event log beyond the paths.
type obsCtx struct {
	cmd   string // exec command as the agent sent it, before the commit gate wraps it
	stdin string
	dir   string
	files []string          // ws-push: paths it changed
	run   *proto.CopyRunReq // ws-run: the command a container copy ran
}

// eventBase fills who and where. A request through a paired home-repo token
// is logged under the token that owns the pairing, so both workspaces of one
// agent end up in one session.
func (s *Server) eventBase(c *reqCtx, now time.Time) Event {
	e := Event{TS: now, Tok: c.tok.ID, Label: c.tok.Label, Agent: c.agent, Sess: c.sess, WS: c.ws.Name, Root: c.root}
	if c.tok.Auto {
		_, ts := s.Store.Snapshot()
		for _, t := range ts {
			if t.Home == c.tok.ID {
				e.Tok, e.Label, e.Link = t.ID, t.Label, c.tok.ID
				break
			}
		}
	}
	return e
}

// homeOf is the real path of the workspace's paired home repo, if any.
func (s *Server) homeOf(ws *Workspace) string {
	if ws.HomeLib {
		return realPath(ws.Path)
	}
	if ws.Home == "" {
		return ""
	}
	if h := s.Store.Workspace(ws.Home); h != nil {
		return realPath(h.Path)
	}
	return ""
}

// observe queues the events of one successful request.
func (s *Server) observe(c *reqCtx, op string, r *http.Request, paths []string) {
	l := s.Events
	if l == nil {
		return
	}
	now := time.Now()
	base := s.eventBase(c, now)
	home := s.homeOf(c.ws)
	q := r.URL.Query()
	switch {
	case op == "hello":
		via := q.Get("via")
		if via == "" {
			via = "hello"
		}
		l.markHello(c.tok.ID, now)
		e := base
		e.Op, e.Via = "connect", via
		l.Add(func() []Event { return []Event{e} })
	case op == "read":
		rel := cleanRel(q.Get("path"))
		via := q.Get("via")
		if via == "" {
			via = "cat"
			if rel == "AGENTS.md" && q.Get("start") == "" && l.justConnected(c.tok.ID, now) {
				via = "login"
			}
		}
		l.addNudged(c.tok.ID, s.collab.push, func() []Event { return l.fileEvents(base, home, "read", "", via, []string{rel}) }, nil)
	case writeOps[op]:
		l.addNudged(c.tok.ID, s.collab.push, func() []Event { return l.fileEvents(base, home, "write", op, "", paths) }, nil)
	case op == "ws-push" && c.obs != nil:
		l.addNudged(c.tok.ID, s.collab.push, func() []Event { return l.fileEvents(base, home, "write", copyAct, copyAct, c.obs.files) }, nil)
	case op == "ws-run" && c.obs != nil && c.obs.run != nil:
		e := copyRunEvent(base, c.obs.run)
		l.Add(func() []Event { return []Event{e} })
	case op == "exec" && c.obs != nil:
		o := *c.obs
		l.addNudged(c.tok.ID, s.collab.push, func() []Event { return l.execEvents(base, home, o) }, func() []Event { return l.execPlaces(base, home, o) })
	}
}

// fileEvents classifies workspace paths; reads of unclassified files are dropped.
func (l *EventLog) fileEvents(base Event, home, op, act, via string, rels []string) []Event {
	lay := l.layout.get()
	rootReal := realPath(base.Root)
	var out []Event
	for _, rel := range rels {
		abs := rel
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(base.Root, filepath.FromSlash(cleanRel(rel)))
		}
		real := realPath(abs)
		repo := lay.repoOf(real, rootReal, home)
		cls := lay.classify(real, repo)
		if op != "write" && cls.Kind == "other" {
			continue
		}
		e := base
		e.Op, e.Act, e.Via, e.Path, e.Real = op, act, via, relOrAbs(base.Root, abs), real
		e.Class, e.Repo = &cls, &repo
		if op == "write" {
			e.Need = needs(real, repo)
		}
		out = append(out, e)
	}
	return out
}

// execEvents turns an exec into reads of the observed files it names.
func (l *EventLog) execEvents(base Event, home string, o obsCtx) []Event {
	execDir := filepath.Join(base.Root, filepath.FromSlash(cleanRel(o.dir)))
	var reads, writes []string
	unnamed := false
	for _, s := range scriptsOf(o.cmd, o.stdin) {
		if s.Remote {
			// paths on the other machine mean nothing here; a change there is still a build
			ws, un := shellWrites(s)
			for _, w := range ws {
				unnamed = unnamed || !scratchPath(w.Path)
			}
			unnamed = unnamed || un
			continue
		}
		if !s.Python {
			for _, sr := range shellReads(s.Text) {
				reads = append(reads, resolveShell(execDir, joinDir(s.Dir, sr.Dir), sr.Path))
			}
		}
		ws, un := shellWrites(s)
		unnamed = unnamed || un
		for _, sw := range ws {
			if p := resolveShell(execDir, sw.Dir, sw.Path); !scratchPath(p) {
				writes = append(writes, p)
			}
		}
	}
	out := l.fileEvents(base, home, "exec", "", "", reads)
	// a shell write counts only inside a repository
	for _, e := range l.fileEvents(base, home, "write", "shell", "", writes) {
		if e.Repo != nil && e.Repo.Root != "" {
			out = append(out, e)
		}
	}
	cmd := clip(o.cmd, cmdMax)
	for i := range out {
		out[i].Cmd = cmd
	}
	if unnamed {
		e := base
		e.Op, e.Act, e.Cmd, e.Path = "run", "build", cmd, cleanRel(o.dir)
		out = append(out, e)
	}
	return out
}

// commitHook wraps an exec's completion hook so a git commit, a check
// (test, build) or a push in it is logged with the exit code when the
// command ends (the client runs commits as background jobs). A check keeps
// the start time, a push lands after the commit.
func (s *Server) commitHook(c *reqCtx, prev func(*job)) func(*job) {
	if s.Events == nil || c.obs == nil {
		return prev
	}
	at, isCommit, remoteCommit := "", false, false
	var kinds []string
	for _, sc := range scriptsOf(c.obs.cmd, c.obs.stdin) {
		for _, k := range runKinds(sc.Text) {
			if !hasStr(kinds, k) {
				kinds = append(kinds, k)
			}
		}
		if sc.Remote || sc.Python {
			remoteCommit = remoteCommit || (sc.Remote && strings.Contains(sc.Text, "git commit"))
			continue
		}
		if d, ok := commitDir(sc.Text); ok && !isCommit {
			at, isCommit = joinDir(sc.Dir, d), true
		}
	}
	if !isCommit && !remoteCommit && len(kinds) == 0 {
		return prev
	}
	base, home, o, l := s.eventBase(c, time.Now()), s.homeOf(c.ws), *c.obs, s.Events
	return func(j *job) {
		if prev != nil {
			prev(j)
		}
		code := j.code
		l.Add(func() []Event {
			var out []Event
			run := func(k string, ts time.Time) {
				e := base
				e.TS, e.Op, e.Act, e.Cmd, e.Path, e.Code = ts, "run", k, clip(o.cmd, cmdMax), cleanRel(o.dir), &code
				out = append(out, e)
			}
			if hasStr(kinds, "verify") {
				run("verify", base.TS)
			}
			if isCommit {
				out = append(out, l.commitEvent(base, home, o, at, code))
			} else if remoteCommit {
				run("commit", time.Now())
			}
			if hasStr(kinds, "ship") {
				run("ship", time.Now().Add(time.Millisecond))
			}
			return out
		})
	}
}

// commitEvent records a finished commit with the new HEAD when it succeeded.
func (l *EventLog) commitEvent(base Event, home string, o obsCtx, at string, code int) Event {
	dir := resolveShell(filepath.Join(base.Root, filepath.FromSlash(cleanRel(o.dir))), "", at)
	real := realPath(dir)
	// repoOf starts from the parent of its argument, so hand it a name inside dir.
	repo := l.layout.get().repoOf(filepath.Join(real, "x"), realPath(base.Root), home)
	e := base
	e.TS = time.Now()
	e.Op, e.Cmd, e.Path, e.Real, e.Repo, e.Code = "commit", clip(o.cmd, cmdMax), relOrAbs(base.Root, dir), real, &repo, &code
	if code == 0 {
		if b, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output(); err == nil {
			e.SHA = strings.TrimSpace(string(b))
		}
	}
	return e
}

// resolveShell makes a path from a command line absolute: ~ is the user's
// home, relative paths go from the exec dir plus the cd in effect.
func resolveShell(execDir, cd, p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if strings.HasPrefix(cd, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			cd = filepath.Join(h, cd[2:])
		}
	}
	if filepath.IsAbs(cd) {
		return filepath.Join(cd, p)
	}
	return filepath.Join(execDir, cd, p)
}

// relOrAbs is rel to the root when inside it, else the absolute path.
func relOrAbs(root, abs string) string {
	r, err := filepath.Rel(root, abs)
	if err != nil || r == ".." || strings.HasPrefix(r, "../") {
		return abs
	}
	return filepath.ToSlash(r)
}

// gateEvent records the outcome of a commit gate.
func (s *Server) gateEvent(c *reqCtx, st *CheckState) {
	if s.Events == nil {
		return
	}
	e := s.eventBase(c, time.Now())
	ok := st.OK && !st.Skipped
	e.Op, e.OK, e.Skipped, e.Failed = "gate", &ok, st.Skipped, st.Failed
	s.Events.Add(func() []Event { return []Event{e} })
}

// ckptEvent records an agent checkpoint in the event log and the activity registry.
func (s *Server) ckptEvent(c *reqCtx, req *proto.CkptReq) (time.Time, error) {
	now := time.Now()
	ck, err := ckptFrom(req)
	if err != nil {
		return now, errf(proto.CodeBadRequest, err.Error())
	}
	if modePhases[ck.Phase] {
		ck.Steps = playbookSteps(s.homeOf(c.ws), ck.Decision)
	}
	stats, err := s.activity.ckpt(s.actWhoOf(c), now, ck, nil)
	if err != nil {
		return now, errf(proto.CodeBadRequest, err.Error())
	}
	if s.Events == nil {
		return now, nil
	}
	e := s.eventBase(c, now)
	e.Op = "ckpt"
	e.Ckpt, e.Stats = &ck, stats
	s.Events.Add(func() []Event { return []Event{e} })
	return now, nil
}

// conflictEvent records a write refused because the file changed since the
// agent read it.
func (s *Server) conflictEvent(c *reqCtx, op string, err error, paths []string) {
	var ae *apiErr
	if s.Events == nil || !writeOps[op] || !errors.As(err, &ae) || ae.code != proto.CodeConflict {
		return
	}
	base := s.eventBase(c, time.Now())
	for _, p := range paths {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(base.Root, filepath.FromSlash(cleanRel(p)))
		}
		e := base
		e.Op, e.Act, e.Path = "conflict", op, relOrAbs(base.Root, abs)
		s.Events.Add(func() []Event { return []Event{e} })
	}
}
