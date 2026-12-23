package server

import (
	"crypto/hmac"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Rows for agents this hxoad cannot see itself (cloud agents, outside agents
// reporting "working" to the Hub). The Hub forwards the events it already
// handles (named point overview.event.forward) to POST /v1/overview/events,
// signed with the push secret like the heartbeats it receives. No poll on
// either side: a row stays until ovExtTTL without a new event, and today's
// worked time is stretched by the same 5-minute gap rule as local agents.
const (
	ovExtIDPrefix = "ext:"
	ovExtTTL      = 24 * time.Hour
	ovExtMax      = 200
	ovExtBodyMax  = 64 << 10
	ovExtSkew     = 5 * time.Minute
)

// OverviewEvent is one forwarded state change.
type OverviewEvent struct {
	ID        string    `json:"id"` // ext:<source>:<id>
	Label     string    `json:"label"`
	Agent     string    `json:"agent,omitempty"`
	Space     string    `json:"space,omitempty"` // the group it works in; tokens filter on it
	State     string    `json:"state"`           // working | idle | quiet
	Step      string    `json:"step,omitempty"`
	StepTitle string    `json:"step_title,omitempty"`
	Attention int       `json:"attention,omitempty"`
	At        time.Time `json:"at"`
}

// OverviewEvents is the body of POST /v1/overview/events.
type OverviewEvents struct {
	At     time.Time       `json:"at"`
	Events []OverviewEvent `json:"events"`
}

type extEntry struct {
	ev      OverviewEvent
	started time.Time
	segs    []workSeg
}

type ovExt struct {
	mu sync.Mutex
	m  map[string]*extEntry
}

func validExt(e OverviewEvent) bool {
	ok := map[string]bool{"working": true, "idle": true, "quiet": true}
	return strings.HasPrefix(e.ID, ovExtIDPrefix) && len(e.ID) <= 160 && e.Label != "" && len(e.Label) <= 80 && ok[e.State] && !e.At.IsZero()
}

// apply records events; returns how many were taken.
func (x *ovExt) apply(evs []OverviewEvent, now time.Time) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.m == nil {
		x.m = map[string]*extEntry{}
	}
	n := 0
	for _, e := range evs {
		if !validExt(e) || e.At.After(now.Add(ovExtSkew)) {
			continue
		}
		en := x.m[e.ID]
		if en == nil {
			if len(x.m) >= ovExtMax {
				continue
			}
			en = &extEntry{started: e.At}
			x.m[e.ID] = en
		} else if e.At.Before(en.ev.At) {
			continue // late event
		}
		en.ev = e
		if e.State == "working" {
			if k := len(en.segs); k > 0 && !en.segs[k-1].E.Before(e.At.Add(-workGap)) {
				en.segs[k-1].E = e.At
			} else {
				en.segs = append(en.segs, workSeg{e.At, e.At})
			}
		}
		n++
	}
	return n
}

// rows are the forwarded agents still within ovExtTTL; working rows whose last
// event is older than workGap count as idle.
func (x *ovExt) rows(now time.Time) []OverviewRow {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []OverviewRow
	for id, en := range x.m {
		e := en.ev
		if now.Sub(e.At) > ovExtTTL {
			delete(x.m, id)
			continue
		}
		r := OverviewRow{ID: e.ID, Label: e.Label, Agent: e.Agent, Space: e.Space, WS: e.Space, State: e.State, Sessions: 1,
			Step: e.Step, StepTitle: e.StepTitle, Attention: e.Attention, Started: en.started, Last: e.At}
		segs := append([]workSeg(nil), en.segs...)
		if e.State == "working" && now.Sub(e.At) <= workGap {
			r.Running = true
			if k := len(segs); k > 0 {
				segs[k-1].E = now
			}
		} else if e.State == "working" {
			r.State = "idle"
		}
		r.Days = workDays(segs, now, ovDays)
		r.Today = r.Days[0]
		r.Days[0].Segs = nil
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// overviewEvents: POST /v1/overview/events, signed with the push secret.
func (s *Server) overviewEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	cfg := s.Store.Push()
	body, err := io.ReadAll(io.LimitReader(r.Body, ovExtBodyMax+1))
	if err != nil || len(body) > ovExtBodyMax {
		writeJSON(w, 413, map[string]any{"ok": false, "error": "事件太大"})
		return
	}
	if len(cfg.Secret) < 16 || !hmacEqual(r.Header.Get(PushSigHeader), PushSign(cfg.Secret, body)) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "签名不对"})
		return
	}
	var in OverviewEvents
	if json.Unmarshal(body, &in) != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "事件不是 JSON"})
		return
	}
	now := time.Now()
	if d := now.Sub(in.At); d > ovExtSkew || d < -ovExtSkew {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "事件时间偏太多 (重放?)"})
		return
	}
	n := s.ovExt.apply(in.Events, now)
	writeJSON(w, 200, map[string]any{"ok": true, "taken": n})
}

func hmacEqual(a, b string) bool { return hmac.Equal([]byte(a), []byte(b)) }
