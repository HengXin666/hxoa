package cloudagent

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// A new session that gets a workspace opens with two messages: the minted
// token's connection prompt alone, then the task, prefixed with TaskLead.
// The task goes out once the agent connects (hxoad sees the token
// authenticate for the first time), or when the prompt's turn ends without
// that, or after HandoffAfter, whichever comes first, and only once: the
// state lives in the followed item, so a restart neither loses nor repeats
// it. Until then the caller follows a stand-in id (StandIn), which keeps
// naming the task message after it has gone out.

// TaskLead opens the second message.
const TaskLead = "连上我的本地工作区之后再做:"

// HandoffAfter is how long the task waits for the agent to connect; tests shorten it.
var HandoffAfter = 10 * time.Minute

// Now is the clock the handoff goes by; tests move it.
var Now = time.Now

// handoffTries is how many failed posts of the task make the item fail.
const handoffTries = 3

// StandIn is the id a new session answers with while its task waits.
func StandIn(initID string) string { return "task-" + canon(initID) }

// handoff is the part of a followed item that waits to send the task.
type handoff struct {
	Task    string `json:"task,omitempty"`    // the second message, sent once
	InitID  string `json:"init_id,omitempty"` // the connection prompt's message id
	Alias   string `json:"alias,omitempty"`   // the stand-in id, after the task went out
	Due     string `json:"due,omitempty"`     // why the task is to go out now: connected, init-done or timeout
	Sending bool   `json:"sending,omitempty"` // a post was under way; after a restart upstream is checked first
	Tries   int    `json:"tries,omitempty"`
	// a reconnect's resume names the message it picks up again
	ResumeOf    string `json:"resume_of,omitempty"`
	ResumeTitle string `json:"resume_title,omitempty"`
	// Superseded is a message a reconnect's resume took over; it claims no reply
	Superseded bool `json:"superseded,omitempty"`
	// Was is the ids it followed before its corrections (stuck.go); Correcting
	// is set while Fix goes out
	Was        []string `json:"was,omitempty"`
	Correcting bool     `json:"correcting,omitempty"`
	Fix        *fixing  `json:"fix,omitempty"`
}

// is reports mid naming the item: its message id, its stand-in or a message
// it followed before a correction.
func (it *item) is(mid string) bool {
	if mid == "" {
		return false
	}
	for _, w := range it.Was {
		if w == mid {
			return true
		}
	}
	return it.MessageID == mid || it.Alias == mid
}

// TaskText is the second message for task.
func TaskText(task string) string { return TaskLead + Joiner + strings.TrimSpace(task) }

// Connected is called on every authenticated hxoa call; the first one with
// a token minted for a new session sends that session's task.
func (s *Service) Connected(tokenID string) {
	p := s.pend
	p.mu.Lock()
	l := p.links[tokenID]
	if l == nil || l.Seen != 0 {
		p.mu.Unlock()
		return
	}
	l.Seen = Now().UnixMilli()
	var due []item
	for _, x := range p.items {
		if x.TokenID == tokenID && x.Connecting != 0 {
			due = append(due, *x)
		}
	}
	p.saveLocked()
	p.mu.Unlock()
	for _, it := range due {
		s.due(it.Gateway, it.MessageID, "connected")
	}
}

// seen reports the token having authenticated already.
func (p *pendStore) seen(tokenID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.links[tokenID]
	return l != nil && l.Seen != 0
}

// due marks a waiting task to go out for why and posts it; a second trigger does nothing.
func (s *Service) due(gw, mid, why string) {
	_, changed, _ := s.pend.update(gw, mid, func(x *item) bool {
		if x.Connecting == 0 || x.Due != "" {
			return false
		}
		x.Due = why
		return true
	})
	if changed {
		go s.postTask(gw, mid)
	}
}

// handoffs moves waiting tasks along on each tick: the timeout, a post that
// failed or was cut short by a restart.
func (s *Service) handoffs(now time.Time) {
	for _, it := range s.pend.pendingOn("", "") {
		switch {
		case it.Connecting == 0:
		case it.Due == "":
			if now.Sub(time.UnixMilli(it.Connecting)) >= HandoffAfter {
				s.due(it.Gateway, it.MessageID, "timeout")
			}
		case !s.pend.isPosting(it.Gateway, it.MessageID):
			go s.postTask(it.Gateway, it.MessageID)
		}
	}
}

func (p *pendStore) isPosting(gw, mid string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.posting[gw+" "+mid]
}

// postTask sends a due task once; with Sending left over from a restart it
// first looks upstream for the task and adopts it when it is there.
func (s *Service) postTask(gw, mid string) {
	p := s.pend
	key := gw + " " + mid
	p.mu.Lock()
	var it item
	for _, x := range p.items {
		if x.Gateway == gw && x.MessageID == mid {
			it = *x
		}
	}
	if it.MessageID == "" || it.Connecting == 0 || it.Due == "" || p.posting[key] {
		p.mu.Unlock()
		return
	}
	p.posting[key] = true
	resumed := it.Sending
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.posting, key)
		p.mu.Unlock()
	}()
	h, err := s.hubByID(gw)
	if err != nil {
		s.giveUp(it, "网关已删除")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	k := it.key()
	if resumed {
		if id := s.findTask(ctx, h, it); id != "" {
			s.taskSent(h, it, id, -1)
			return
		}
	}
	p.update(gw, mid, func(x *item) bool { x.Sending = true; return true })
	mark, done := h.mark(k)
	got, err := h.client().PostProject(ctx, it.Account, it.Session, it.Task)
	done()
	if err == nil && canon(got.messageID) == "" {
		err = fmt.Errorf("云端没有返回 message_id")
	}
	if err != nil {
		err = upstreamErr(err, it.Account, "发任务消息")
		failed, _, _ := p.update(gw, mid, func(x *item) bool {
			x.Sending = false
			x.Tries++
			if x.Tries >= handoffTries {
				x.State, x.Error, x.SettledAt, x.Connecting = "failed", "任务消息发不出去: "+Redact(err.Error()), Now().UnixMilli(), 0
			}
			return true
		})
		if failed.State == "failed" {
			s.notify(failed.Tok, settledNotice(failed))
		}
		return
	}
	s.taskSent(h, it, got.messageID, mark)
}

// findTask is the id of the task message upstream, "" when it never went out.
func (s *Service) findTask(ctx context.Context, h *hub, it item) string {
	rows, err := h.client().Messages(ctx, it.Account, it.Session, CacheDepth)
	if err != nil {
		return ""
	}
	want := strings.TrimSpace(Redact(it.Task))
	for _, e := range order(normalizeAll(rows)) {
		if e.msg.Role == "user" && strings.TrimSpace(e.msg.Text) == want && e.msg.ID != canon(it.InitID) {
			return e.msg.ID
		}
	}
	return ""
}

// taskSent makes the item follow the task message, under its real id with
// the stand-in kept as an alias.
func (s *Service) taskSent(h *hub, it item, id string, mark int) {
	id = canon(id)
	h.sent(it.key(), id, it.Task, mark)
	now := Now()
	s.pend.update(it.Gateway, it.MessageID, func(x *item) bool {
		if x.Connecting == 0 {
			return false
		}
		x.Alias, x.MessageID = x.MessageID, id
		x.Connecting, x.Sending, x.Tries = 0, false, 0
		x.At, x.checked = now.UnixMilli(), now
		return true
	})
	s.settle(h, it.key())
}

// initDone sends a waiting task whose connection prompt's turn has ended.
func (s *Service) initDone(h *hub, k string, list []entry, it item) {
	o := s.outcome(h.g.ID, k, list, it.InitID)
	if o.Pending {
		if !o.until.IsZero() {
			h.settleAt(k, o.until)
		}
		return
	}
	s.due(it.Gateway, it.MessageID, "init-done")
}

// resolve is the message id mid stands for, and its item when it is one
// whose task still waits.
func (p *pendStore) resolve(gw, mid string) (string, *item) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, x := range p.items {
		if x.Gateway == gw && x.is(mid) {
			if x.Connecting != 0 {
				c := *x
				return x.MessageID, &c
			}
			return x.MessageID, nil
		}
	}
	return mid, nil
}
