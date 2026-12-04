package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// ConnStats keeps, per connection token and hour, how its requests went: what
// the server saw (count, errors, clients that hung up, time spent here) and
// what the client reported on its next request (round trip minus server
// time, requests that never got an answer). Kept for 7 days in conn.json.
type ConnStats struct {
	path  string
	mu    sync.Mutex
	conns map[string]*connSeries
	saved time.Time
	dirty bool
}

type connSeries struct {
	ID       string        `json:"id"`
	Label    string        `json:"label"`
	WS       string        `json:"ws"`
	Client   string        `json:"client,omitempty"` // User-Agent of the newest request
	LastFail string        `json:"last_fail,omitempty"`
	FailAt   time.Time     `json:"fail_at,omitzero"`
	Buckets  []*connBucket `json:"buckets"`
}

type connBucket struct {
	Hour   int64 `json:"h"`
	N      int   `json:"n"`
	Err    int   `json:"e"`  // answered with a 5xx
	Abort  int   `json:"a"`  // client hung up before the answer
	Fail   int   `json:"f"`  // client got no answer at all (reported later)
	SrvN   int   `json:"sn"` // requests timed for server latency (no exec, job, tar)
	SrvSum int64 `json:"ss"`
	Srv    []int `json:"sl"`
	NetN   int   `json:"nn"` // client round trips reported
	NetSum int64 `json:"ns"`
	Net    []int `json:"nl"`
}

const connKeep = 7 * 24

func NewConnStats(dir string) *ConnStats {
	c := &ConnStats{path: filepath.Join(dir, "conn.json"), conns: map[string]*connSeries{}, saved: time.Now()}
	if b, err := os.ReadFile(c.path); err == nil {
		json.Unmarshal(b, &c.conns)
	}
	return c
}

// untimed ops run user commands or stream archives; their duration says nothing about the link.
var untimed = map[string]bool{"exec": true, "job": true, "tar": true}

// NetReport is what a client sends about its previous request in proto.NetHeader.
type NetReport struct {
	RTT  int64  // ms the previous answer spent outside hxoad (network and tunnel); -1 unknown
	Fail int    // requests since then that got no answer
	Why  string // kind of the newest failure: timeout, reset, dns, edge502 ...
}

// parseNet reads "rtt=123;fail=2;why=timeout"; anything malformed is ignored.
func parseNet(h string) NetReport {
	r := NetReport{RTT: -1}
	for _, kv := range strings.Split(h, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(kv), "=")
		switch k {
		case "rtt":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 && n < 600000 {
				r.RTT = n
			}
		case "fail":
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 10000 {
				r.Fail = n
			}
		case "why":
			if len(v) <= 40 {
				r.Why = v
			}
		}
	}
	return r
}

// Record adds one finished request of token tok.
func (c *ConnStats) Record(tok *Token, ws *Workspace, op, ua string, took time.Duration, status int, aborted bool, net NetReport) {
	if c == nil || tok == nil {
		return
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.conns[tok.ID]
	if s == nil {
		s = &connSeries{ID: tok.ID}
		c.conns[tok.ID] = s
	}
	s.Label, s.Client = tok.Label, ua
	if ws != nil {
		s.WS = ws.Name
	}
	b := s.bucket(now.Unix() / 3600)
	b.N++
	switch {
	case aborted:
		b.Abort++
	case status >= 500: // 4xx (not found, conflict) is the API working, not the link failing
		b.Err++
	}
	if !untimed[op] && !aborted {
		ms := took.Milliseconds()
		b.SrvN, b.SrvSum = b.SrvN+1, b.SrvSum+ms
		b.Srv[latBin(ms)]++
	}
	if net.RTT >= 0 {
		b.NetN, b.NetSum = b.NetN+1, b.NetSum+net.RTT
		b.Net[latBin(net.RTT)]++
	}
	if net.Fail > 0 {
		b.Fail += net.Fail
		s.LastFail, s.FailAt = net.Why, now
	}
	c.dirty = true
	if now.Sub(c.saved) > time.Minute || net.Fail > 0 {
		c.saveLocked()
	}
}

func (s *connSeries) bucket(h int64) *connBucket {
	if n := len(s.Buckets); n > 0 && s.Buckets[n-1].Hour == h {
		return s.Buckets[n-1]
	}
	b := &connBucket{Hour: h, Srv: make([]int, len(latBounds)+1), Net: make([]int, len(latBounds)+1)}
	s.Buckets = append(s.Buckets, b)
	for len(s.Buckets) > 0 && s.Buckets[0].Hour <= h-connKeep {
		s.Buckets = s.Buckets[1:]
	}
	return b
}

func (c *ConnStats) saveLocked() {
	c.saved, c.dirty = time.Now(), false
	b, err := json.Marshal(c.conns)
	if err != nil {
		return
	}
	tmp := c.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, c.path)
	}
}

// Flush writes pending counts, e.g. before exit.
func (c *ConnStats) Flush() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dirty {
		c.saveLocked()
	}
}

// tookWriter stamps how long hxoad spent on a request into proto.TookHeader,
// so the client can tell network time from server time.
type tookWriter struct {
	http.ResponseWriter
	start  time.Time
	status int
}

func (w *tookWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
		w.Header().Set(proto.TookHeader, strconv.FormatInt(time.Since(w.start).Milliseconds(), 10))
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *tookWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	return w.ResponseWriter.Write(b)
}

func (w *tookWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *tookWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
