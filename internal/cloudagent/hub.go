package cloudagent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Stream knobs; tests shorten them.
var (
	ConnectWait = 3 * time.Second  // a first read waits this long for the stream
	StreamDead  = 60 * time.Second // no byte (BotArk pings every 20s) means a dead stream
	BackoffMin  = time.Second
	BackoffMax  = 30 * time.Second
	IdleClose   = 30 * time.Minute // no read and nothing pending: close the stream
	MinInterval = 2 * time.Second  // stream down: one upstream read per session this often
	SilentAfter = 10 * time.Minute // stream up, replies pending, no event this long: flag it
)

// Stream states.
const (
	streamIdle       = "idle"
	streamConnecting = "connecting"
	streamUp         = "up"
	streamDown       = "down"
)

// hub is one gateway's event stream and the read cache it keeps current.
type hub struct {
	svc *Service
	g   Gateway

	mu        sync.Mutex
	state     string
	since     time.Time
	lastEvent time.Time
	lastByte  time.Time
	lastID    string
	gen       int // bumps on every connect and invalidation; older fresh entries are stale
	err       string
	version   string
	desync    *proto.CloudDesync
	bots      []obj
	groups    []obj
	accounts  map[string]obj
	locked    map[string]bool
	activity  map[string]string    // account/session -> what the agent is doing
	activeAt  map[string]time.Time // account/session -> when activity last said busy
	quietAt   map[string]time.Time // account/session -> when a settle is due for a turn going quiet
	sess      map[string]*sessEntry
	flights   map[string]*flight
	projects  map[string]projCache
	sending   map[string][]string // account -> sessions with a send in flight
	made      map[string]madeSess // bot id -> the newest session hxoad made for it
	lean      bool                // the stream's deltas carry no project, text or end: reads bring the content
	catching  map[string]*catchState
	used      time.Time
	stats     proto.CloudCache
	stop      context.CancelFunc
	changed   chan struct{}
}

func newHub(svc *Service, g Gateway) *hub {
	return &hub{svc: svc, g: g, state: streamIdle, sess: map[string]*sessEntry{}, flights: map[string]*flight{},
		projects: map[string]projCache{}, sending: map[string][]string{}, made: map[string]madeSess{}, activity: map[string]string{}, activeAt: map[string]time.Time{}, changed: make(chan struct{}),
		stats: proto.CloudCache{Upstream: map[string]int64{}}}
}

func (h *hub) client() *Client { return h.g.client(h.svc.HTTP) }

// notifyLocked wakes every waiter; the caller holds h.mu.
func (h *hub) notifyLocked() {
	close(h.changed)
	h.changed = make(chan struct{})
}

// use marks the hub read and starts its stream when idle; it waits up to
// ConnectWait for a connecting stream so the first read can be cached.
func (h *hub) use(ctx context.Context) {
	h.mu.Lock()
	h.used = time.Now()
	if h.state == streamIdle {
		cx, cancel := context.WithCancel(context.Background())
		h.state, h.since, h.stop = streamConnecting, time.Now(), cancel
		go h.run(cx)
	}
	deadline := time.Now().Add(ConnectWait)
	for h.state == streamConnecting {
		ch := h.changed
		h.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return
		case <-time.After(time.Until(deadline)):
		}
		h.mu.Lock()
		if !time.Now().Before(deadline) {
			break
		}
	}
	h.mu.Unlock()
}

func (h *hub) close() {
	h.mu.Lock()
	if h.stop != nil {
		h.stop()
	}
	h.mu.Unlock()
}

// idleLocked reports a hub nobody needs; the caller holds h.mu.
func (h *hub) idleLocked() bool {
	return time.Since(h.used) > IdleClose && !h.svc.pend.hasGateway(h.g.ID)
}

// run keeps the stream open: reconnect with backoff and Last-Event-ID; every
// connect bumps gen, since BotArk replays nothing when the id is gone.
func (h *hub) run(ctx context.Context) {
	wctx, stopWarm := context.WithCancel(ctx)
	defer stopWarm()
	go h.warmQuota(wctx)
	backoff := BackoffMin
	for ctx.Err() == nil {
		if v, err := h.client().Health(ctx); err == nil {
			h.mu.Lock()
			h.version = v
			h.mu.Unlock()
		}
		cx, cancel := context.WithCancel(ctx)
		opened := false
		h.mu.Lock()
		h.lastByte = time.Now()
		last := h.lastID
		h.mu.Unlock()
		go h.watchdog(cx, cancel)
		err := h.client().Events(cx, last, func() {
			h.mu.Lock()
			h.lastByte = time.Now()
			if !opened {
				opened = true
				h.gen++
				h.state, h.since, h.err = streamUp, time.Now(), ""
				if h.stats.Events > 0 || h.lastID != "" {
					h.stats.Reconnects++
				}
				h.notifyLocked()
			}
			h.mu.Unlock()
		}, h.onEvent)
		cancel()
		h.mu.Lock()
		if opened {
			backoff = BackoffMin
		}
		h.state, h.since = streamDown, time.Now()
		if err != nil && ctx.Err() == nil {
			h.err = err.Error()
		}
		h.notifyLocked()
		idle := h.idleLocked()
		if idle || ctx.Err() != nil {
			h.state = streamIdle
			h.notifyLocked()
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > BackoffMax {
			backoff = BackoffMax
		}
	}
	h.mu.Lock()
	h.state = streamIdle
	h.notifyLocked()
	h.mu.Unlock()
}

// warmQuota reads the allowed accounts' quota every QuotaWarmEvery while
// the hub runs; ctx ends with run, and with it every read still going.
func (h *hub) warmQuota(ctx context.Context) {
	t := time.NewTicker(QuotaWarmEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		h.svc.warmQuota(ctx, h.g)
	}
}

// watchdog ends a stream that went quiet past StreamDead, or one nobody needs.
func (h *hub) watchdog(ctx context.Context, cancel func()) {
	t := time.NewTicker(max(StreamDead/4, 5*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		h.mu.Lock()
		dead := time.Since(h.lastByte) > StreamDead
		idle := h.idleLocked()
		if dead {
			h.err = "事件流 " + StreamDead.String() + " 没有任何数据, 重连"
		}
		h.mu.Unlock()
		if dead || idle {
			cancel()
			return
		}
	}
}

// onEvent folds one stream frame into the cache.
func (h *hub) onEvent(ev sseEvent) {
	var d obj
	if json.Unmarshal(ev.data, &d) != nil {
		return
	}
	typ := ev.typ
	if t := str(d["type"]); t != "" {
		typ = t
	}
	var dirty, spent, ends []string
	h.mu.Lock()
	if ev.id != "" && ev.id != "snapshot" {
		h.lastID = ev.id
	}
	h.lastEvent = time.Now()
	h.stats.Events++
	switch typ {
	case "snapshot":
		h.setSnapLocked(asObj(d["snapshot"]))
	case "status":
		if a := h.accounts[str(d["accountId"])]; a != nil {
			a["status"] = str(d["status"])
		}
		spent = append(spent, str(d["accountId"]))
	case "activity":
		k := str(d["accountId"]) + "/" + firstStr(d, "projectId", "conversationId")
		if d["busy"] == true {
			h.activity[k] = clip(str(d["text"]), 120)
			h.activeAt[k] = time.Now()
		} else {
			delete(h.activity, k)
			delete(h.activeAt, k)
		}
		if h.sess[k] != nil {
			dirty = append(dirty, k) // a turn waiting on it may end now
			if d["busy"] != true && h.lean {
				ends = append(ends, k)
			}
		}
	case "message_delta":
		if d["done"] == true {
			spent = append(spent, str(d["accountId"]))
		}
		if _, ok := d["done"]; !ok && d["full"] == nil {
			h.lean = true // BotArk's desktop relay: a progress ping with no content to fold
			break
		}
		k := str(d["accountId"]) + "/" + firstStr(d, "projectId", "botId")
		if e := h.sess[k]; e != nil {
			e.put(deltaEntry(d))
			dirty = append(dirty, k)
		}
	case "typing":
		if d["isTyping"] == false && h.lean {
			for k := range h.sess {
				if _, s, _ := strings.Cut(k, "/"); s == str(d["botId"]) {
					ends = append(ends, k)
					spent = append(spent, accountOf(k))
				}
			}
		}
	case "message":
		m := asObj(d["message"])
		if !strings.EqualFold(str(m["role"]), "user") {
			spent = append(spent, str(m["accountId"]))
		}
		if k := h.routeLocked(m, str(d["botId"])); k != "" {
			h.sess[k].put(normalize(m))
			dirty = append(dirty, k)
		}
	}
	if len(dirty) > 0 {
		h.notifyLocked()
	}
	h.mu.Unlock()
	if len(spent) > 0 {
		h.svc.quotaStale(h.g.ID, spent...) // a settled turn or a status change moves the quota
	}
	for _, k := range dirty {
		h.svc.settle(h, k)
	}
	for _, k := range ends {
		h.catchUp(k, CatchupDelay, 0)
	}
}

// routeLocked finds the cached session a message event belongs to. BotArk
// often sends it without its project; when no cached session can be told,
// the account's sessions go stale rather than risk a wrong answer.
func (h *hub) routeLocked(m obj, botID string) string {
	acc := str(m["accountId"])
	if acc == "" {
		return ""
	}
	if p := firstStr(m, "projectId", "sessionId"); p != "" {
		if h.sess[acc+"/"+p] != nil {
			return acc + "/" + p
		}
		return ""
	}
	id := canon(str(m["id"]))
	for k, e := range h.sess {
		if accountOf(k) == acc && e.has(id) {
			return k
		}
	}
	if botID != "" && h.sess[acc+"/"+botID] != nil {
		return acc + "/" + botID
	}
	if ks := h.sending[acc]; len(ks) == 1 && h.sess[ks[0]] != nil {
		return ks[0] // our own send, announced before its answer came back
	}
	for _, b := range h.bots {
		if str(b["id"]) == botID && str(b["activeAccountId"]) == acc {
			if k := acc + "/" + str(b["activeSessionId"]); h.sess[k] != nil && len(h.sending[acc]) == 0 {
				return k
			}
		}
	}
	for k, e := range h.sess {
		if accountOf(k) == acc {
			e.fresh = false
		}
	}
	return ""
}

func (h *hub) setSnapLocked(s obj) {
	if len(s) == 0 {
		return
	}
	h.bots = objs(s["bots"])
	h.groups = objs(s["groups"])
	h.accounts = map[string]obj{}
	for id, a := range asObj(s["accounts"]) {
		if o, ok := a.(map[string]any); ok {
			h.accounts[id] = o
		}
	}
	h.locked = lockedAccounts(s)
}

// busyIn reports BotArk saying the agent is at work in session k.
func (h *hub) busyIn(k string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	at, ok := h.activeAt[k]
	return ok && time.Since(at) < ActivityStale
}

// upLocked reports a live stream; the caller holds h.mu.
func (h *hub) upLocked() bool { return h.state == streamUp }

// invalidate makes every cached session stale.
func (h *hub) invalidate() {
	h.mu.Lock()
	h.gen++
	h.notifyLocked()
	h.mu.Unlock()
}

// health is the gateway's state for status.
func (h *hub) health() proto.CloudHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := proto.CloudHealth{ID: h.g.ID, Name: h.g.Name, Stream: h.state, Since: ms(h.since), LastEvent: ms(h.lastEvent), Version: h.version, Error: h.err}
	if h.desync != nil {
		d := *h.desync
		out.Desync = &d
	}
	out.Silent = h.state == streamUp && time.Since(maxTime(h.lastEvent, h.since)) > SilentAfter && h.svc.pend.hasGateway(h.g.ID)
	for id, a := range h.accounts {
		out.Accounts = append(out.Accounts, proto.CloudAccount{ID: id, Name: firstStr(a, "displayName", "handle"), Platform: str(a["platformId"]), Status: str(a["status"]), Locked: h.locked[id]})
	}
	sortAccounts(out.Accounts)
	out.Cache = h.stats
	out.Cache.Upstream = map[string]int64{}
	for k, v := range h.stats.Upstream {
		out.Cache.Upstream[k] = v
	}
	out.Cache.Sessions = len(h.sess)
	return out
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
