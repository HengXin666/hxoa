package cloudagent

import (
	"fmt"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Link records that token tokenID was minted for a cloud agent the sender
// tok dispatched to session key on gateway gw, with scope sc; such tokens
// are minted temporary, so the link starts Temped.
func (s *Service) Link(tokenID, tok, gw, key, agent string, sc LinkScope) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	p.links[tokenID] = &link{Tok: tok, Gateway: gw, Key: key, Agent: agent, Depth: p.depthLocked(tok) + 1,
		WS: sc.WS, Paths: sc.Paths, RO: sc.RO, At: Now().UnixMilli(), Temped: true}
	p.saveLocked()
}

// unlink forgets a link whose session never got its prompt.
func (s *Service) unlink(tokenID string) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.links, tokenID)
	p.saveLocked()
}

// TempLinks calls fn once for each linked token not yet made temporary,
// and remembers the ones fn reports done.
func (s *Service) TempLinks(fn func(tokenID string) bool) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, l := range p.links {
		if !l.Temped && fn(id) {
			l.Temped = true
			p.dirty = true
		}
	}
	if p.dirty {
		p.saveLocked()
	}
}

// Linked reports a token minted for a dispatched cloud agent.
func (s *Service) Linked(tokenID string) bool {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.links[tokenID] != nil
}

// progress changes a link's progress and returns a copy, nil when unlinked.
func (s *Service) progress(tokenID string, fn func(*link)) *link {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.links[tokenID]
	if l == nil {
		return nil
	}
	fn(l)
	p.dirty = true
	c := *l
	c.Progress.Plan = append([]proto.CloudStep(nil), l.Progress.Plan...)
	c.Ops = append([]opRec(nil), l.Ops...)
	return &c
}

// NoteOp records one hxoa call of a dispatched agent, errText "" when it
// worked; a stalled one is no longer.
func (s *Service) NoteOp(tokenID, op, target, errText string) {
	s.progress(tokenID, func(l *link) {
		now := Now().UnixMilli()
		l.Progress.LastOp = clip(oneLine(strings.TrimSpace(op+" "+target)), 80)
		l.Progress.LastAt = now
		l.Progress.Stalled = false
		r := opRec{Op: clip(oneLine(strings.TrimSpace(op+" "+target)), 120), Err: clip(oneLine(Redact(errText)), 300), At: now}
		l.Ops = append(l.Ops, r)
		if n := len(l.Ops) - maxOps; n > 0 {
			l.Ops = append([]opRec(nil), l.Ops[n:]...)
		}
	})
}

// NotePlan records a dispatched agent's plan and tells its dispatcher, so a
// misunderstanding can be corrected before the work is done.
func (s *Service) NotePlan(tokenID string, steps []proto.CloudStep) {
	l := s.progress(tokenID, func(l *link) {
		l.Progress.Plan, l.Progress.Current = steps, ""
	})
	if l == nil {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "云 Agent %s (%s) 定了计划:", firstOf(l.Agent, "云 Agent"), l.Key)
	for _, st := range steps {
		fmt.Fprintf(&b, "\n  %s %s", st.ID, st.Title)
	}
	fmt.Fprintf(&b, "\n理解有偏差就现在纠正: hxoa cloud send %s \"...\"", l.Key)
	s.notify(l.Tok, b.String())
	s.touched(l.Gateway, l.Key)
}

// NoteStep records a plan item starting, done or blocked and tells the dispatcher.
func (s *Service) NoteStep(tokenID, id, status, note string) {
	title := id
	l := s.progress(tokenID, func(l *link) {
		for i := range l.Progress.Plan {
			if l.Progress.Plan[i].ID == id {
				l.Progress.Plan[i].Status = status
				title = id + " " + l.Progress.Plan[i].Title
			}
		}
		switch {
		case status == "start":
			l.Progress.Current = id
		case l.Progress.Current == id:
			l.Progress.Current = ""
		}
	})
	if l == nil {
		return
	}
	msg := fmt.Sprintf("云 Agent %s (%s) %s %s", firstOf(l.Agent, "云 Agent"), l.Key, stepMark(status), title)
	if status != "start" && note != "" && note != status {
		msg += ": " + clip(oneLine(note), 80)
	}
	s.notify(l.Tok, msg)
	s.touched(l.Gateway, l.Key)
}

func stepMark(status string) string {
	switch status {
	case "done":
		return "✓"
	case "blocked":
		return "卡住"
	}
	return "▶"
}

// touched wakes waiters and watchers of a session whose agent made progress.
func (s *Service) touched(gw, key string) {
	s.pend.mu.Lock()
	s.pend.notifyLocked()
	s.pend.mu.Unlock()
	s.mu.Lock()
	h := s.hubs[gw]
	s.mu.Unlock()
	if h != nil {
		h.mu.Lock()
		h.notifyLocked()
		h.mu.Unlock()
	}
	for _, fn := range s.watchers() {
		fn(gw, key)
	}
}

// stalls tells a dispatcher once per quiet spell when its agent's reply is
// pending and the agent made no hxoa call for StallAfter.
func (s *Service) stalls(now time.Time) {
	p := s.pend
	type note struct{ tok, msg string }
	var out []note
	p.mu.Lock()
	for id, l := range p.links {
		if l.Progress.Stalled {
			continue
		}
		var it *item
		for _, x := range p.items {
			if x.TokenID == id && x.State == "pending" && x.Connecting == 0 && (it == nil || x.At > it.At) {
				it = x
			}
		}
		if it == nil {
			continue
		}
		last := max(l.Progress.LastAt, it.At)
		if now.Sub(time.UnixMilli(last)) < StallAfter {
			continue
		}
		l.Progress.Stalled, p.dirty = true, true
		msg := fmt.Sprintf("云 Agent %s (%s) 可能卡住: %s 没有 hxoa 操作", firstOf(l.Agent, "云 Agent"), l.Key, now.Sub(time.UnixMilli(last)).Round(time.Second))
		if l.Progress.LastOp != "" {
			msg += ", 最后是 " + l.Progress.LastOp
		}
		msg += "; 看进度 hxoa cloud status " + l.Key + ", 催一下 hxoa cloud send " + l.Key + " \"...\""
		out = append(out, note{l.Tok, msg})
	}
	if p.dirty {
		p.saveLocked()
	}
	p.mu.Unlock()
	for _, n := range out {
		s.notify(n.tok, n.msg)
	}
}

// progressText is one line on a session's dispatched agent, "" when none.
func (s *Service) progressText(gw, key string) string {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.links {
		if l.Gateway == gw && l.Key == key {
			return l.Progress.Line(time.Now())
		}
	}
	return ""
}
