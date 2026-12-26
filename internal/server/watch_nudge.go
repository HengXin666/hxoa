package server

import (
	"crypto/hmac"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Nudge (HX-AIOA #1882): for a turn hxoad already watches, the AIOA Worker
// forwards the gateway's own non-final callback here instead of into its
// Durable Object. hxoad checks it is signed with the hook secret the watch
// holds (BotArk's scheme, ±5 minutes, each delivery once), then polls that
// watch right away; a change is called back exactly as a scheduled poll
// would. No timer is added and the 10 s rhythm is unchanged. The route is
// public (no admin token): the signature is the credential, and a nudge
// can only make hxoad poll a watch it already has.

const (
	nudgePath     = "/v1/aioa/watch/nudge"
	nudgeSkew     = 5 * time.Minute
	nudgeBodyMax  = 256 << 10
	nudgeSeenKeep = 2048
)

type nudgeStats struct {
	OK      int `json:"ok"`
	Dup     int `json:"dup"`
	Denied  int `json:"denied"`
	Missing int `json:"missing"`
}

type nudgeState struct {
	mu    sync.Mutex
	seen  map[string]bool
	order []string
	stats nudgeStats
}

// claim records a delivery; false when it was seen already.
func (n *nudgeState) claim(key string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.seen == nil {
		n.seen = map[string]bool{}
	}
	if n.seen[key] {
		n.stats.Dup++
		return false
	}
	n.seen[key] = true
	n.order = append(n.order, key)
	if len(n.order) > nudgeSeenKeep {
		delete(n.seen, n.order[0])
		n.order = n.order[1:]
	}
	return true
}

func (n *nudgeState) count(f func(s *nudgeStats)) {
	n.mu.Lock()
	f(&n.stats)
	n.mu.Unlock()
}

func (n *nudgeState) snapshot() nudgeStats {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.stats
}

// nudgeSigOK accepts a comma separated list, each with or without sha256=,
// like AIOA's own check of the gateway's callbacks.
func nudgeSigOK(header, secret, ts string, raw []byte) bool {
	want := WatchSign(secret, ts, raw)[len("sha256="):]
	for _, v := range strings.Split(header, ",") {
		v = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(v), "sha256="))
		if v != "" && hmac.Equal([]byte(v), []byte(want)) {
			return true
		}
	}
	return false
}

// nudge polls the watch now; a poll already running catches the same
// change, so it only asks the next tick to poll again.
func (w *turnWatch) nudge(id string, now time.Time) {
	w.mu.Lock()
	e := w.m[id]
	if e == nil {
		w.mu.Unlock()
		return
	}
	if e.busy {
		e.nextPoll = time.Time{}
		w.mu.Unlock()
		return
	}
	e.busy = true
	e.nextPoll = now.Add(time.Duration(e.Spec.Every) * w.unit)
	w.mu.Unlock()
	w.step(e, now)
}

// nudgeVerify returns the watch id to poll, or the status to answer.
func (s *Server) nudgeVerify(r *http.Request, raw []byte, now time.Time) (string, int) {
	id := r.URL.Query().Get("watch")
	gw := r.URL.Query().Get("gw")
	if id == "" || gw == "" || !strings.HasPrefix(id, gw+":") {
		return "", 400
	}
	s.turns.mu.Lock()
	e := s.turns.m[id]
	var hook WatchHook
	if e != nil {
		hook = e.Spec.Hook
	}
	s.turns.mu.Unlock()
	if e == nil {
		return "", 404
	}
	ts := r.Header.Get("X-Webhook-Timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || now.Sub(time.Unix(sec, 0)).Abs() > nudgeSkew {
		return "", 401
	}
	if hook.ID != "" && !hmac.Equal([]byte(r.Header.Get("X-Webhook-Id")), []byte(hook.ID)) {
		return "", 401
	}
	if !nudgeSigOK(r.Header.Get("X-Webhook-Signature"), hook.Secret, ts, raw) {
		return "", 401
	}
	return id, 0
}

func (s *Server) watchNudgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+nudgePath, func(w http.ResponseWriter, r *http.Request) {
		s.startWatch()
		raw, err := io.ReadAll(io.LimitReader(r.Body, nudgeBodyMax+1))
		if err != nil || len(raw) > nudgeBodyMax {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "body 太大或读不出"})
			return
		}
		now := time.Now()
		id, status := s.nudgeVerify(r, raw, now)
		switch status {
		case 0:
		case 404:
			s.nudges.count(func(n *nudgeStats) { n.Missing++ })
			writeJSON(w, 404, map[string]any{"ok": false, "error": "没在盯这一回合"})
			return
		case 401:
			s.nudges.count(func(n *nudgeStats) { n.Denied++ })
			writeJSON(w, 401, map[string]any{"ok": false, "error": "签名不对或时间戳过期"})
			return
		default:
			writeJSON(w, status, map[string]any{"ok": false, "error": "要带 gw 与 watch"})
			return
		}
		delivery := r.Header.Get("X-Webhook-Delivery")
		if delivery == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "缺少 X-Webhook-Delivery"})
			return
		}
		if !s.nudges.claim(id + "\n" + delivery) {
			writeJSON(w, 200, map[string]any{"ok": true, "duplicate": true})
			return
		}
		s.nudges.count(func(n *nudgeStats) { n.OK++ })
		go s.turns.nudge(id, now)
		writeJSON(w, 202, map[string]any{"ok": true})
	})
}
