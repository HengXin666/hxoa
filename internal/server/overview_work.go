package server

import (
	"sort"
	"sync"
	"time"
)

// Work time for the bot overview (HX-AIOA #1115): when each agent was busy.
//
// One agent is a token plus its sub-agent; its parallel login sessions are the
// same agent, so overlapping work counts once (09:00-09:30 and 09:20-09:40 is
// 40 minutes). Ops less than workGap apart are one stretch; a lone op counts
// workTail. Waiting for input or approval makes no ops, so it is not counted.

const (
	workGap     = 5 * time.Minute
	workTail    = time.Minute
	workKeep    = 30 * 24 * time.Hour
	workSegsMax = 1800
)

// overviewTZ is Beijing time, fixed so the binary needs no tzdata.
var overviewTZ = time.FixedZone("UTC+8", 8*3600)

type workSeg struct{ S, E time.Time }

type workKey struct{ tok, agent string }

type workLog struct {
	mu sync.Mutex
	m  map[workKey][]workSeg // sorted, disjoint, gaps > workGap
}

func (l *workLog) point(k workKey, at time.Time) { l.span(k, at, at.Add(workTail)) }

// span merges [s, e] into the agent's stretches.
func (l *workLog) span(k workKey, s, e time.Time) {
	if e.Before(s) {
		s, e = e, s
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[workKey][]workSeg{}
	}
	segs := append(l.m[k], workSeg{s, e})
	sort.Slice(segs, func(i, j int) bool { return segs[i].S.Before(segs[j].S) })
	out := segs[:0:0]
	for _, x := range segs {
		if n := len(out); n > 0 && !x.S.After(out[n-1].E.Add(workGap)) {
			if x.E.After(out[n-1].E) {
				out[n-1].E = x.E
			}
			continue
		}
		out = append(out, x)
	}
	cut := e.Add(-workKeep)
	if latest := out[len(out)-1].E; latest.After(e) {
		cut = latest.Add(-workKeep)
	}
	i := 0
	for i < len(out) && out[i].E.Before(cut) {
		i++
	}
	out = out[i:]
	if len(out) > workSegsMax {
		out = out[len(out)-workSegsMax:]
	}
	l.m[k] = out
}

func (l *workLog) segs(k workKey) []workSeg {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]workSeg(nil), l.m[k]...)
}

// workDay is one day (UTC+8) of an agent's work.
type workDay struct {
	Day  string      `json:"day"` // 2006-01-02, UTC+8
	MS   int64       `json:"ms"`
	Segs [][2]string `json:"segs,omitempty"` // RFC3339 start, end; today and yesterday only
}

// dayStart is the UTC+8 midnight at or before t.
func dayStart(t time.Time) time.Time {
	y, m, d := t.In(overviewTZ).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, overviewTZ)
}

// segDays is how many days, newest first, carry stretches for the time bar.
const segDays = 2

// workDays splits stretches by UTC+8 day, newest first, up to days days; a
// stretch still open (running) is extended to now by the caller. Today and
// yesterday keep their stretches (segDays) for the time bar, whose "last 3h /
// 6h" view crosses UTC+8 midnight.
func workDays(segs []workSeg, now time.Time, days int) []workDay {
	today := dayStart(now)
	out := make([]workDay, days)
	for i := range out {
		out[i].Day = today.AddDate(0, 0, -i).Format("2006-01-02")
	}
	for _, x := range segs {
		if x.E.After(now) {
			x.E = now
		}
		for s := x.S; s.Before(x.E); {
			d0 := dayStart(s)
			d1 := d0.AddDate(0, 0, 1)
			e := x.E
			if e.After(d1) {
				e = d1
			}
			idx := int(today.Sub(d0).Round(time.Hour) / (24 * time.Hour))
			if idx >= 0 && idx < days {
				out[idx].MS += e.Sub(s).Milliseconds()
				if idx < segDays {
					out[idx].Segs = append(out[idx].Segs, [2]string{s.UTC().Format(time.RFC3339), e.UTC().Format(time.RFC3339)})
				}
			}
			s = e
		}
	}
	return out
}
