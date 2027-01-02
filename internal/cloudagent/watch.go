package cloudagent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Follow-up knobs; tests shorten them.
var (
	TickEvery      = 5 * time.Second
	ReconcileEvery = 60 * time.Second // one upstream read per pending session this often
	ExpectQuiet    = 90 * time.Second // a reply this late gets one reconcile at once
	DesyncGrace    = 5 * time.Second  // a difference must outlast this to count
	PollDown       = 10 * time.Second // stream down: how often pending sessions are read
	StallAfter     = 10 * time.Minute // a dispatched agent quiet this long may be stuck
	CatchupDelay   = time.Second      // lean stream: a session is read this long after a message or turn ends
	catchTries     = 3                // reads after one end while upstream still shows the turn running
)

// notify queues msg for a sender's next call.
func (s *Service) notify(tok, msg string) {
	if s.Notify != nil && tok != "" {
		s.Notify(tok, Redact(msg))
	}
}

// settle moves the pending items of one session along with the cache.
func (s *Service) settle(h *hub, k string) {
	s.settleItems(h, k)
	for _, fn := range s.watchers() {
		fn(h.g.ID, k)
	}
}

// settleItems settles what the cache of k now answers; it reports a change.
func (s *Service) settleItems(h *hub, k string) bool {
	any := false
	list, _ := h.cached(k)
	for _, it := range s.pend.pendingOn(h.g.ID, k) {
		if it.Connecting != 0 {
			s.initDone(h, k, list, it)
			continue
		}
		if it.Correcting {
			continue
		}
		o := s.outcome(h.g.ID, k, list, it.MessageID)
		if o.Pending {
			if !o.until.IsZero() {
				h.settleAt(k, o.until)
			}
			continue
		}
		if o.Failed == "" && o.Reply != nil && s.stuck(h, it, o.Reply.Text) {
			any = true
			continue
		}
		got, changed, taken := s.pend.update(h.g.ID, it.MessageID, func(x *item) bool {
			if x.State != "pending" {
				return false
			}
			x.SettledAt = time.Now().UnixMilli()
			x.State, x.Reply = "replied", clip(o.Reply.Text, 200)
			if o.Failed != "" {
				x.State, x.Error = "failed", o.Failed
			}
			return true
		})
		any = any || changed
		if changed && !taken {
			s.notify(got.Tok, settledNotice(got))
		}
	}
	return any
}

// settleAt settles session k again at t, when its turn goes quiet; one timer per session.
func (h *hub) settleAt(k string, t time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.quietAt == nil {
		h.quietAt = map[string]time.Time{}
	}
	if at, ok := h.quietAt[k]; ok && !at.After(t) {
		return
	}
	h.quietAt[k] = t
	time.AfterFunc(time.Until(t)+time.Millisecond, func() {
		h.mu.Lock()
		if h.quietAt[k] == t {
			delete(h.quietAt, k)
		}
		h.mu.Unlock()
		h.svc.settle(h, k)
	})
}

func (it item) where() string { return it.Account + "/" + it.Session }

func (it item) who() string { return firstOf(it.Agent, "云 Agent") }

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func settledNotice(it item) string {
	if it.State == "failed" {
		return fmt.Sprintf("云 Agent %s 回复 %s 出错 (%s): %s; hxoa cloud log %s 看上下文", it.who(), it.MessageID, it.where(), clip(oneLine(it.Error), 80), it.where())
	}
	msg := fmt.Sprintf("云 Agent %s 回复了 %s (%s): %s; hxoa cloud reply %s %s 看全文", it.who(), it.MessageID, it.where(), clip(oneLine(it.Reply), 80), it.where(), it.MessageID)
	if it.Corrections > 0 {
		msg += fmt.Sprintf(" (已纠正 %d 次)", it.Corrections)
	}
	return msg
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// loop follows pending items: expiry, polling while the stream is down,
// reconciliation against upstream, stalled dispatched agents.
func (s *Service) loop() {
	for {
		select {
		case <-s.closed:
			return
		case <-time.After(TickEvery):
		}
		s.tick(Now())
	}
}

func (s *Service) tick(now time.Time) {
	s.pend.prune(now)
	s.handoffs(now)
	s.corrections()
	s.expire(now)
	s.stalls(now)
	s.autoReconnect(now)
	seen := map[string]bool{}
	for _, it := range s.pend.pendingOn("", "") {
		if seen[it.Gateway+" "+it.key()] {
			continue
		}
		seen[it.Gateway+" "+it.key()] = true
		h, err := s.hubByID(it.Gateway)
		if err != nil {
			s.giveUp(it, "网关已删除")
			continue
		}
		if s.settleItems(h, it.key()) { // a turn that went quiet ends with no event
			for _, fn := range s.watchers() {
				fn(h.g.ID, it.key())
			}
			continue
		}
		go s.follow(h, it, now)
	}
}

// follow checks one pending session: a read when its cache is not fresh
// (every PollDown), else a reconcile every ReconcileEvery and once when the
// reply is later than ExpectQuiet.
func (s *Service) follow(h *hub, it item, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	h.use(ctx)
	_, fresh := h.cached(it.key())
	late := fresh && !it.quiet && now.Sub(time.UnixMilli(it.At)) > ExpectQuiet
	every := ReconcileEvery
	if !fresh {
		every = PollDown
	}
	if !late && now.Sub(it.checked) < every {
		return
	}
	s.pend.update(it.Gateway, it.MessageID, func(x *item) bool {
		x.checked, x.quiet = now, x.quiet || late
		return false
	})
	if !fresh {
		h.messages(ctx, it.Account, it.Session) // a fill, or a bounded poll while the stream is down
		return
	}
	s.reconcile(ctx, h, it.key())
}

// reconcile reads a session upstream once and compares it with the cache;
// a difference that outlasts DesyncGrace means the stream lost something.
func (s *Service) reconcile(ctx context.Context, h *hub, k string) {
	acc, sess, _ := strings.Cut(k, "/")
	h.mu.Lock()
	h.stats.Upstream["reconcile"]++
	h.mu.Unlock()
	rows, err := h.client().Messages(ctx, acc, sess, CacheDepth)
	if err != nil {
		return
	}
	up := order(normalizeAll(rows))
	if h.diff(k, up) == "" {
		return
	}
	time.Sleep(DesyncGrace)
	d := h.diff(k, up)
	if d == "" {
		return
	}
	h.mu.Lock()
	if h.lean && leanGap(d) { // a lean stream never carries this; the read is how it arrives
		h.stats.Upstream["adopt"]++
		h.adoptLocked(k, up, false)
		h.mu.Unlock()
		s.settle(h, k)
		return
	}
	n := 1
	if h.desync != nil {
		n = h.desync.Count + 1
	}
	h.desync = &proto.CloudDesync{At: time.Now().UnixMilli(), Detail: k + ": " + d, Count: n}
	h.gen++
	h.sess[k] = &sessEntry{list: up, fresh: h.upLocked(), gen: h.gen, fetched: time.Now(), used: time.Now()}
	h.notifyLocked()
	h.mu.Unlock()
	told := map[string]bool{}
	for _, it := range s.pend.pendingOn(h.g.ID, "") {
		if !told[it.Tok] {
			told[it.Tok] = true
			s.notify(it.Tok, fmt.Sprintf("云 Agent 网关 %s 失步: 事件流漏了 %s (%s), 已清掉缓存改从上游重读; 待回复的 %s 照常跟踪, hxoa cloud status 看网关", h.g.Name, k, d, it.MessageID))
		}
	}
	s.settle(h, k)
}

// leanGap is a difference a lean stream leaves by design: a message, an end or
// a text it does not send.
func leanGap(d string) bool {
	return strings.HasPrefix(d, "漏了消息") || strings.HasSuffix(d, "事件流没报") || strings.HasSuffix(d, "的内容不同")
}

// catchState is one session's pending catch-up read.
type catchState struct{ reading, again bool }

// catchUp reads session k from upstream after d, as a lean stream's only news
// of a reply is that a message or turn ended. One read per session at a time;
// an end during the read asks for another, and a turn upstream still shows
// running is read again, up to catchTries times.
func (h *hub) catchUp(k string, d time.Duration, n int) {
	h.mu.Lock()
	if h.catching == nil {
		h.catching = map[string]*catchState{}
	}
	if st := h.catching[k]; st != nil {
		st.again = st.again || st.reading
		h.mu.Unlock()
		return
	}
	st := &catchState{}
	h.catching[k] = st
	h.mu.Unlock()
	time.AfterFunc(d, func() {
		h.mu.Lock()
		st.reading = true
		h.mu.Unlock()
		busy := h.catchRead(k)
		h.mu.Lock()
		again := st.again
		delete(h.catching, k)
		h.mu.Unlock()
		switch {
		case again:
			h.catchUp(k, CatchupDelay, 0)
		case busy && n+1 < catchTries:
			h.catchUp(k, d*4, n+1)
		}
	})
}

// catchRead brings session k's cache to upstream; it reports a turn still running.
func (h *hub) catchRead(k string) bool {
	h.mu.Lock()
	e := h.sess[k]
	if e == nil || e.filling {
		h.mu.Unlock()
		return e != nil
	}
	h.stats.Upstream["catchup"]++
	h.mu.Unlock()
	acc, sess, _ := strings.Cut(k, "/")
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	rows, err := h.client().Messages(ctx, acc, sess, CacheDepth)
	cancel()
	if err != nil {
		return true
	}
	up := order(normalizeAll(rows))
	h.mu.Lock()
	h.adoptLocked(k, up, true)
	h.mu.Unlock()
	h.svc.settle(h, k)
	for _, u := range up {
		if u.busy {
			return true
		}
	}
	return false
}

// adoptLocked makes upstream's list the cache of k, keeping its freshness;
// dated marks what changed since as seen now. The caller holds h.mu.
func (h *hub) adoptLocked(k string, up []entry, dated bool) {
	e := h.sess[k]
	if e == nil || e.filling {
		return
	}
	list := clone(up)
	if dated {
		stamp(list, e.list, time.Now())
	}
	e.list, e.fetched = list, time.Now()
	h.notifyLocked()
}

// diff names what upstream has that a fresh cache of k lacks, "" when they agree.
func (h *hub) diff(k string, up []entry) string {
	h.mu.Lock()
	e := h.sess[k]
	if e == nil || !h.freshLocked(e) {
		h.mu.Unlock()
		return ""
	}
	cached := clone(e.list)
	h.mu.Unlock()
	by := map[string]entry{}
	stand := map[string]bool{} // ids and texts of our sends' stand-ins
	for _, c := range cached {
		if c.local {
			stand[c.msg.ID], stand["text:"+strings.TrimSpace(c.msg.Text)] = true, true
			continue
		}
		by[c.msg.ID] = c
	}
	from := 0
	if len(by) > 0 {
		from = len(up)
		for i, u := range up {
			if _, ok := by[u.msg.ID]; ok {
				from = i
				break
			}
		}
	}
	for i, u := range up[from:] {
		c, ok := by[u.msg.ID]
		switch {
		case !ok && harmless(up[from:], i, stand):
		case !ok:
			return "漏了消息 " + u.msg.ID
		case c.msg.Role != u.msg.Role && echoOfSend(c, u, up, stand):
			// BotArk echoes a send as a user message under its reply's id;
			// upstream has the reply there. Not a missed event.
		case c.msg.Role != u.msg.Role:
			return "消息 " + u.msg.ID + " 的角色不同"
		case c.busy && !u.busy:
			return "回复 " + u.msg.ID + " 已完成, 事件流没报"
		case !c.busy && !u.busy && c.msg.Text != u.msg.Text:
			return "回复 " + u.msg.ID + " 的内容不同"
		}
	}
	if len(by) > 0 && from == len(up) && len(up) > 0 {
		return "缓存与上游没有共同的消息"
	}
	return ""
}

// echoOfSend is a cached user message under a reply's id whose text is one of
// our sends: BotArk's send echo, which upstream keeps as the reply.
func echoOfSend(c, u entry, up []entry, stand map[string]bool) bool {
	if c.msg.Role != "user" || u.msg.Role != "assistant" {
		return false
	}
	t := strings.TrimSpace(c.msg.Text)
	if stand["text:"+t] {
		return true
	}
	for _, x := range up { // the real copy of the send is upstream under its own id
		if x.msg.Role == "user" && x.msg.ID != c.msg.ID && strings.TrimSpace(x.msg.Text) == t {
			return true
		}
	}
	return false
}

// harmless is an upstream message the cache may lack without having missed
// anything: the real copy of a sent message the cache holds a stand-in for
// (BotArk's events carry it under the reply's id, or not at all), or an
// empty finished placeholder, which BotArk does not relay.
func harmless(up []entry, i int, stand map[string]bool) bool {
	u := up[i]
	if u.msg.Role == "user" {
		return stand[u.msg.ID] || stand["text:"+strings.TrimSpace(u.msg.Text)] || i+1 < len(up) && stand[up[i+1].msg.ID]
	}
	return stand[u.msg.ID] && strings.TrimSpace(u.msg.Text) == "" || strings.TrimSpace(u.msg.Text) == "" && len(u.msg.Tools) == 0 && !u.busy && u.failed == ""
}

// expire gives up on replies older than ItemMaxAge.
func (s *Service) expire(now time.Time) {
	for _, it := range s.pend.pendingOn("", "") {
		if now.Sub(time.UnixMilli(it.At)) > ItemMaxAge {
			s.giveUp(it, fmt.Sprintf("%s 还没回复, 不再跟踪", ItemMaxAge))
		}
	}
}

func (s *Service) giveUp(it item, why string) {
	got, changed, _ := s.pend.update(it.Gateway, it.MessageID, func(x *item) bool {
		if x.State != "pending" {
			return false
		}
		x.State, x.Error, x.SettledAt = "expired", why, time.Now().UnixMilli()
		return true
	})
	if changed {
		s.notify(got.Tok, fmt.Sprintf("云 Agent %s 的 %s (%s) %s; 手动查: hxoa cloud reply %s %s", got.who(), got.MessageID, got.where(), why, got.where(), got.MessageID))
	}
}
