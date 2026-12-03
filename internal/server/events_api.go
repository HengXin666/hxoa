package server

import (
	"net/http"
	"time"
)

// observeRoutes serves the event log analysis on the local panel only:
// GET /api/observe?since=<duration, default 168h>&session=<id>&all=1.
// Events before the display baseline are left out unless all=1.
func (s *Server) observeRoutes(mux *http.ServeMux) {
	s.baselineRoutes(mux)
	mux.HandleFunc("GET /api/observe", func(w http.ResponseWriter, r *http.Request) {
		if s.Events == nil {
			writeJSON(w, 200, map[string]any{"ok": true, "dir": "", "sessions": []Session{}, "baseline": s.Store.Baseline()})
			return
		}
		s.Events.Flush()
		sessions := Sessionize(ReadEvents(s.Events.Dir(), s.observeSince(r, 7*24*time.Hour)), SessionGap)
		want := r.URL.Query().Get("session")
		out := make([]Session, 0, len(sessions))
		for _, ss := range sessions {
			if want != "" && ss.ID != want {
				continue
			}
			if want == "" {
				ss.Events = nil
			}
			ss.Active = time.Since(ss.End) < s.Store.OnlineFor
			if t, w := s.Store.TokenByID(ss.Tok); t != nil && w != nil {
				ss.Pstack = s.pstackLevel(w, t)
			}
			out = append(out, ss)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "dir": s.Events.Dir(), "sessions": out, "baseline": s.Store.Baseline()})
	})
}
