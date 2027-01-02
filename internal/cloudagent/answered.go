package cloudagent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// A pending item can stay pending after its reply came: the event stream
// missed the reply's end, or an earlier send claimed it. Before a reconnect
// re-sends anything, the session is read upstream again and what it shows
// answered settles instead.

// coverLocked settles the pending items of x's session followed before x
// (p.items is in the order they were added), now that x has a reply; it
// returns those whose sender has no wait open to see it. The caller holds p.mu.
func (p *pendStore) coverLocked(x *item) []item {
	var out []item
	now := Now().UnixMilli()
	for _, y := range p.items {
		if y == x {
			break
		}
		if y.Gateway != x.Gateway || y.key() != x.key() || y.State != "pending" || y.Connecting != 0 {
			continue
		}
		y.State, y.SettledAt = "replied", now
		y.SettledBy, y.CoveredBy = proto.SettledCovered, firstOf(x.Alias, x.MessageID)
		if p.waiting[y.Tok] == 0 {
			out = append(out, *y)
		}
	}
	return out
}

func (s *Service) coveredNotice(it item) {
	s.notify(it.Tok, fmt.Sprintf("云 Agent %s 的 %s (%s) 不再等: 之后发的 %s 已回复, 算作覆盖; hxoa cloud reply %s %s 看全文", it.who(), it.MessageID, it.where(), it.CoveredBy, it.where(), it.CoveredBy))
}

// recheck reads session key upstream, past the cache, and settles the
// pending items it shows answered; it returns their ids.
func (s *Service) recheck(ctx context.Context, h *hub, key string) ([]string, error) {
	acc, sess, _ := strings.Cut(key, "/")
	h.mu.Lock()
	h.stats.Upstream["recheck"]++
	h.mu.Unlock()
	rows, err := h.client().Messages(ctx, acc, sess, CacheDepth)
	if err != nil {
		return nil, err
	}
	up := order(normalizeAll(rows))
	h.refill(key, up)
	var out []string
	for _, it := range s.pend.pendingOn(h.g.ID, key) {
		if it.Connecting != 0 {
			continue
		}
		o, ok := s.answeredIn(h.g.ID, key, up, it)
		if !ok {
			continue
		}
		got, changed, taken := s.pend.update(h.g.ID, it.MessageID, func(x *item) bool {
			if x.State != "pending" {
				return false
			}
			x.State, x.SettledAt, x.SettledBy = "replied", Now().UnixMilli(), proto.SettledAnswered
			if o.Reply != nil {
				x.Reply = clip(o.Reply.Text, 200)
			}
			if o.Failed != "" {
				x.State, x.Error = "failed", o.Failed
			}
			return true
		})
		if changed {
			out = append(out, got.MessageID)
			if !taken {
				s.notify(got.Tok, settledNotice(got))
			}
		}
	}
	return out, nil
}

// answeredIn reports upstream list up answering it: its own turn has ended,
// or a finished assistant message follows it or a later send of the same session.
func (s *Service) answeredIn(gw, key string, up []entry, it item) (Outcome, bool) {
	o := outcomeOf(up, it.MessageID, s.pend.tracked(gw, key), turnState{now: time.Now()})
	if o.Reply != nil && !o.Pending {
		return o, true
	}
	ids := s.pend.sentSince(gw, key, it)
	from := -1
	for i, e := range up {
		if ids[e.msg.ID] {
			from = i
			break
		}
	}
	if from < 0 {
		return Outcome{}, false
	}
	var last *entry
	for i := from; i < len(up); i++ {
		e := up[i]
		if e.msg.Role != "assistant" || e.local {
			continue
		}
		if e.busy {
			return Outcome{}, false // a turn still runs
		}
		if strings.TrimSpace(e.msg.Text) != "" || len(e.msg.Tools) > 0 || e.failed != "" {
			last = &up[i]
		}
	}
	if last == nil {
		return Outcome{}, false
	}
	m := last.msg
	return Outcome{Reply: &m, Failed: last.failed}, true
}

// sentSince is the ids of it and of every send in its session after it.
func (p *pendStore) sentSince(gw, key string, it item) map[string]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]bool{}
	for _, x := range p.items {
		if x.Gateway != gw || x.key() != key || x.At < it.At {
			continue
		}
		for _, id := range append([]string{x.MessageID, x.Alias, x.InitID}, x.Was...) {
			if id != "" && !strings.HasPrefix(id, "task-") {
				out[canon(id)] = true
			}
		}
	}
	return out
}

// refill puts an upstream read of k into the cache, so reply reads see it.
func (h *hub) refill(k string, up []entry) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.sess[k]
	if e == nil || e.filling {
		return
	}
	stamp(up, e.list, time.Now())
	e.list, e.fetched = clone(up), time.Now()
	h.notifyLocked()
}

// Forget settles one of tok's followed items by hand; mid may be its stand-in.
func (s *Service) Forget(tok, mid string) (proto.CloudItem, error) {
	mid = canon(strings.TrimSpace(mid))
	if mid == "" {
		return proto.CloudItem{}, badRequest("要给 message_id")
	}
	mine, other := s.pend.owner("", mid, tok)
	if mine == nil {
		if other {
			return proto.CloudItem{}, notFound("message_id " + mid + " 不是本令牌发出的, 只能 forget 自己的 (hxoa cloud status 列出)")
		}
		return proto.CloudItem{}, notFound("没有在跟踪 message_id " + mid + " (hxoa cloud status 列出)")
	}
	got, _, _ := s.pend.update(mine.Gateway, mid, func(x *item) bool {
		if x.State != "pending" {
			return false
		}
		x.State, x.SettledAt, x.SettledBy, x.Connecting = "expired", Now().UnixMilli(), proto.SettledForgotten, 0
		x.Error = "手动 forget, 不再等回复"
		return true
	})
	return got.CloudItem, nil
}

// newestPending is a copy of the newest pending item of a session that is not waiting to connect, nil when none.
func (p *pendStore) newestPending(gw, key string) *item {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out *item
	for _, x := range p.items {
		if x.Gateway == gw && x.key() == key && x.State == "pending" && x.Connecting == 0 && (out == nil || x.At > out.At) {
			c := *x
			out = &c
		}
	}
	return out
}
