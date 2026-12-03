package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Baseline hides older events from the observe screens without deleting
// them: everything before Cutoff stays in the log. Locked freezes it.
type Baseline struct {
	Cutoff *time.Time `json:"cutoff,omitempty"`
	Locked bool       `json:"locked,omitempty"`
}

var errBaselineLocked = errors.New("显示基线已锁定, 先解锁")

func (s *Store) Baseline() Baseline {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.baseline
}

// SetBaseline applies clear (hide everything before at), show (drop the
// cutoff), lock or unlock. Clear and show are refused while locked.
func (s *Store) SetBaseline(action string, at time.Time) (Baseline, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.baseline
	switch action {
	case "clear", "show":
		if b.Locked {
			return b, errBaselineLocked
		}
		b.Cutoff = nil
		if action == "clear" {
			c := at.Truncate(time.Second)
			b.Cutoff = &c
		}
	case "lock":
		b.Locked = true
	case "unlock":
		b.Locked = false
	default:
		return b, errors.New("未知操作: " + action)
	}
	s.baseline = b
	s.dirty = true
	return b, nil
}

// observeSince is the earliest event a screen shows: now minus the range,
// never before the baseline unless all=1.
func (s *Server) observeSince(r *http.Request, def time.Duration) time.Time {
	d, err := time.ParseDuration(r.URL.Query().Get("since"))
	if err != nil || d <= 0 {
		d = def
	}
	since := time.Now().Add(-d)
	if c := s.Store.Baseline().Cutoff; c != nil && r.URL.Query().Get("all") != "1" && c.After(since) {
		since = *c
	}
	return since
}

// baselineRoutes: GET /api/observe/baseline, POST {"action": clear|show|lock|unlock}.
func (s *Server) baselineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/observe/baseline", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "baseline": s.Store.Baseline()})
	})
	mux.HandleFunc("POST /api/observe/baseline", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Action string }
		json.NewDecoder(r.Body).Decode(&in)
		b, err := s.Store.SetBaseline(in.Action, time.Now())
		if err != nil {
			writeJSON(w, 409, map[string]any{"ok": false, "error": err.Error(), "baseline": b})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "baseline": b})
	})
}
