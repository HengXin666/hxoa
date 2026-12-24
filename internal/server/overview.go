package server

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Bot overview (HX-AIOA #1115): GET /v1/overview is a snapshot, GET
// /v1/overview/stream (Server-Sent Events) sends one snapshot then only the
// rows that changed. Browsers read it straight from this host, so opening or
// leaving the overview open costs the Hub (Cloudflare) nothing.
//
// Auth is a read-only token the Hub signs with Ed25519 and hands to a device:
// "hxov1.<base64url claims>.<base64url signature>". This host verifies it
// offline with the public key the Hub registered with push, and shows only the
// workspaces the claims name. Admin and workspace tokens are never accepted.

const (
	ovTokPrefix    = "hxov1."
	ovMaxLife      = 25 * time.Hour // the Hub issues 24h; one hour of slack
	ovSkew         = 2 * time.Minute
	ovDays         = 30
	ovTick         = time.Second
	ovPing         = 25 * time.Second // Cloudflare drops idle streams at 100s
	ovRateN        = 60               // snapshot reads per token per minute
	ovStreamsMax   = 4                // open streams per token
	ovDefaultOrign = "https://aioa.woa.qzz.io"
)

// OverviewClaims is what an overview token grants.
type OverviewClaims struct {
	V    int    `json:"v"`
	Acct string `json:"acct"`
	// Spaces are the hxoa workspace names the holder may see; "*" is all.
	Spaces []string `json:"spaces"`
	// Grps are the AIOA groups the holder may see (Hub-forwarded rows, P3).
	Grps []string `json:"grps,omitempty"`
	// Hosts are the hosts (as in the Host header) the token is good for.
	Hosts []string `json:"hosts"`
	// Audit are the push connection ids whose token events the holder may
	// read (/v1/overview/audit); only the owner's own token carries it.
	Audit []string `json:"audit,omitempty"`
	Iat   int64    `json:"iat"`
	Exp   int64    `json:"exp"`
	Jti   string   `json:"jti"`
}

func (c OverviewClaims) sees(space string) bool {
	return slices.Contains(c.Spaces, "*") || (space != "" && slices.Contains(c.Spaces, space))
}

func parseOverviewKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	}
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("总览公钥要是 base64 的 32 字节 Ed25519 公钥")
	}
	return ed25519.PublicKey(b), nil
}

// SignOverviewToken builds a token; the Hub does the same in TypeScript, this
// one is for tests and the hxoa CLI.
func SignOverviewToken(priv ed25519.PrivateKey, c OverviewClaims) string {
	body, _ := json.Marshal(c)
	head := ovTokPrefix + base64.RawURLEncoding.EncodeToString(body)
	return head + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(head)))
}

var (
	errOvNoKey   = errors.New("这台 hxoad 还没登记总览公钥 (Hub 推送登记时带上)")
	errOvBad     = errors.New("总览令牌无效")
	errOvExpired = errors.New("总览令牌已过期")
	errOvRevoked = errors.New("总览令牌已吊销")
	errOvHost    = errors.New("总览令牌不能用于这台主机")
)

// verifyOverviewToken checks signature, lifetime, revocation and host.
func verifyOverviewToken(cfg PushConfig, tok, host string, now time.Time) (OverviewClaims, error) {
	var c OverviewClaims
	if cfg.OverviewKey == "" {
		return c, errOvNoKey
	}
	pub, err := parseOverviewKey(cfg.OverviewKey)
	if err != nil {
		return c, errOvNoKey
	}
	if !strings.HasPrefix(tok, ovTokPrefix) {
		return c, errOvBad
	}
	i := strings.LastIndexByte(tok, '.')
	if i <= len(ovTokPrefix) {
		return c, errOvBad
	}
	sig, err := base64.RawURLEncoding.DecodeString(tok[i+1:])
	if err != nil || !ed25519.Verify(pub, []byte(tok[:i]), sig) {
		return c, errOvBad
	}
	body, err := base64.RawURLEncoding.DecodeString(tok[len(ovTokPrefix):i])
	if err != nil || json.Unmarshal(body, &c) != nil || c.V != 1 || c.Jti == "" {
		return c, errOvBad
	}
	exp, iat := time.Unix(c.Exp, 0), time.Unix(c.Iat, 0)
	if exp.Sub(iat) > ovMaxLife || iat.After(now.Add(ovSkew)) {
		return c, errOvBad
	}
	if !now.Before(exp.Add(ovSkew)) {
		return c, errOvExpired
	}
	if slices.Contains(cfg.OverviewRevoked, c.Jti) {
		return c, errOvRevoked
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if !slices.ContainsFunc(c.Hosts, func(x string) bool { return strings.EqualFold(x, h) }) {
		return c, errOvHost
	}
	return c, nil
}

// OverviewRow is one agent: what it is doing and how long it worked.
type OverviewRow struct {
	ID       string `json:"id"` // tok:agent
	Label    string `json:"label"`
	Agent    string `json:"agent,omitempty"`
	Space    string `json:"space,omitempty"`
	WS       string `json:"ws"`
	Client   string `json:"client,omitempty"`
	Branch   string `json:"branch,omitempty"`
	State    string `json:"state"` // working | idle | quiet
	Sessions int    `json:"sessions"`
	// Step is "n/m" and StepTitle the step in progress, as in the heartbeat (#879)
	Step      string      `json:"step,omitempty"`
	StepTitle string      `json:"step_title,omitempty"`
	Attention int         `json:"attention"`
	Current   *ActCurrent `json:"current,omitempty"`
	Fate      string      `json:"fate,omitempty"`
	Started   time.Time   `json:"started"`
	Last      time.Time   `json:"last"`
	// Running is true while a command runs; the client keeps today's last
	// stretch growing until the next frame
	Running bool      `json:"running"`
	Today   workDay   `json:"today"`
	Days    []workDay `json:"days"` // newest first, today included, ovDays long
}

// Overview is the snapshot.
type Overview struct {
	Now  time.Time     `json:"now"`
	Host string        `json:"host"`
	Seq  int64         `json:"seq"`
	Rows []OverviewRow `json:"rows"`
	// Incomplete is true when stretches older than the event log are missing
	Note string `json:"note,omitempty"`
}

// overviewRows builds one row per agent (sessions merged), newest first.
func (s *Server) overviewRows(now time.Time) []OverviewRow {
	act := s.activity.snapshot(now)
	s.activity.mu.Lock()
	running := map[workKey]bool{}
	for k, e := range s.activity.m {
		if len(e.running) > 0 {
			running[workKey{k.tok, k.agent}] = true
		}
	}
	s.activity.mu.Unlock()
	byKey := map[workKey]*OverviewRow{}
	var keys []workKey
	for _, g := range act.Agents {
		if !g.Fate.shown() {
			continue
		}
		k := workKey{g.Tok, g.Agent}
		r := byKey[k]
		if r == nil {
			r = &OverviewRow{ID: g.Tok + ":" + g.Agent, Label: g.Label, Agent: g.Agent, Started: g.Started}
			byKey[k] = r
			keys = append(keys, k)
		}
		r.Sessions++
		if g.Started.Before(r.Started) {
			r.Started = g.Started
		}
		r.Attention += len(g.Attention)
		if rank(actState(r.State)) < rank(g.State) {
			r.State = string(g.State)
		}
		if g.Last.After(r.Last) || r.WS == "" {
			r.Last, r.Space, r.WS, r.Client, r.Branch, r.Current = g.Last, g.Space, g.WS, g.Client, g.Branch, g.Current
			r.Step, r.StepTitle = "", ""
			if g.Plan != nil && len(g.Plan.Steps) > 0 {
				r.Step = itoa(g.Plan.Done) + "/" + itoa(len(g.Plan.Steps))
				if g.Plan.Done < len(g.Plan.Steps) {
					r.StepTitle = g.Plan.Steps[g.Plan.Done]
				}
			}
			if g.Fate != nil {
				r.Fate = string(g.Fate.Status)
			}
		}
	}
	out := make([]OverviewRow, 0, len(keys))
	out = append(out, s.ovExt.rows(now)...)
	for _, k := range keys {
		r := byKey[k]
		segs := s.activity.work.segs(k)
		if running[k] {
			r.Running = true
			if n := len(segs); n > 0 && !segs[n-1].E.Before(now.Add(-workGap)) {
				segs[n-1].E = now
			} else {
				segs = append(segs, workSeg{now, now})
			}
		}
		r.Days = workDays(segs, now, ovDays)
		r.Today = r.Days[0]
		r.Days[0].Segs = nil
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Last.Equal(out[j].Last) {
			return out[i].Last.After(out[j].Last)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func rank(s actState) int {
	switch s {
	case stateWorking:
		return 3
	case stateIdle:
		return 2
	case stateQuiet:
		return 1
	}
	return 0
}

func filterRows(rows []OverviewRow, c OverviewClaims) []OverviewRow {
	out := make([]OverviewRow, 0, len(rows))
	for _, r := range rows {
		if c.sees(r.Space) {
			out = append(out, r)
		}
	}
	return out
}

// ovHub computes rows once a second while streams are open and fans out.
type ovHub struct {
	mu      sync.Mutex
	seq     int64
	subs    map[chan ovFrame]OverviewClaims
	streams map[string]int         // jti -> open streams
	reads   map[string][]time.Time // jti -> recent snapshot reads
	running bool
}

type ovFrame struct {
	seq  int64
	rows []OverviewRow
}

func (h *ovHub) allowRead(jti string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reads == nil {
		h.reads = map[string][]time.Time{}
	}
	keep := h.reads[jti][:0]
	for _, t := range h.reads[jti] {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	if len(keep) >= ovRateN {
		h.reads[jti] = keep
		return false
	}
	h.reads[jti] = append(keep, now)
	return true
}

func (s *Server) ovHostName() string {
	if m := s.pushBase("overview"); m.Server != "" {
		return m.Server
	}
	return "hxoad"
}

// overviewAuth answers CORS and checks the token; it writes the error itself.
func (s *Server) overviewAuth(w http.ResponseWriter, r *http.Request) (OverviewClaims, bool) {
	cfg := s.Store.Push()
	origin := r.Header.Get("Origin")
	allowed := cfg.OverviewOrigins
	if len(allowed) == 0 {
		allowed = []string{ovDefaultOrign}
	}
	if origin != "" {
		if !slices.Contains(allowed, origin) {
			writeJSON(w, 403, map[string]any{"ok": false, "error": "这个来源不能读总览"})
			return OverviewClaims{}, false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "GET")
		w.Header().Set("Access-Control-Max-Age", "86400")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(204)
		return OverviewClaims{}, false
	}
	c, err := verifyOverviewToken(cfg, bearer(r), r.Host, time.Now())
	if err != nil {
		code := 401
		if err == errOvHost {
			code = 403
		} else if err == errOvNoKey {
			code = 503
		}
		writeJSON(w, code, map[string]any{"ok": false, "error": err.Error(), "code": "overview_auth"})
		return c, false
	}
	return c, true
}

func ovJTI(c OverviewClaims) string {
	h := sha256.Sum256([]byte(c.Acct + "|" + c.Jti))
	return hex.EncodeToString(h[:8])
}

func (s *Server) overviewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/overview", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodOptions {
			w.WriteHeader(405)
			return
		}
		c, ok := s.overviewAuth(w, r)
		if !ok {
			return
		}
		now := time.Now()
		if !s.ovHub.allowRead(ovJTI(c), now) {
			writeJSON(w, 429, map[string]any{"ok": false, "error": "总览读得太频繁, 改用 /v1/overview/stream"})
			return
		}
		s.ovHub.mu.Lock()
		seq := s.ovHub.seq
		s.ovHub.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, Overview{Now: now, Host: s.ovHostName(), Seq: seq, Rows: filterRows(s.overviewRows(now), c)})
	})
	mux.HandleFunc("/v1/overview/events", s.overviewEvents)
	mux.HandleFunc("/v1/overview/audit", s.overviewAudit)
	mux.HandleFunc("/v1/overview/stream", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodOptions {
			w.WriteHeader(405)
			return
		}
		c, ok := s.overviewAuth(w, r)
		if !ok {
			return
		}
		s.overviewStream(w, r, c)
	})
}

// overviewStream: event "snap" (an Overview), then "diff" ({seq, now, rows:
// changed rows, gone: ids}) only when something changed, and a comment ping
// every ovPing. The stream ends when the token expires.
func (s *Server) overviewStream(w http.ResponseWriter, r *http.Request, c OverviewClaims) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]any{"ok": false, "error": "不支持流"})
		return
	}
	jti := ovJTI(c)
	h := &s.ovHub
	h.mu.Lock()
	if h.streams == nil {
		h.streams = map[string]int{}
		h.subs = map[chan ovFrame]OverviewClaims{}
	}
	if h.streams[jti] >= ovStreamsMax {
		h.mu.Unlock()
		writeJSON(w, 429, map[string]any{"ok": false, "error": "同一令牌开着的总览流太多"})
		return
	}
	h.streams[jti]++
	ch := make(chan ovFrame, 4)
	h.subs[ch] = c
	if !h.running {
		h.running = true
		go s.ovLoop()
	}
	seq := h.seq
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.streams[jti]--
		if h.streams[jti] <= 0 {
			delete(h.streams, jti)
		}
		h.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	now := time.Now()
	prev := map[string]string{}
	rows := filterRows(s.overviewRows(now), c)
	for _, x := range rows {
		prev[x.ID] = rowSig(x)
	}
	send := func(event string, v any) bool {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	if !send("snap", Overview{Now: now, Host: s.ovHostName(), Seq: seq, Rows: rows}) {
		return
	}
	ping := time.NewTicker(ovPing)
	defer ping.Stop()
	expire := time.NewTimer(time.Until(time.Unix(c.Exp, 0)))
	defer expire.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-expire.C:
			send("expired", map[string]any{"error": errOvExpired.Error()})
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		case f := <-ch:
			if slices.Contains(s.Store.Push().OverviewRevoked, c.Jti) {
				send("expired", map[string]any{"error": errOvRevoked.Error()})
				return
			}
			var changed []OverviewRow
			seen := map[string]bool{}
			for _, x := range filterRows(f.rows, c) {
				seen[x.ID] = true
				if sig := rowSig(x); prev[x.ID] != sig {
					prev[x.ID] = sig
					changed = append(changed, x)
				}
			}
			gone := []string{}
			for id := range prev {
				if !seen[id] {
					gone = append(gone, id)
					delete(prev, id)
				}
			}
			if len(changed) == 0 && len(gone) == 0 {
				continue
			}
			sort.Strings(gone)
			if !send("diff", map[string]any{"seq": f.seq, "now": time.Now(), "rows": changed, "gone": gone}) {
				return
			}
		}
	}
}

// rowSig ignores fields that only move with the clock (the client redraws
// those every second on its own).
func rowSig(r OverviewRow) string {
	r.Days = nil
	if r.Running && len(r.Today.Segs) > 0 {
		r.Today.MS = 0
		r.Today.Segs = r.Today.Segs[:len(r.Today.Segs)-1]
	}
	b, _ := json.Marshal(r)
	return string(b)
}

func (s *Server) ovLoop() {
	t := time.NewTicker(ovTick)
	defer t.Stop()
	for range t.C {
		h := &s.ovHub
		h.mu.Lock()
		if len(h.subs) == 0 {
			h.running = false
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()
		rows := s.overviewRows(time.Now())
		h.mu.Lock()
		h.seq++
		f := ovFrame{seq: h.seq, rows: rows}
		for ch := range h.subs {
			select {
			case ch <- f:
			default: // a slow reader skips a frame; the next diff catches it up
			}
		}
		h.mu.Unlock()
	}
}
