package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Push sends hxoad's state to one outside receiver (e.g. HX-AIOA) so it does
// not have to poll: a heartbeat checked every interval but sent only when
// its content changed or the keepalive elapsed, and token events as they
// happen. Each body is signed with HMAC-SHA256 over the raw body in
// X-Hxoa-Signature: sha256=<hex>. Sending is best effort on its own
// goroutines behind a bounded queue: a full queue drops the message and a
// failed POST is retried once (the next heartbeat carries the state again),
// so a request is never slowed down by it.
//
// With Batch set (HX-AIOA #1994) the sender folds what is queued within a few
// seconds into one POST of type "batch": a token event waits up to Batch
// seconds for what follows, a heartbeat never waits and closes the batch.
// Order is the queue's. A receiver that refuses a batch (400/404) gets the
// messages one by one, and batching stays off until the next registration.

const (
	pushQueue      = 256
	pushTimeout    = 10 * time.Second
	pushEveryDef   = 60
	pushEveryMin   = 10
	pushEveryMax   = 3600
	pushBatchMax   = 10 // seconds a token event may wait for company
	pushBatchLen   = 64 // messages in one batch, as the receiver allows
	pushTypeBatch  = "batch"
	PushSigHeader  = "X-Hxoa-Signature"
	PushTypeHeader = "X-Hxoa-Event"
)

// PushConfig is where to push. Secret signs the bodies; Every is the
// heartbeat interval in seconds (0 is 60); Keepalive, when set, sends an
// unchanged heartbeat only once per that many seconds (0 sends every tick).
type PushConfig struct {
	URL       string `json:"url,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Every     int    `json:"every,omitempty"`
	Keepalive int    `json:"keepalive,omitempty"`
	// Batch: seconds to fold queued pushes into one POST (0 sends each alone)
	Batch int `json:"batch,omitempty"`
	// Overview: the receiver's Ed25519 public key (base64) that signs read-only
	// overview tokens, the browser origins allowed to read /v1/overview, and
	// revoked token ids (HX-AIOA #1115). Empty fields keep the saved ones for
	// the same URL.
	OverviewKey     string   `json:"overview_key,omitempty"`
	OverviewOrigins []string `json:"overview_origins,omitempty"`
	OverviewRevoked []string `json:"overview_revoked,omitempty"`
}

func (c PushConfig) every() time.Duration {
	n := c.Every
	if n <= 0 {
		n = pushEveryDef
	}
	return time.Duration(n) * time.Second
}

func (s *Store) Push() PushConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.push
}

// SetPush replaces the push target; an empty URL turns pushing off. An
// empty secret keeps the saved one for the same URL.
func (s *Store) SetPush(c PushConfig) (PushConfig, error) {
	c.URL = strings.TrimSpace(c.URL)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.URL == "" {
		s.push = PushConfig{}
		s.dirty = true
		return s.push, s.saveLocked()
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return s.push, errors.New("推送地址要是 http(s) 网址")
	}
	if c.Secret == "" && s.push.URL == c.URL {
		c.Secret = s.push.Secret
	}
	if s.push.URL == c.URL {
		if c.OverviewKey == "" {
			c.OverviewKey = s.push.OverviewKey
		}
		if c.OverviewOrigins == nil {
			c.OverviewOrigins = s.push.OverviewOrigins
		}
		if c.OverviewRevoked == nil {
			c.OverviewRevoked = s.push.OverviewRevoked
		}
	}
	if c.OverviewKey != "" {
		if _, err := parseOverviewKey(c.OverviewKey); err != nil {
			return s.push, err
		}
	}
	if len(c.Secret) < 16 {
		return s.push, errors.New("签名密钥至少 16 个字符")
	}
	if c.Every != 0 && (c.Every < pushEveryMin || c.Every > pushEveryMax) {
		return s.push, errors.New("心跳间隔要在 10 到 3600 秒之间")
	}
	if lo := max(pushEveryMin, int(c.every()/time.Second)); c.Keepalive != 0 && (c.Keepalive < lo || c.Keepalive > pushEveryMax) {
		return s.push, errors.New("保活间隔要不小于心跳间隔且不超过 3600 秒")
	}
	if c.Batch < 0 || c.Batch > pushBatchMax {
		return s.push, errors.New("合批秒数要在 0 到 10 之间")
	}
	s.push = c
	s.dirty = true
	return s.push, s.saveLocked()
}

// PushMsg is one pushed body. Type "heartbeat" fills Reach, Workspaces and
// Activity; type "token" fills Event, Token and Workspace; type "batch" fills
// Msgs, in queue order.
type PushMsg struct {
	Type      string    `json:"type"` // heartbeat | token | batch
	At        time.Time `json:"at"`
	Server    string    `json:"server"`
	PublicURL string    `json:"public_url"`
	// Keepalive: the sender's keepalive seconds, so the receiver judges
	// offline by the same number (heartbeat only)
	Keepalive int `json:"keepalive,omitempty"`
	// Batch: the sender folds pushes this many seconds (heartbeat only), so
	// the receiver can tell its registration took
	Batch int `json:"batch,omitempty"`

	Reach      map[string]any `json:"reach,omitempty"`
	Workspaces []PushWS       `json:"workspaces,omitempty"`
	Activity   *PushActivity  `json:"activity,omitempty"`

	Event     string       `json:"event,omitempty"` // created | deleted | connected | bye | offline
	Token     *TokenPublic `json:"token,omitempty"`
	Workspace *PushWSRef   `json:"workspace,omitempty"`

	Msgs []PushMsg `json:"msgs,omitempty"`
}

type PushWSRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PushWS is one workspace in a heartbeat: how many of its tokens are online.
type PushWS struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	HomeLib  bool     `json:"home_lib,omitempty"`
	Tokens   int      `json:"tokens"`
	Online   int      `json:"online"`
	OnlineID []string `json:"online_tokens"`
}

// PushActivity counts the live activity lanes by state, with a short line
// per lane.
type PushActivity struct {
	Agents  int             `json:"agents"`
	Working int             `json:"working"`
	Idle    int             `json:"idle"`
	Quiet   int             `json:"quiet"`
	Lanes   []PushActivity1 `json:"lanes"`
}

type PushActivity1 struct {
	Tok   string    `json:"tok"`
	Label string    `json:"label"`
	Agent string    `json:"agent,omitempty"`
	WS    string    `json:"ws"`
	State string    `json:"state"`
	Last  time.Time `json:"last"`
	Step  string    `json:"step,omitempty"` // "2/5" when it has a plan
	Ckpt  string    `json:"ckpt,omitempty"` // last checkpoint: phase: decision

	// StepTitle names the step in progress, so AIOA can show it without
	// reading /activity (HX-AIOA #879).
	StepTitle string `json:"step_title,omitempty"`
}

// PushStatus is what the panel shows about pushing.
type PushStatus struct {
	URL       string `json:"url"`
	Every     int    `json:"every"`
	Keepalive int    `json:"keepalive,omitempty"`
	HasSecret bool   `json:"has_secret"`
	// HasOverviewKey: a key to verify overview tokens is set (#1115)
	HasOverviewKey bool      `json:"has_overview_key"`
	LastAt         time.Time `json:"last_at,omitempty"`
	LastOK         bool      `json:"last_ok"`
	LastErr        string    `json:"last_error,omitempty"`
	Sent           int64     `json:"sent"`
	Dropped        int64     `json:"dropped"`
	// Posts: requests that carried them (a batch is one)
	Posts int64 `json:"posts"`
}

type pusher struct {
	once   sync.Once
	q      chan PushMsg
	poke   chan struct{}
	client *http.Client

	mu      sync.Mutex
	online  map[string]bool // token id -> online at the last look
	lastAt  time.Time
	lastOK  bool
	lastErr string
	sent    int64
	dropped int64
	posts   int64
	noBatch bool      // the receiver refused a batch: one by one until re-registered
	fp      string    // last queued heartbeat without its volatile fields
	fpAt    time.Time // when it was queued
	force   bool      // send the next heartbeat even if unchanged
}

// startPush starts the sender and the heartbeat loop once and listens to the
// event log for connects.
func (s *Server) startPush() {
	s.push.once.Do(func() {
		p := &s.push
		p.q = make(chan PushMsg, pushQueue)
		p.poke = make(chan struct{}, 1)
		p.client = &http.Client{Timeout: pushTimeout}
		p.online = map[string]bool{}
		_, ts := s.Store.Snapshot()
		for _, t := range ts {
			if s.Store.Online(&t) {
				p.online[t.ID] = true
			}
		}
		if s.Events != nil {
			s.Events.addTap(s.pushEvent)
		}
		go s.pushSend()
		go s.pushLoop()
	})
}

// pushEvent runs on the event log's writer goroutine, so it only queues.
func (s *Server) pushEvent(e Event) {
	if e.Op != "connect" || e.Tok == "" {
		return
	}
	s.push.mu.Lock()
	was := s.push.online[e.Tok]
	s.push.online[e.Tok] = true
	s.push.mu.Unlock()
	if !was {
		t, ws := s.Store.TokenByID(e.Tok)
		s.tokenEvent("connected", t, ws)
	}
}

// tokenEvent queues one token event; it never blocks.
func (s *Server) tokenEvent(event string, t *Token, ws *Workspace) {
	url := s.Store.Push().URL
	if t == nil || url == "" {
		return
	}
	now := time.Now()
	s.audit.add(s.Store.DataDir(), pushConn(url), event, t, ws, now)
	if s.push.q == nil {
		return
	}
	switch event {
	case "deleted", "bye", "offline":
		s.push.mu.Lock()
		delete(s.push.online, t.ID)
		s.push.mu.Unlock()
	}
	m := s.pushBase("token")
	m.At, m.Event, m.Token = now, event, tokenPublic(t)
	if ws != nil {
		m.Workspace = &PushWSRef{ID: ws.ID, Name: ws.Name}
	}
	s.pushQueue(m)
}

func (s *Server) pushBase(typ string) PushMsg {
	return PushMsg{Type: typ, At: time.Now(), Server: ServerVersion, PublicURL: s.PublicURL()}
}

func (s *Server) pushQueue(m PushMsg) {
	select {
	case s.push.q <- m:
	default:
		s.push.mu.Lock()
		s.push.dropped++
		s.push.mu.Unlock()
	}
}

// pushLoop sends a heartbeat every interval, and at once when the target
// changes, after noting tokens that went on or off line.
func (s *Server) pushLoop() {
	for {
		t := time.NewTimer(s.Store.Push().every())
		select {
		case <-t.C:
		case <-s.push.poke:
			t.Stop()
		}
		s.pushTick(time.Now())
	}
}

// pushTick compares who is online with the last look, queues connected /
// offline for the changes and then a heartbeat.
func (s *Server) pushTick(now time.Time) {
	wss, ts := s.Store.Snapshot()
	byID := map[string]*Workspace{}
	for i := range wss {
		byID[wss[i].ID] = &wss[i]
	}
	var on, off []*Token
	s.push.mu.Lock()
	seen := map[string]bool{}
	for i := range ts {
		t := &ts[i]
		seen[t.ID] = true
		up := s.Store.Online(t)
		switch {
		case up && !s.push.online[t.ID]:
			s.push.online[t.ID] = true
			on = append(on, t)
		case !up && s.push.online[t.ID]:
			delete(s.push.online, t.ID)
			if !t.Bye { // bye was already pushed
				off = append(off, t)
			}
		}
	}
	for id := range s.push.online {
		if !seen[id] {
			delete(s.push.online, id)
		}
	}
	s.push.mu.Unlock()
	if s.Store.Push().URL == "" {
		return
	}
	for _, t := range on {
		s.tokenEvent("connected", t, byID[t.Workspace])
	}
	for _, t := range off {
		s.tokenEvent("offline", t, byID[t.Workspace])
	}
	cfg := s.Store.Push()
	m := s.heartbeat(now, wss, ts)
	m.Keepalive = cfg.Keepalive
	if s.pushWindow() > 0 {
		m.Batch = cfg.Batch
	}
	fp := pushFingerprint(m)
	s.push.mu.Lock()
	same := cfg.Keepalive > 0 && len(on)+len(off) == 0 && !s.push.force && fp == s.push.fp &&
		now.Sub(s.push.fpAt) < time.Duration(cfg.Keepalive)*time.Second
	if !same {
		s.push.fp, s.push.fpAt, s.push.force = fp, now, false
	}
	s.push.mu.Unlock()
	if !same {
		s.pushQueue(m)
	}
}

// pushFingerprint is a heartbeat without the fields that move on their own
// (time, reach, lane last-seen), to tell whether anything really changed.
func pushFingerprint(m PushMsg) string {
	m.At, m.Reach = time.Time{}, nil
	if m.Activity != nil {
		a := *m.Activity
		a.Lanes = append([]PushActivity1(nil), a.Lanes...)
		for i := range a.Lanes {
			a.Lanes[i].Last = time.Time{}
		}
		// lanes are sent newest first; order by token so a reorder alone is no change
		sort.SliceStable(a.Lanes, func(i, j int) bool { return a.Lanes[i].Tok+"\n"+a.Lanes[i].WS < a.Lanes[j].Tok+"\n"+a.Lanes[j].WS })
		m.Activity = &a
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// pushForce makes the next heartbeat go out even if unchanged, now. It
// follows every registration, which also lets batching try again.
func (s *Server) pushForce() {
	s.push.mu.Lock()
	s.push.force, s.push.noBatch = true, false
	s.push.mu.Unlock()
	if s.push.poke != nil {
		select {
		case s.push.poke <- struct{}{}:
		default:
		}
	}
}

func (s *Server) heartbeat(now time.Time, wss []Workspace, ts []Token) PushMsg {
	m := s.pushBase("heartbeat")
	m.At = now
	m.Reach = s.reachBrief()
	m.Workspaces = []PushWS{}
	for _, w := range wss {
		v := PushWS{ID: w.ID, Name: w.Name, HomeLib: w.HomeLib, OnlineID: []string{}}
		for i := range ts {
			if ts[i].Workspace != w.ID {
				continue
			}
			v.Tokens++
			if s.Store.Online(&ts[i]) {
				v.Online++
				v.OnlineID = append(v.OnlineID, ts[i].ID)
			}
		}
		m.Workspaces = append(m.Workspaces, v)
	}
	act := s.activity.snapshot(now)
	a := &PushActivity{Lanes: []PushActivity1{}}
	for _, g := range act.Agents {
		if !g.Fate.shown() {
			continue
		}
		a.Agents++
		switch g.State {
		case stateWorking:
			a.Working++
		case stateIdle:
			a.Idle++
		default:
			a.Quiet++
		}
		l := PushActivity1{Tok: g.Tok, Label: g.Label, Agent: g.Agent, WS: g.WS, State: string(g.State), Last: g.Last}
		if g.Plan != nil && len(g.Plan.Steps) > 0 {
			l.Step = itoa(g.Plan.Done) + "/" + itoa(len(g.Plan.Steps))
			if g.Plan.Done < len(g.Plan.Steps) {
				l.StepTitle = g.Plan.Steps[g.Plan.Done]
			}
		}
		if g.Ckpt != nil {
			l.Ckpt = g.Ckpt.Phase + ": " + g.Ckpt.Decision
		}
		a.Lanes = append(a.Lanes, l)
	}
	sort.Slice(a.Lanes, func(i, j int) bool { return a.Lanes[i].Last.After(a.Lanes[j].Last) })
	m.Activity = a
	return m
}

func (s *Server) pushSend() {
	for m := range s.push.q {
		ms := s.pushGather(m)
		cfg := s.Store.Push()
		if cfg.URL == "" {
			continue
		}
		err := s.pushPost(cfg, ms)
		if refused(err) && len(ms) > 1 {
			s.push.mu.Lock()
			s.push.noBatch = true
			s.push.mu.Unlock()
			for _, m := range ms {
				s.pushDone([]PushMsg{m}, s.pushRetry(cfg, []PushMsg{m}, s.pushPost(cfg, []PushMsg{m})))
			}
			continue
		}
		s.pushDone(ms, s.pushRetry(cfg, ms, err))
	}
}

// pushWindow is how long a token event may wait for company; 0 when
// batching is off.
func (s *Server) pushWindow() time.Duration {
	n := s.Store.Push().Batch
	s.push.mu.Lock()
	off := s.push.noBatch
	s.push.mu.Unlock()
	if n <= 0 || off {
		return 0
	}
	return time.Duration(n) * time.Second
}

// pushGather takes m and, when batching, what follows it in the queue: up to
// the window after a token event, and only what is already queued once a
// heartbeat is in (a heartbeat ends its tick and never waits).
func (s *Server) pushGather(m PushMsg) []PushMsg {
	out := []PushMsg{m}
	w := s.pushWindow()
	if w <= 0 {
		return out
	}
	t := time.NewTimer(w)
	defer t.Stop()
	beat := m.Type == "heartbeat"
	for len(out) < pushBatchLen {
		if beat {
			select {
			case n, ok := <-s.push.q:
				if !ok {
					return out
				}
				out = append(out, n)
				continue
			default:
				return out
			}
		}
		select {
		case n, ok := <-s.push.q:
			if !ok {
				return out
			}
			out = append(out, n)
			beat = n.Type == "heartbeat"
		case <-t.C:
			return out
		}
	}
	return out
}

// pushRetryAfter: how long before the one retry of a POST that did not get
// through (a variable so tests need not wait).
var pushRetryAfter = 2 * time.Second

// pushRetry sends ms once more after a network error or a 5xx; the receiver
// drops replays (heartbeat at, token event key), so a retry never counts
// twice. A 4xx, the receiver's deliberate answer (429 holds a heartbeat), is
// not retried.
func (s *Server) pushRetry(cfg PushConfig, ms []PushMsg, err error) error {
	var he *pushHTTPError
	if err == nil || (errors.As(err, &he) && he.code < 500) {
		return err
	}
	time.Sleep(pushRetryAfter)
	return s.pushPost(cfg, ms)
}

// pushDone records how sending ms went; a heartbeat that did not get
// through goes out again on the next tick even if unchanged.
func (s *Server) pushDone(ms []PushMsg, err error) {
	s.push.mu.Lock()
	defer s.push.mu.Unlock()
	s.push.lastAt, s.push.lastOK, s.push.lastErr = time.Now(), err == nil, ""
	if err == nil {
		s.push.sent += int64(len(ms))
		s.push.posts++
		return
	}
	s.push.lastErr = err.Error()
	for _, m := range ms {
		if m.Type == "heartbeat" {
			s.push.fp = "" // resend on the next tick
		}
	}
}

// pushHTTPError is a receiver's non-2xx answer.
type pushHTTPError struct {
	code   int
	status string
}

func (e *pushHTTPError) Error() string { return "推送对方返回 " + e.status }

// refused: the receiver does not take this body (an older one without
// batches answers 400 or 404).
func refused(err error) bool {
	var he *pushHTTPError
	return errors.As(err, &he) && (he.code == http.StatusBadRequest || he.code == http.StatusNotFound)
}

// PushSign is the signature header value for body.
func PushSign(secret string, body []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(body)
	return "sha256=" + hex.EncodeToString(h.Sum(nil))
}

// pushPost sends ms as one signed body: the message itself when alone, a
// batch otherwise.
func (s *Server) pushPost(cfg PushConfig, ms []PushMsg) error {
	m := ms[0]
	if len(ms) > 1 {
		m = s.pushBase(pushTypeBatch)
		m.Msgs = ms
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if mk := s.Store.unionMask(); mk != nil { // the receiver is outside this machine
		if out, ok := mk.mapReplyJSON(body, map[int]bool{}); ok {
			body = out
		}
	}
	req, err := http.NewRequest("POST", cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ServerVersion)
	req.Header.Set(PushTypeHeader, m.Type)
	req.Header.Set(PushSigHeader, PushSign(cfg.Secret, body))
	resp, err := s.push.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return &pushHTTPError{code: resp.StatusCode, status: resp.Status}
	}
	return nil
}

func (s *Server) pushStatus() PushStatus {
	cfg := s.Store.Push()
	s.push.mu.Lock()
	defer s.push.mu.Unlock()
	every := cfg.Every
	if every == 0 && cfg.URL != "" {
		every = pushEveryDef
	}
	return PushStatus{URL: cfg.URL, Every: every, Keepalive: cfg.Keepalive, HasSecret: cfg.Secret != "", HasOverviewKey: cfg.OverviewKey != "", LastAt: s.push.lastAt, LastOK: s.push.lastOK,
		LastErr: s.push.lastErr, Sent: s.push.sent, Dropped: s.push.dropped, Posts: s.push.posts}
}

// pushRoutes: GET / PUT /api/push, shared by the panel and remote admin so
// a receiver can register itself. The secret is never returned.
func (s *Server) pushRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/push", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "push": s.pushStatus()})
	})
	mux.HandleFunc("PUT /api/push", func(w http.ResponseWriter, r *http.Request) {
		var in PushConfig
		json.NewDecoder(r.Body).Decode(&in)
		if _, err := s.Store.SetPush(in); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "push", Target: in.URL, OK: true})
		s.pushForce()
		writeJSON(w, 200, map[string]any{"ok": true, "push": s.pushStatus()})
	})
}
