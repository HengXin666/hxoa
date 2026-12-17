package server

import (
	"errors"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// pstack workflow switch: a default per workspace, an override per connection,
// and the per-connection task state the gate in pstack_gate.go reads.

// PstackLevel is how hard hxoad holds a connection to the pstack workflow.
// "" on a token inherits the workspace; "" on a workspace means automatic.
type PstackLevel string

const (
	PstackInherit PstackLevel = ""
	PstackOff     PstackLevel = "off"
	PstackHint    PstackLevel = "hint"
	PstackEnforce PstackLevel = "enforce"
)

var pstackLabels = map[PstackLevel]string{PstackOff: "关", PstackHint: "提示", PstackEnforce: "强制"}

func parsePstack(s string) (PstackLevel, error) {
	l := PstackLevel(strings.TrimSpace(s))
	if l == PstackInherit || pstackLabels[l] != "" {
		return l, nil
	}
	return "", errors.New("pstack 级别只能是 off, hint, enforce 或留空 (继承)")
}

// resolvePstack: the connection's own level, else the workspace's, else
// enforce when the linked home library ships pstack, else off.
func resolvePstack(tok, ws PstackLevel, homeHasPstack bool) PstackLevel {
	switch {
	case tok != PstackInherit:
		return tok
	case ws != PstackInherit:
		return ws
	case homeHasPstack:
		return PstackEnforce
	}
	return PstackOff
}

// homeHasPstack: the workspace is linked to a home library holding .agents/pstack.
func (s *Server) homeHasPstack(ws *Workspace) bool {
	h := s.homeWorkspace(ws)
	return h != nil && isDir(filepath.Join(h.Path, ".agents", "pstack"))
}

func (s *Server) pstackDefault(ws *Workspace) PstackLevel {
	return resolvePstack(PstackInherit, ws.Pstack, s.homeHasPstack(ws))
}

func (s *Server) pstackLevel(ws *Workspace, t *Token) PstackLevel {
	return resolvePstack(t.Pstack, ws.Pstack, s.homeHasPstack(ws))
}

// SetTokenPstack sets a connection's override; "" inherits the workspace.
func (s *Store) SetTokenPstack(id string, l PstackLevel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tokenByIDLocked(id)
	if t == nil {
		return errors.New("令牌不存在")
	}
	t.Pstack = l
	s.dirty = true
	return s.saveLocked()
}

// cutsTask says whether a step starts a new task: an idle gap, a login or
// pstack entry read after writing, or a write after committing.
func cutsTask(idle time.Duration, start, write, wrote, committed bool) bool {
	return idle > EpisodeGap || (start && wrote) || (write && committed)
}

// taskGap: a session idle this long loses its mode. Sessions are per agent,
// so waiting on CI or the user keeps the chosen mode.
const taskGap = 2 * time.Hour

// taskStep is what one agent request means for the task state.
type taskStep struct {
	at    time.Time
	start bool // login, or a read of the poteto-mode entry
	write bool // a file write, or an exec that writes, commits, pushes or opens a PR
	mode  bool // a mode checkpoint
}

// pstackTask is where a connection's current task stands. It is cut like an
// Episode except that a commit does not end it: one feature is several
// commits under one chosen mode.
type pstackTask struct {
	last   time.Time
	mode   bool
	wrote  bool
	warned bool // hint: the missing-mode notice went out
}

// at is the task as it stands when s arrives; a fresh task has no last step.
func (t pstackTask) at(s taskStep) pstackTask {
	if !t.last.IsZero() && (s.at.Sub(t.last) > taskGap || cutsTask(0, s.start, s.write, t.wrote, false)) {
		return pstackTask{}
	}
	return t
}

func (t pstackTask) with(s taskStep) pstackTask {
	t = t.at(s)
	t.last = s.at
	t.wrote = t.wrote || s.write
	t.mode = t.mode || s.mode
	return t
}

// modePhases are the checkpoint phases that record the chosen mode.
var modePhases = map[string]bool{"mode": true, "entry": true, "playbook": true}

// isEntry: the poteto-mode SKILL.md or worker.md, read at the start of a task.
func isEntry(p string) bool {
	p = filepath.ToSlash(p)
	return path.Base(path.Dir(p)) == "poteto-mode" && (path.Base(p) == "SKILL.md" || path.Base(p) == "worker.md")
}

// taskKey is the session a pstack task belongs to: the owning token, the
// sub-agent and the login session, so parallel agents keep their own mode.
func taskKey(owner string, c *reqCtx) string { return owner + "|" + c.agent + "|" + c.sess }

// pstackTasks holds each session's task; store, when set, keeps them across restarts.
type pstackTasks struct {
	mu     sync.Mutex
	m      map[string]pstackTask
	hints  map[string]string // key + rule -> the hint last pushed, so a hint repeats only when it changes
	store  *Store
	loaded bool
}

// loadLocked reads the saved tasks once.
func (p *pstackTasks) loadLocked() {
	if p.loaded {
		return
	}
	p.loaded = true
	if p.m == nil {
		p.m = map[string]pstackTask{}
	}
	if p.store == nil {
		return
	}
	for k, v := range p.store.PstackTasks() {
		p.m[k] = pstackTask{last: v.Last, mode: v.Mode, wrote: v.Wrote}
	}
}

func (p *pstackTasks) hintOnce(key, rule, msg string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hints == nil {
		p.hints = map[string]string{}
	}
	k := key + "\x00" + rule
	if p.hints[k] == msg {
		return false
	}
	p.hints[k] = msg
	return true
}

func (p *pstackTasks) get(key string, s taskStep) pstackTask {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadLocked()
	return p.m[key].at(s)
}

// record folds a step that went through into the stored task.
func (p *pstackTasks) record(key string, s taskStep) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadLocked()
	t := p.m[key].with(s)
	p.m[key] = t
	if p.store != nil {
		p.store.SavePstackTask(key, PstackTaskState{Last: t.last, Mode: t.mode, Wrote: t.wrote})
	}
}

func (p *pstackTasks) warn(key string, s taskStep) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadLocked()
	t := p.m[key].at(s)
	t.warned = true
	p.m[key] = t
}

// pstackShown is the level as the login reply carries it: empty when off.
func pstackShown(l PstackLevel) string {
	if l == PstackOff {
		return ""
	}
	return string(l)
}

// PstackTaskState is a session's task as state.json keeps it.
type PstackTaskState struct {
	Last  time.Time `json:"last"`
	Mode  bool      `json:"mode,omitempty"`
	Wrote bool      `json:"wrote,omitempty"`
}

// PstackTasks returns a copy of the saved session tasks.
func (s *Store) PstackTasks() map[string]PstackTaskState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]PstackTaskState, len(s.tasks))
	for k, v := range s.tasks {
		out[k] = v
	}
	return out
}

// SavePstackTask keeps one session's task, dropping tasks idle past taskGap.
func (s *Store) SavePstackTask(key string, t PstackTaskState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks == nil {
		s.tasks = map[string]PstackTaskState{}
	}
	if old, ok := s.tasks[key]; ok && old == t {
		return
	}
	s.tasks[key] = t
	for k, v := range s.tasks {
		if t.Last.Sub(v.Last) > taskGap {
			delete(s.tasks, k)
		}
	}
	s.dirty = true
}

// ByeSession marks one login session of a token as logged out; any later
// request of that session clears it.
func (s *Store) ByeSession(tok, sess string, bye bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := tok + "|" + sess
	if !bye {
		if s.byeSess[k] {
			delete(s.byeSess, k)
		}
		return
	}
	if s.byeSess == nil {
		s.byeSess = map[string]bool{}
	}
	s.byeSess[k] = true
}
