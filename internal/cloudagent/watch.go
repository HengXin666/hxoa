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
)

// notify queues msg for a sender's next call.
func (s *Service) notify(tok, msg string) {
	if s.Notify != nil && tok != "" {
		s.Notify(tok, Redact(msg))
	}
}

// settle moves the pending items of one session along with the cache.
func (s *Service) settle(h *hub, k string) {
	list, _ := h.cached(k)
	for _, it := range s.pend.pendingOn(h.g.ID, k) {
		o := s.outcome(h.g.ID, k, list, it.MessageID)
		if o.Pending {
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
		if changed && !taken {
			s.notify(got.Tok, settledNotice(got))
		}
	}
	for _, fn := range s.watchers() {
		fn(h.g.ID, k)
	}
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
	return fmt.Sprintf("云 Agent %s 回复了 %s (%s): %s; hxoa cloud reply %s %s 看全文", it.who(), it.MessageID, it.where(), clip(oneLine(it.Reply), 80), it.where(), it.MessageID)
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
		s.tick(time.Now())
	}
}

func (s *Service) tick(now time.Time) {
	s.pend.prune(now)
	s.expire(now)
	s.stalls(now)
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
	for _, c := range cached {
		by[c.msg.ID] = c
	}
	from := 0
	if len(cached) > 0 {
		from = len(up)
		for i, u := range up {
			if _, ok := by[u.msg.ID]; ok {
				from = i
				break
			}
		}
	}
	for _, u := range up[from:] {
		c, ok := by[u.msg.ID]
		switch {
		case !ok:
			return "漏了消息 " + u.msg.ID
		case c.msg.Role != u.msg.Role:
			return "消息 " + u.msg.ID + " 的角色不同"
		case c.busy && !u.busy:
			return "回复 " + u.msg.ID + " 已完成, 事件流没报"
		case !c.busy && !u.busy && c.msg.Text != u.msg.Text:
			return "回复 " + u.msg.ID + " 的内容不同"
		}
	}
	if len(cached) > 0 && from == len(up) && len(up) > 0 {
		return "缓存与上游没有共同的消息"
	}
	return ""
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
