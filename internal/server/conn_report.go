package server

import (
	"sort"
	"time"
)

// ConnHour is one hour of one connection, for the trend chart.
type ConnHour struct {
	At     time.Time `json:"at"`
	N      int       `json:"n"`
	Bad    int       `json:"bad"` // 5xx + abort + fail
	NetAvg int64     `json:"net_avg"`
	NetP95 int64     `json:"net_p95"`
}

// ConnView sums one connection over the asked window.
type ConnView struct {
	ID       string     `json:"id"`
	Label    string     `json:"label"`
	WS       string     `json:"ws"`
	Client   string     `json:"client,omitempty"`
	Online   bool       `json:"online"`
	Gone     bool       `json:"gone,omitempty"` // token deleted since
	N        int        `json:"n"`
	Err      int        `json:"err"`
	Abort    int        `json:"abort"`
	Fail     int        `json:"fail"`
	OKRate   float64    `json:"ok_rate"` // answered fine / (requests + unanswered), -1 without data
	SrvP50   int64      `json:"srv_p50"`
	SrvP95   int64      `json:"srv_p95"`
	NetN     int        `json:"net_n"` // 0: the client does not report round trips (older hxoa)
	NetAvg   int64      `json:"net_avg"`
	NetP50   int64      `json:"net_p50"`
	NetP95   int64      `json:"net_p95"`
	LastFail string     `json:"last_fail,omitempty"`
	FailAt   *time.Time `json:"fail_at,omitempty"`
	Hours    []ConnHour `json:"hours"`
}

// Report sums the last hours (1..168) per connection, busiest first.
func (c *ConnStats) Report(store *Store, hours int) []ConnView {
	if hours < 1 || hours > connKeep {
		hours = 24
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now().Unix() / 3600
	out := []ConnView{}
	for _, s := range c.conns {
		v := ConnView{ID: s.ID, Label: s.Label, WS: s.WS, Client: s.Client, OKRate: -1, Hours: []ConnHour{}}
		if t, _ := store.TokenByID(s.ID); t == nil {
			v.Gone = true
		} else {
			v.Online = store.Online(t)
		}
		sum := &connBucket{Srv: make([]int, len(latBounds)+1), Net: make([]int, len(latBounds)+1)}
		for _, b := range s.Buckets {
			if b.Hour <= now-int64(hours) {
				continue
			}
			sum.add(b)
			h := ConnHour{At: time.Unix(b.Hour*3600, 0), N: b.N, Bad: b.Err + b.Abort + b.Fail}
			if b.NetN > 0 {
				h.NetAvg, h.NetP95 = b.NetSum/int64(b.NetN), histPct(b.Net, b.NetN, 0.95)
			}
			v.Hours = append(v.Hours, h)
		}
		if sum.N+sum.Fail == 0 {
			continue
		}
		v.N, v.Err, v.Abort, v.Fail = sum.N, sum.Err, sum.Abort, sum.Fail
		v.OKRate = float64(sum.N-sum.Err-sum.Abort) / float64(sum.N+sum.Fail)
		if sum.SrvN > 0 {
			v.SrvP50, v.SrvP95 = histPct(sum.Srv, sum.SrvN, 0.5), histPct(sum.Srv, sum.SrvN, 0.95)
		}
		if sum.NetN > 0 {
			v.NetN, v.NetAvg = sum.NetN, sum.NetSum/int64(sum.NetN)
			v.NetP50, v.NetP95 = histPct(sum.Net, sum.NetN, 0.5), histPct(sum.Net, sum.NetN, 0.95)
		}
		if !s.FailAt.IsZero() && s.FailAt.Unix()/3600 > now-int64(hours) {
			at := s.FailAt
			v.LastFail, v.FailAt = s.LastFail, &at
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		return out[i].N > out[j].N
	})
	return out
}

func (a *connBucket) add(b *connBucket) {
	a.N, a.Err, a.Abort, a.Fail = a.N+b.N, a.Err+b.Err, a.Abort+b.Abort, a.Fail+b.Fail
	a.SrvN, a.SrvSum, a.NetN, a.NetSum = a.SrvN+b.SrvN, a.SrvSum+b.SrvSum, a.NetN+b.NetN, a.NetSum+b.NetSum
	for i := range a.Srv {
		if i < len(b.Srv) {
			a.Srv[i] += b.Srv[i]
		}
		if i < len(b.Net) {
			a.Net[i] += b.Net[i]
		}
	}
}

// ReachHour is one hour of probes over one path, for the trend chart.
type ReachHour struct {
	At    time.Time `json:"at"`
	Via   string    `json:"via"`
	N     int       `json:"n"`
	OK    int       `json:"ok"`
	AvgMS int64     `json:"avg_ms"`
	P95MS int64     `json:"p95_ms"`
}

// Hours lists every stored hour bucket, oldest first.
func (r *Reach) Hours() []ReachHour {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ReachHour, 0, len(r.buckets))
	for _, b := range r.buckets {
		h := ReachHour{At: time.Unix(b.Hour*3600, 0), Via: b.Via, N: b.N, OK: b.OK}
		if b.OK > 0 {
			h.AvgMS, h.P95MS = b.SumMS/int64(b.OK), histPct(b.Hist, b.OK, 0.95)
		}
		out = append(out, h)
	}
	return out
}
