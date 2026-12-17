package server

import (
	"net/http"
	"strings"
	"time"
)

// Which section of the overview a lane belongs in: the owner's own dismissals
// first, then finished work, then lanes gone silent.

const (
	defDoneHideMin    = 30
	defIdleArchiveMin = 6 * 60
	monHiddenKeep     = 30 * 24 * time.Hour
	monRestoredKeep   = actLaneTTL
)

// MonitorState is what the owner decided about the overview, kept in state.json.
// Hidden keys are lane:<id>, conn:<token id> or space:<workspace name>.
type MonitorState struct {
	Hidden         map[string]time.Time `json:"hidden,omitempty"`
	Restored       map[string]time.Time `json:"restored,omitempty"` // lane id -> restored at
	DoneHideMin    int                  `json:"done_hide_min,omitempty"`
	IdleArchiveMin int                  `json:"idle_archive_min,omitempty"`
	ObsHideMin     int                  `json:"obs_hide_min,omitempty"`    // observe: ended sessions auto-removed after
	ObsRetainDays  int                  `json:"obs_retain_days,omitempty"` // observe: daily logs kept, 0 keeps all
}

func (m MonitorState) doneHide() time.Duration {
	return time.Duration(cmp0(m.DoneHideMin, defDoneHideMin)) * time.Minute
}

func (m MonitorState) idleArchive() time.Duration {
	return time.Duration(cmp0(m.IdleArchiveMin, defIdleArchiveMin)) * time.Minute
}

func cmp0(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

type fateStatus string

const (
	fateActive    fateStatus = "active"
	fateDone      fateStatus = "done"
	fateArchived  fateStatus = "archived"
	fateDismissed fateStatus = "dismissed"
)

// ActFate places a lane: Why is lane, conn or space for a dismissal, plan,
// merged, closed or bye for finished work, idle for an archive. At is when
// the dismissal was made or when the lane last moved. Hidden marks finished
// work past the done threshold; Revived a dismissed lane that moved again.
type ActFate struct {
	Status  fateStatus `json:"status"`
	Why     string     `json:"why,omitempty"`
	At      time.Time  `json:"at"`
	Hidden  bool       `json:"hidden,omitempty"`
	Revived bool       `json:"revived,omitempty"`
}

// shown is whether the overview lists the lane outside the 已移除 view.
func (f *ActFate) shown() bool {
	return f == nil || f.Status == fateActive || (f.Status == fateDone && !f.Hidden)
}

// fateIn is what the lane's fate depends on outside the lane itself.
type fateIn struct {
	mon MonitorState
	bye map[string]bool // token ids whose client logged out
}

// fate works out where v goes; running tells a lane with a command still going.
func fate(v AgentActivity, running bool, in fateIn, now time.Time) ActFate {
	since := v.Last
	restored := in.mon.Restored[v.ID]
	if restored.After(since) {
		since = restored
	}
	revived := false
	for _, k := range [...]string{"lane:" + v.ID, "conn:" + v.Tok, "space:" + firstOf(v.Space, v.WS)} {
		at, ok := in.mon.Hidden[k]
		if !ok || !at.After(restored) {
			continue
		}
		if v.Last.After(at) {
			revived = true
			continue
		}
		return ActFate{Status: fateDismissed, Why: k[:strings.IndexByte(k, ':')], At: at}
	}
	idle := now.Sub(since)
	if why := finished(v, in); why != "" && !running && idle >= actWorkingFor {
		return ActFate{Status: fateDone, Why: why, At: since, Hidden: idle > in.mon.doneHide(), Revived: revived}
	}
	if !running && idle > in.mon.idleArchive() {
		return ActFate{Status: fateArchived, Why: "idle", At: since, Revived: revived}
	}
	return ActFate{Status: fateActive, At: since, Revived: revived}
}

// finished names why a lane's work is over, "" while it is not: every item
// of its structured plan done, its newest known issue or PR closed or merged, or its client logged out.
func finished(v AgentActivity, in fateIn) string {
	shown, done := 0, 0
	for _, s := range v.Steps {
		if s.ID == "" || s.State == stepDropped {
			continue
		}
		shown++
		if s.State == stepDone {
			done++
		}
	}
	if shown > 0 && done == shown {
		return "plan"
	}
	for _, l := range v.Links {
		if l.State == "" {
			continue
		}
		if l.State == "merged" || l.State == "closed" {
			return l.State
		}
		break
	}
	if in.bye[v.Tok] || in.bye[v.Tok+"|"+v.Session] {
		return "bye"
	}
	return ""
}

// Monitor returns a copy of the owner's overview decisions.
func (s *Store) Monitor() MonitorState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := s.monitor
	m.Hidden, m.Restored = copyTimes(m.Hidden), copyTimes(m.Restored)
	return m
}

// Byes is the set of token ids whose client logged out.
func (s *Store) Byes() map[string]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]bool{}
	for _, t := range s.tokens {
		if t.Bye {
			out[t.ID] = true
		}
	}
	for k := range s.byeSess {
		out[k] = true
	}
	return out
}

// HideLanes dismisses keys at at; RestoreLanes undoes it, and a lane id also
// restarts the lane's own clock so finished or idle work shows again.
func (s *Store) HideLanes(keys []string, at time.Time) error {
	return s.editMonitor(func(m *MonitorState) {
		for _, k := range keys {
			m.Hidden[k] = at
		}
	}, at)
}

func (s *Store) RestoreLanes(keys []string, at time.Time) error {
	return s.editMonitor(func(m *MonitorState) {
		for _, k := range keys {
			delete(m.Hidden, k)
			if id, ok := strings.CutPrefix(k, "lane:"); ok {
				m.Restored[id] = at
			} else if strings.HasPrefix(k, "obs:") {
				m.Restored[k] = at
			}
		}
	}, at)
}

func (s *Store) SetMonitorLimits(doneHideMin, idleArchiveMin int) error {
	return s.editMonitor(func(m *MonitorState) { m.DoneHideMin, m.IdleArchiveMin = doneHideMin, idleArchiveMin }, time.Now())
}

func (s *Store) editMonitor(fn func(*MonitorState), now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &s.monitor
	if m.Hidden == nil {
		m.Hidden = map[string]time.Time{}
	}
	if m.Restored == nil {
		m.Restored = map[string]time.Time{}
	}
	fn(m)
	prune(m.Hidden, now.Add(-monHiddenKeep))
	prune(m.Restored, now.Add(-monRestoredKeep))
	s.dirty = true
	return s.saveLocked()
}

func prune(m map[string]time.Time, before time.Time) {
	for k, t := range m {
		if t.Before(before) {
			delete(m, k)
		}
	}
}

func copyTimes(m map[string]time.Time) map[string]time.Time {
	out := make(map[string]time.Time, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ActMonitor is the owner's settings and dismissed connections and workspaces, for the panel.
type ActMonitor struct {
	Hidden         []ActHidden `json:"hidden"`
	DoneHideMin    int         `json:"done_hide_min"`
	IdleArchiveMin int         `json:"idle_archive_min"`
}

type ActHidden struct {
	Key string    `json:"key"`
	At  time.Time `json:"at"`
}

func (m MonitorState) view() *ActMonitor {
	out := &ActMonitor{Hidden: []ActHidden{}, DoneHideMin: cmp0(m.DoneHideMin, defDoneHideMin), IdleArchiveMin: cmp0(m.IdleArchiveMin, defIdleArchiveMin)}
	for k, at := range m.Hidden {
		if strings.HasPrefix(k, "conn:") || strings.HasPrefix(k, "space:") {
			out.Hidden = append(out.Hidden, ActHidden{k, at})
		}
	}
	return out
}

var monScopes = map[string]bool{"lane": true, "conn": true, "space": true, "obs": true, "oconn": true, "ospace": true}

// monitorRoutes lets the owner dismiss, restore and tune what the overview shows.
func (s *Server) monitorRoutes(mux *http.ServeMux) {
	keys := func(w http.ResponseWriter, r *http.Request) ([]string, bool) {
		var req struct {
			Keys []string `json:"keys"`
		}
		if err := decodeJSON(r, &req); err != nil || len(req.Keys) == 0 {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "keys 不能为空"})
			return nil, false
		}
		for _, k := range req.Keys {
			scope, id, _ := strings.Cut(k, ":")
			if !monScopes[scope] || id == "" {
				writeJSON(w, 400, map[string]any{"ok": false, "error": "不认识的键 " + k})
				return nil, false
			}
		}
		return req.Keys, true
	}
	done := func(w http.ResponseWriter, err error) {
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}
	mux.HandleFunc("POST /api/activity/hide", func(w http.ResponseWriter, r *http.Request) {
		if k, ok := keys(w, r); ok {
			done(w, s.Store.HideLanes(k, time.Now()))
		}
	})
	mux.HandleFunc("POST /api/activity/restore", func(w http.ResponseWriter, r *http.Request) {
		if k, ok := keys(w, r); ok {
			done(w, s.Store.RestoreLanes(k, time.Now()))
		}
	})
	mux.HandleFunc("POST /api/activity/clear-done", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		var k []string
		for _, a := range s.activity.snapshot(now).Agents {
			if a.Fate != nil && a.Fate.Status == fateDone && !a.Fate.Hidden {
				k = append(k, "lane:"+a.ID)
			}
		}
		if len(k) == 0 {
			writeJSON(w, 200, map[string]any{"ok": true, "cleared": 0})
			return
		}
		if err := s.Store.HideLanes(k, now); err != nil {
			done(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "cleared": len(k)})
	})
	mux.HandleFunc("PUT /api/activity/settings", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DoneHideMin    int `json:"done_hide_min"`
			IdleArchiveMin int `json:"idle_archive_min"`
		}
		if err := decodeJSON(r, &req); err != nil || req.DoneHideMin < 1 || req.IdleArchiveMin < 1 || req.DoneHideMin > 7*24*60 || req.IdleArchiveMin > 7*24*60 {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "阈值要在 1 分钟到 7 天之间"})
			return
		}
		done(w, s.Store.SetMonitorLimits(req.DoneHideMin, req.IdleArchiveMin))
	})
}
