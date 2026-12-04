package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Reach probes the public URL the way an AI client would and keeps how often
// it answered and how fast, per path (cloudflare, ngrok ...), for 30 days.
type Reach struct {
	path    string
	poke    chan struct{}
	mu      sync.Mutex
	buckets []*reachBucket
	recent  []ReachSample
	lastOK  map[string]bool
	unsaved int
}

type ReachSample struct {
	At     time.Time `json:"at"`
	Via    string    `json:"via"`
	OK     bool      `json:"ok"`
	MS     int64     `json:"ms"`
	Detail string    `json:"detail,omitempty"`
}

// latBounds are the upper edges in ms of the latency histogram; one more bin holds the rest.
var latBounds = []int64{100, 200, 300, 500, 800, 1200, 2000, 3000, 5000, 8000}

// reachBucket is one hour of probes over one path.
type reachBucket struct {
	Hour  int64  `json:"h"`
	Via   string `json:"v"`
	N     int    `json:"n"`
	OK    int    `json:"ok"`
	Drops int    `json:"d"` // answered before, failed now
	SumMS int64  `json:"s"`
	Hist  []int  `json:"l"`
}

const (
	reachKeep   = 30 * 24 // hours of buckets kept
	reachRecent = 180     // samples kept for the timeline
	reachEvery  = time.Minute
)

func newReach(dir string) *Reach {
	r := &Reach{path: filepath.Join(dir, "reach.json"), poke: make(chan struct{}, 1), lastOK: map[string]bool{}}
	var f struct {
		Buckets []*reachBucket `json:"buckets"`
		Recent  []ReachSample  `json:"recent"`
	}
	if b, err := os.ReadFile(r.path); err == nil && json.Unmarshal(b, &f) == nil {
		r.buckets, r.recent = f.Buckets, f.Recent
		for _, s := range r.recent {
			r.lastOK[s.Via] = s.OK
		}
	}
	return r
}

// Soon asks the monitor for a probe shortly, e.g. after the tunnel changed.
func (r *Reach) Soon() {
	select {
	case r.poke <- struct{}{}:
	default:
	}
}

// Record adds one probe result of path via.
func (r *Reach) Record(via string, s CheckStep) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	smp := ReachSample{At: now, Via: via, OK: s.OK, MS: s.MS}
	if !s.OK {
		smp.Detail = s.Detail
	}
	r.recent = append(r.recent, smp)
	if len(r.recent) > reachRecent {
		r.recent = r.recent[len(r.recent)-reachRecent:]
	}
	h := now.Unix() / 3600
	var b *reachBucket
	for i := len(r.buckets) - 1; i >= 0 && r.buckets[i].Hour == h; i-- {
		if r.buckets[i].Via == via {
			b = r.buckets[i]
		}
	}
	if b == nil {
		b = &reachBucket{Hour: h, Via: via, Hist: make([]int, len(latBounds)+1)}
		r.buckets = append(r.buckets, b)
		for len(r.buckets) > 0 && r.buckets[0].Hour <= h-reachKeep {
			r.buckets = r.buckets[1:]
		}
	}
	b.N++
	if s.OK {
		b.OK++
		b.SumMS += s.MS
		b.Hist[latBin(s.MS)]++
	} else if prev, seen := r.lastOK[via]; prev || !seen {
		b.Drops++
	}
	r.lastOK[via] = s.OK
	r.unsaved++
	if r.unsaved >= 10 || !s.OK {
		r.saveLocked()
	}
}

func latBin(ms int64) int {
	for i, ub := range latBounds {
		if ms <= ub {
			return i
		}
	}
	return len(latBounds)
}

func (r *Reach) saveLocked() {
	r.unsaved = 0
	b, err := json.Marshal(map[string]any{"buckets": r.buckets, "recent": r.recent})
	if err != nil {
		return
	}
	tmp := r.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, r.path)
	}
}

// Last is the newest probe, or nil before the first one.
func (r *Reach) Last() *ReachSample {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.recent) == 0 {
		return nil
	}
	s := r.recent[len(r.recent)-1]
	return &s
}

// Monitor probes the public URL every minute, and soon after the tunnel changes.
func (m *TunnelManager) Monitor() {
	t := time.NewTicker(reachEvery)
	defer t.Stop()
	last, healed := time.Time{}, time.Time{}
	fails := 0
	for {
		select {
		case <-t.C:
		case <-m.reach.poke:
			time.Sleep(8 * time.Second) // let a restarted tunnel register first
		}
		if time.Since(last) < 5*time.Second {
			continue
		}
		u := m.URL()
		if u == "" {
			continue
		}
		last = time.Now()
		s := m.probePublic(context.Background(), u)
		m.reach.Record(m.via(), s)
		if fails = fails + 1; s.OK {
			fails = 0
		}
		if fails >= 3 && time.Since(healed) > 10*time.Minute {
			healed = time.Now()
			m.heal()
		}
	}
}
