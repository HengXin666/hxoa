package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Recycling (#87): connections and worktrees an agent dispatch left behind
// are temporary; the user's own workspaces and the connections they made in
// the panel are not, and nothing here ever touches them.
//
//   - kind: a token is temp when it was minted with temp (AIOA mappings) or
//     is a paired Auto token; a workspace is temp only when registered with
//     temp. Everything else is the user's.
//   - handoff: a temp connection is recycled only after it has been idle
//     (no request) for the handoff period, 7 days by default, so whoever
//     takes over still finds the worktree and branch.
//   - never someone's work: a worktree with uncommitted changes, a
//     connection that is online, has running jobs or is marked keep is held,
//     not removed; branches go only when fully merged (git branch -d).
//   - not often: one sweep 10 minutes after start, then every 6 hours.

const (
	defaultRecycleIdle = 7 * 24 * time.Hour
	recycleEvery       = 6 * time.Hour
	recycleFirst       = 10 * time.Minute
)

// RecycleConfig is the owner's setting; zero values mean the defaults.
type RecycleConfig struct {
	IdleHours int  `json:"idle_hours,omitempty"` // handoff period; 0 is 7 days
	Off       bool `json:"off,omitempty"`        // no automatic sweeps
}

func (c RecycleConfig) idle() time.Duration {
	if c.IdleHours > 0 {
		return time.Duration(c.IdleHours) * time.Hour
	}
	return defaultRecycleIdle
}

// IsTemp reports whether the token is an agent's temporary connection.
func (t *Token) IsTemp() bool { return t.Temp || t.Auto }

// lastActive is the token's last request, or its creation when it never made one.
func (t *Token) lastActive() time.Time {
	if t.LastSeen.After(t.Created) {
		return t.LastSeen
	}
	return t.Created
}

// recycleAt is when a temp token becomes due, nil for the user's own.
func (s *Store) recycleAt(t *Token) *time.Time {
	if !t.IsTemp() || t.Keep {
		return nil
	}
	at := t.lastActive().Add(s.Recycle().idle())
	return &at
}

func (s *Store) Recycle() RecycleConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.recycle
}

func (s *Store) SetRecycle(c RecycleConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.IdleHours < 0 {
		c.IdleHours = 0
	}
	s.recycle = c
	s.dirty = true
	s.saveLocked()
}

// SetTokenKind changes a token's temp and keep flags; nil leaves one as is.
func (s *Store) SetTokenKind(id string, temp, keep *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tokens {
		if t.ID == id {
			if temp != nil {
				t.Temp = *temp
			}
			if keep != nil {
				t.Keep = *keep
			}
			s.dirty = true
			return s.saveLocked()
		}
	}
	return errNoToken
}

func (s *Store) SetWorkspaceTemp(id string, temp bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.ws[id]
	if w == nil {
		return errNoWorkspace
	}
	w.Temp = temp
	s.dirty = true
	return s.saveLocked()
}

var (
	errNoToken     = &apiErr{code: proto.CodeNotFound, msg: "令牌不存在"}
	errNoWorkspace = &apiErr{code: proto.CodeNotFound, msg: "工作区不存在"}
)

// RecycleItem is one thing a sweep looked at and what it did (or would do).
type RecycleItem struct {
	Kind   string    `json:"kind"` // token | worker | workspace
	ID     string    `json:"id"`
	Label  string    `json:"label"`
	WS     string    `json:"ws"`
	Idle   string    `json:"idle"`             // since the last activity
	Action string    `json:"action"`           // recycle | hold
	Reason string    `json:"reason,omitempty"` // why held
	Since  time.Time `json:"since"`
}

type RecycleReport struct {
	At     time.Time     `json:"at"`
	DryRun bool          `json:"dry_run"`
	Idle   string        `json:"idle"` // the handoff period used
	Items  []RecycleItem `json:"items"`
	// User counts the user's own workspaces and connections left untouched
	UserWorkspaces int `json:"user_workspaces"`
	UserTokens     int `json:"user_tokens"`
	TempTokens     int `json:"temp_tokens"`
}

type recycler struct {
	once sync.Once
	mu   sync.Mutex // one sweep at a time
	last *RecycleReport
}

func hasJobs(owner string) bool {
	found := false
	jobs.Range(func(_, v any) bool {
		if j := v.(*job); j.owner == owner && !jobDone(j) {
			found = true
			return false
		}
		return true
	})
	return found
}

func jobDone(j *job) bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

func idleText(d time.Duration) string {
	if d >= 48*time.Hour {
		return itoa(int(d/(24*time.Hour))) + " 天"
	}
	return itoa(int(d/time.Hour)) + " 小时"
}

// dropToken deletes a token and cleans its worker the way the panel's delete
// does: the worktree goes when clean, the branch only when fully merged.
func (s *Server) dropToken(t *Token, ws *Workspace) {
	s.Store.DeleteToken(t.ID)
	s.tokenEvent("deleted", t, ws)
	killJobs(t.ID)
	s.collab.forget(t.ID)
	if ws != nil && ws.Workers {
		if st := workerStatus(ws, t); st.Exists && len(st.Dirty) == 0 {
			removeWorker(ws, t)
		}
	}
}

// RecycleSweep looks at every temp thing and, unless dry, reclaims what is
// past the handoff period and safe to remove.
func (s *Server) RecycleSweep(dry bool, now time.Time) *RecycleReport {
	s.recycle.mu.Lock()
	defer s.recycle.mu.Unlock()
	idle := s.Store.Recycle().idle()
	rep := &RecycleReport{At: now, DryRun: dry, Idle: idleText(idle), Items: []RecycleItem{}}
	wss, ts := s.Store.Snapshot()
	byID := map[string]*Workspace{}
	for i := range wss {
		byID[wss[i].ID] = &wss[i]
		if !wss[i].Temp {
			rep.UserWorkspaces++
		}
	}
	keys := map[string]bool{} // worker keys still owned by a token
	for i := range ts {
		t := &ts[i]
		keys[workerKey(t)] = true
		if !t.IsTemp() {
			rep.UserTokens++
			continue
		}
		rep.TempTokens++
		if t.Auto {
			continue // goes with the token it pairs (dropOrphansLocked)
		}
		since := t.lastActive()
		if now.Sub(since) < idle {
			continue
		}
		ws := byID[t.Workspace]
		it := RecycleItem{Kind: "token", ID: t.ID, Label: t.Label, Idle: idleText(now.Sub(since)), Since: since, Action: "recycle"}
		if ws != nil {
			it.WS = ws.Name
		}
		switch {
		case t.Keep:
			it.Action, it.Reason = "hold", "标了保留"
		case s.Store.Online(t):
			it.Action, it.Reason = "hold", "在线"
		case hasJobs(t.ID):
			it.Action, it.Reason = "hold", "还有后台命令在跑"
		case ws != nil && ws.Workers:
			if st := workerStatus(ws, t); st.Exists && len(st.Dirty) > 0 {
				it.Action, it.Reason = "hold", "工作树有未提交改动"
			}
		}
		if it.Action == "recycle" && !dry {
			s.dropToken(t, ws)
			delete(keys, workerKey(t))
		}
		rep.Items = append(rep.Items, it)
	}
	// worktrees no token owns any more (token deleted while the worktree was
	// dirty, or by an older hxoad); the user's own checkout is never in here
	for i := range wss {
		w := &wss[i]
		dir := filepath.Join(w.Path, ".hxoa", "workers")
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() || keys[e.Name()] {
				continue
			}
			p := filepath.Join(dir, e.Name())
			fi, err := e.Info()
			if err != nil {
				continue
			}
			since := fi.ModTime()
			if gi, err := os.Stat(filepath.Join(p, ".git")); err == nil && gi.ModTime().After(since) {
				since = gi.ModTime()
			}
			if now.Sub(since) < idle {
				continue
			}
			it := RecycleItem{Kind: "worker", ID: e.Name(), Label: e.Name(), WS: w.Name, Idle: idleText(now.Sub(since)), Since: since, Action: "recycle"}
			if out, err := git(p, "status", "--porcelain"); err != nil {
				it.Action, it.Reason = "hold", "读不到 git 状态"
			} else if strings.TrimSpace(out) != "" {
				it.Action, it.Reason = "hold", "工作树有未提交改动"
			}
			if it.Action == "recycle" && !dry {
				worktreeMu.Lock()
				ready.Delete(p)
				git(w.Path, "worktree", "remove", "--force", p)
				// unmerged work survives: -d refuses a branch not merged
				git(w.Path, "branch", "-d", "hxoa/"+e.Name())
				worktreeMu.Unlock()
			}
			rep.Items = append(rep.Items, it)
		}
	}
	// temp workspaces nobody connects to any more: unregistered, files kept
	_, left := s.Store.Snapshot()
	for i := range wss {
		w := &wss[i]
		if !w.Temp || now.Sub(w.Created) < idle {
			continue
		}
		it := RecycleItem{Kind: "workspace", ID: w.ID, Label: w.Name, WS: w.Name, Idle: idleText(now.Sub(w.Created)), Since: w.Created, Action: "recycle"}
		for _, t := range left {
			if t.Workspace == w.ID && !t.Auto {
				it.Action, it.Reason = "hold", "还有连接"
				break
			}
		}
		if it.Action == "recycle" && !dry {
			s.Store.DeleteWorkspace(w.ID)
		}
		rep.Items = append(rep.Items, it)
	}
	sort.SliceStable(rep.Items, func(i, j int) bool { return rep.Items[i].Since.Before(rep.Items[j].Since) })
	if !dry {
		for _, it := range rep.Items {
			if it.Action == "recycle" {
				s.ops.add(opEntry{At: now, Who: "回收", WS: it.WS, Op: "recycle-" + it.Kind, Target: it.Label, OK: true, Note: "闲置 " + it.Idle})
			}
		}
		s.recycle.last = rep
	}
	return rep
}

func (s *Server) startRecycle() {
	s.recycle.once.Do(func() {
		go func() {
			time.Sleep(recycleFirst)
			for {
				if !s.Store.Recycle().Off {
					s.RecycleSweep(false, time.Now())
				}
				time.Sleep(recycleEvery)
			}
		}()
	})
}

func (s *Server) recycleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/recycle", func(w http.ResponseWriter, r *http.Request) {
		s.recycle.mu.Lock()
		last := s.recycle.last
		s.recycle.mu.Unlock()
		c := s.Store.Recycle()
		writeJSON(w, 200, map[string]any{"ok": true, "config": c, "idle_hours": int(c.idle() / time.Hour), "every_hours": int(recycleEvery / time.Hour), "last": last, "plan": s.RecycleSweep(true, time.Now())})
	})
	mux.HandleFunc("PATCH /api/recycle", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IdleHours *int  `json:"idle_hours"`
			Off       *bool `json:"off"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		c := s.Store.Recycle()
		if in.IdleHours != nil {
			c.IdleHours = *in.IdleHours
		}
		if in.Off != nil {
			c.Off = *in.Off
		}
		s.Store.SetRecycle(c)
		writeJSON(w, 200, map[string]any{"ok": true, "config": s.Store.Recycle()})
	})
	mux.HandleFunc("POST /api/recycle/run", func(w http.ResponseWriter, r *http.Request) {
		dry := r.URL.Query().Get("dry") == "1"
		writeJSON(w, 200, map[string]any{"ok": true, "report": s.RecycleSweep(dry, time.Now())})
	})
}
