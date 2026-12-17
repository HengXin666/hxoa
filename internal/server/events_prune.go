package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The observe page keeps its removals in the same MonitorState as the
// activity overview, under its own keys: obs:<session id>, oconn:<token id>
// and ospace:<workspace>. A restored session is kept under Restored["obs:<id>"].

const (
	defObsHideMin    = 24 * 60
	minObsRetainDays = 3 // the activity overview replays the log from yesterday on
)

func (m MonitorState) obsHide() time.Duration {
	return time.Duration(cmp0(m.ObsHideMin, defObsHideMin)) * time.Minute
}

// obsFate places an observe session the way fate places a lane: dismissed by
// the owner until it moves again, archived once it has ended and stayed quiet
// past the hide threshold, active otherwise.
func obsFate(ss Session, mon MonitorState, now time.Time) *ActFate {
	restored := mon.Restored["obs:"+ss.ID]
	since := ss.End
	if restored.After(since) {
		since = restored
	}
	keys := []string{"obs:" + ss.ID, "oconn:" + ss.Tok}
	for _, w := range ss.Workspaces {
		keys = append(keys, "ospace:"+w)
	}
	revived := false
	for _, k := range keys {
		at, ok := mon.Hidden[k]
		if !ok || !at.After(restored) {
			continue
		}
		if ss.End.After(at) {
			revived = true
			continue
		}
		return &ActFate{Status: fateDismissed, Why: k[:strings.IndexByte(k, ':')], At: at}
	}
	if !ss.Active && now.Sub(since) > mon.obsHide() {
		return &ActFate{Status: fateArchived, Why: "idle", At: since, Revived: revived}
	}
	return &ActFate{Status: fateActive, At: since, Revived: revived}
}

// ObsMonitor is the observe page's cleanup settings and dismissed connections and workspaces.
type ObsMonitor struct {
	Hidden     []ActHidden `json:"hidden"`
	HideMin    int         `json:"hide_min"`
	RetainDays int         `json:"retain_days"`
}

func (m MonitorState) obsView() *ObsMonitor {
	out := &ObsMonitor{Hidden: []ActHidden{}, HideMin: cmp0(m.ObsHideMin, defObsHideMin), RetainDays: m.ObsRetainDays}
	for k, at := range m.Hidden {
		if strings.HasPrefix(k, "oconn:") || strings.HasPrefix(k, "ospace:") {
			out.Hidden = append(out.Hidden, ActHidden{k, at})
		}
	}
	return out
}

func (s *Store) SetObsLimits(hideMin, retainDays int) error {
	return s.editMonitor(func(m *MonitorState) { m.ObsHideMin, m.ObsRetainDays = hideMin, retainDays }, time.Now())
}

// pruneLogs deletes daily files older than the retention; 0 keeps them all.
func pruneLogs(dir string, days int, now time.Time) int {
	if days <= 0 {
		return 0
	}
	if days < minObsRetainDays {
		days = minObsRetainDays
	}
	cut := now.AddDate(0, 0, -days).Format("2006-01-02")
	ents, _ := os.ReadDir(dir)
	n := 0
	for _, e := range ents {
		day, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || e.IsDir() || len(day) != len(cut) || day >= cut {
			continue
		}
		if _, err := time.Parse("2006-01-02", day); err != nil {
			continue
		}
		if os.Remove(filepath.Join(dir, e.Name())) == nil {
			n++
		}
	}
	return n
}

func (l *EventLog) prune(now time.Time) {
	if l.store != nil {
		pruneLogs(l.dir, l.store.Monitor().ObsRetainDays, now)
	}
}

// obsSettingsRoute: PUT /api/observe/settings {"hide_min", "retain_days"}, panel only.
func (s *Server) obsSettingsRoute(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/observe/settings", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			HideMin    int `json:"hide_min"`
			RetainDays int `json:"retain_days"`
		}
		if err := decodeJSON(r, &req); err != nil || req.HideMin < 1 || req.HideMin > 30*24*60 || req.RetainDays < 0 || req.RetainDays > 3650 || (req.RetainDays > 0 && req.RetainDays < minObsRetainDays) {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "收起时间要在 1 分钟到 30 天之间; 保留天数为 0 (不删) 或至少 3 天"})
			return
		}
		if err := s.Store.SetObsLimits(req.HideMin, req.RetainDays); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		pruned := 0
		if s.Events != nil {
			s.Events.Flush()
			pruned = pruneLogs(s.Events.Dir(), req.RetainDays, time.Now())
		}
		writeJSON(w, 200, map[string]any{"ok": true, "pruned": pruned})
	})
}
