package server

import (
	"sort"
	"time"
)

// ReachWindow sums the probes of one path over one time window.
type ReachWindow struct {
	N     int     `json:"n"`
	OK    int     `json:"ok"`
	Avail float64 `json:"avail"` // 0..1, -1 without probes
	AvgMS int64   `json:"avg_ms"`
	P50MS int64   `json:"p50_ms"`
	P95MS int64   `json:"p95_ms"`
	Drops int     `json:"drops"`
}

type ReachPath struct {
	Via     string                 `json:"via"`
	Windows map[string]ReachWindow `json:"windows"` // 1h, 24h, 7d, 30d
	LastAt  time.Time              `json:"last_at"`
}

type ReachReport struct {
	Last   *ReachSample  `json:"last,omitempty"`
	Down   *time.Time    `json:"down_since,omitempty"` // first failure of the current failing streak
	Recent []ReachSample `json:"recent"`
	Paths  []ReachPath   `json:"paths"`
	Every  int           `json:"every_s"`
}

var reachWindows = []struct {
	key   string
	hours int64
}{{"1h", 1}, {"24h", 24}, {"7d", 24 * 7}, {"30d", 24 * 30}}

// Report sums the stored probes for the panel.
func (r *Reach) Report() ReachReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := ReachReport{Recent: append([]ReachSample{}, r.recent...), Paths: []ReachPath{}, Every: int(reachEvery.Seconds())}
	if n := len(r.recent); n > 0 {
		last := r.recent[n-1]
		out.Last = &last
		for i := n - 1; i >= 0 && !r.recent[i].OK && r.recent[i].Via == last.Via; i-- {
			at := r.recent[i].At
			out.Down = &at
		}
	}
	now := time.Now().Unix() / 3600
	byVia := map[string]*ReachPath{}
	order := []string{}
	for _, w := range reachWindows {
		agg := map[string]*reachBucket{}
		for _, b := range r.buckets {
			if b.Hour <= now-w.hours {
				continue
			}
			a := agg[b.Via]
			if a == nil {
				a = &reachBucket{Via: b.Via, Hist: make([]int, len(latBounds)+1)}
				agg[b.Via] = a
			}
			a.N, a.OK, a.Drops, a.SumMS = a.N+b.N, a.OK+b.OK, a.Drops+b.Drops, a.SumMS+b.SumMS
			for i := range b.Hist {
				if i < len(a.Hist) {
					a.Hist[i] += b.Hist[i]
				}
			}
		}
		for via, a := range agg {
			p := byVia[via]
			if p == nil {
				p = &ReachPath{Via: via, Windows: map[string]ReachWindow{}}
				byVia[via] = p
				order = append(order, via)
			}
			p.Windows[w.key] = summarize(a)
		}
	}
	for _, s := range r.recent {
		if p := byVia[s.Via]; p != nil && s.At.After(p.LastAt) {
			p.LastAt = s.At
		}
	}
	for _, via := range order {
		out.Paths = append(out.Paths, *byVia[via])
	}
	sort.SliceStable(out.Paths, func(i, j int) bool { return out.Paths[i].LastAt.After(out.Paths[j].LastAt) })
	return out
}

func summarize(a *reachBucket) ReachWindow {
	w := ReachWindow{N: a.N, OK: a.OK, Drops: a.Drops, Avail: -1}
	if a.N > 0 {
		w.Avail = float64(a.OK) / float64(a.N)
	}
	if a.OK > 0 {
		w.AvgMS = a.SumMS / int64(a.OK)
		w.P50MS = histPct(a.Hist, a.OK, 0.5)
		w.P95MS = histPct(a.Hist, a.OK, 0.95)
	}
	return w
}

// histPct is the upper edge of the bin holding the q-th quantile.
func histPct(h []int, n int, q float64) int64 {
	want := int(float64(n)*q + 0.999)
	seen := 0
	for i, c := range h {
		seen += c
		if seen >= want {
			if i < len(latBounds) {
				return latBounds[i]
			}
			return latBounds[len(latBounds)-1] * 2
		}
	}
	return 0
}
