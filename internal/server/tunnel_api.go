package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// tunnelRoutes are panel only: a custom tunnel command runs on this machine,
// so it is never editable through the remote admin API.
func (s *Server) tunnelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tunnel/reach", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "reach": s.Tunnel.reach.Report()})
	})
	mux.HandleFunc("GET /api/tunnel/hours", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "hours": s.Tunnel.reach.Hours()})
	})
	mux.HandleFunc("GET /api/conns/stats", func(w http.ResponseWriter, r *http.Request) {
		h, _ := strconv.Atoi(r.URL.Query().Get("hours"))
		writeJSON(w, 200, map[string]any{"ok": true, "conns": s.Conns.Report(s.Store, h)})
	})
	mux.HandleFunc("GET /api/tunnel/doctor", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "doctor": s.Tunnel.LastDoctor()})
	})
	mux.HandleFunc("POST /api/tunnel/doctor", func(w http.ResponseWriter, r *http.Request) {
		d := s.Tunnel.RunDoctor(r.Context())
		s.Tunnel.setDoctor(d)
		writeJSON(w, 200, map[string]any{"ok": true, "doctor": d})
	})
	mux.HandleFunc("POST /api/tunnel/provider", func(w http.ResponseWriter, r *http.Request) {
		var in ProviderInput
		json.NewDecoder(r.Body).Decode(&in)
		if err := s.Tunnel.SetProvider(in); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "tunnel", Target: in.Mode, OK: true})
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}

// reachBrief is what the panel needs to warn before a prompt is copied.
func (s *Server) reachBrief() map[string]any {
	rep := s.Tunnel.reach.Report()
	return map[string]any{"last": rep.Last, "down_since": rep.Down, "url": s.PublicURL()}
}
