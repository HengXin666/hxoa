package server

import (
	"net/http"
	"time"
)

// observeRoutes serves the event log analysis on the local panel only:
// GET /api/observe?since=<duration, default 168h>&session=<id>.
func (s *Server) observeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/observe", func(w http.ResponseWriter, r *http.Request) {
		if s.Events == nil {
			writeJSON(w, 200, map[string]any{"ok": true, "dir": "", "sessions": []Session{}})
			return
		}
		s.Events.Flush()
		since := 7 * 24 * time.Hour
		if d, err := time.ParseDuration(r.URL.Query().Get("since")); err == nil && d > 0 {
			since = d
		}
		sessions := Sessionize(ReadEvents(s.Events.Dir(), time.Now().Add(-since)), SessionGap)
		want := r.URL.Query().Get("session")
		out := make([]Session, 0, len(sessions))
		for _, ss := range sessions {
			if want != "" && ss.ID != want {
				continue
			}
			if want == "" {
				ss.Events = nil
			}
			out = append(out, ss)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "dir": s.Events.Dir(), "sessions": out})
	})
}
