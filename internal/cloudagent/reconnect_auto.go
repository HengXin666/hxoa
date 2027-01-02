package cloudagent

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Automatic reconnect defaults; the config overrides them and tests shorten them.
var (
	ReconnectAfter    = 15 * time.Minute // a pending reply this quiet, its turn over, gets its prompt again
	ReconnectCooldown = 60 * time.Minute // at most one automatic reconnect per link this often
)

// ReconnectTimes is how quiet a session must be and how long between two
// automatic reconnects; either 0 means automatic reconnect is off.
func (s *Store) ReconnectTimes() (after, cooldown time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	after, cooldown = ReconnectAfter, ReconnectCooldown
	if v := s.cfg.ReconnectAfterMin; v != nil {
		after = time.Duration(max(*v, 0)) * time.Minute
	}
	if v := s.cfg.ReconnectCooldownMin; v != nil {
		cooldown = time.Duration(max(*v, 0)) * time.Minute
	}
	return after, cooldown
}

// ReconnectConfig is the automatic reconnect setting in minutes; nil is the default.
type ReconnectConfig struct {
	AfterMin    *int `json:"reconnect_after_min"`
	CooldownMin *int `json:"reconnect_cooldown_min"`
}

// Reconnect is the saved setting.
func (s *Store) Reconnect() ReconnectConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ReconnectConfig{AfterMin: s.cfg.ReconnectAfterMin, CooldownMin: s.cfg.ReconnectCooldownMin}
}

// SetReconnect saves the setting; a nil field stays as it is, a negative one goes back to the default.
func (s *Store) SetReconnect(c ReconnectConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := func(dst **int, v *int) {
		switch {
		case v == nil:
		case *v < 0:
			*dst = nil
		default:
			n := *v
			*dst = &n
		}
	}
	set(&s.cfg.ReconnectAfterMin, c.AfterMin)
	set(&s.cfg.ReconnectCooldownMin, c.CooldownMin)
	return s.saveLocked()
}

// autoReconnect re-sends the prompt of a linked session whose reply is
// pending, whose agent made no hxoa call and whose session changed in no
// way for ReconnectAfter, whose turn upstream is over and whose upstream
// read shows no reply; once per ReconnectCooldown per link.
func (s *Service) autoReconnect(now time.Time) {
	after, cooldown := s.Store.ReconnectTimes()
	if after <= 0 || cooldown <= 0 || s.Reprompt == nil {
		return
	}
	type cand struct{ gw, key, tok, agent string }
	var due []cand
	p := s.pend
	p.mu.Lock()
	for _, l := range p.links {
		var newest int64
		pending, waiting := false, false
		for _, x := range p.items {
			if x.Gateway != l.Gateway || x.key() != l.Key || x.State != "pending" {
				continue
			}
			if x.Connecting != 0 {
				waiting = true
			}
			pending = true
			newest = max(newest, x.At)
		}
		if !pending || waiting {
			continue
		}
		if id, nl := p.linkLocked(l.Gateway, l.Key); nl != l || id == "" {
			continue // an older link of a session reconnected before
		}
		last := max(l.Progress.LastAt, l.Seen, l.ReconAt, newest)
		if now.Sub(time.UnixMilli(last)) < after || l.AutoAt != 0 && now.Sub(time.UnixMilli(l.AutoAt)) < cooldown {
			continue
		}
		due = append(due, cand{l.Gateway, l.Key, l.Tok, l.Agent})
	}
	p.mu.Unlock()
	for _, c := range due {
		g, err := s.Store.Lookup(c.gw)
		if err != nil || g.ID != c.gw {
			continue
		}
		h := s.hubFor(g)
		ctx, cancel := context.WithTimeout(context.Background(), Timeout)
		_, err = s.recheck(ctx, h, c.key)
		cancel()
		if err != nil || s.pend.newestPending(c.gw, c.key) == nil {
			continue // upstream unreadable, or it shows every reply in
		}
		if !s.turnOver(h, c.key) {
			continue
		}
		acc, sess, _ := strings.Cut(c.key, "/")
		t := Target{Gateway: g, Account: acc, Session: sess}
		ctx, cancel = context.WithTimeout(context.Background(), Timeout)
		r, err := s.Reconnect(ctx, t, "", true)
		cancel()
		who := fmt.Sprintf("云 Agent %s (%s)", firstOf(c.agent, "云 Agent"), c.key)
		if err != nil {
			s.markAuto(c.gw, c.key, now) // no retry every tick
			s.notify(c.tok, who+" 自动重接失败: "+clip(oneLine(err.Error()), 120)+"; 手动 hxoa cloud reconnect "+c.key)
			continue
		}
		s.notify(c.tok, who+" 已自动重接: "+r.Line()+"; 看进度 hxoa cloud status "+c.key)
		s.touched(c.gw, c.key)
	}
}

// markAuto stamps an automatic attempt on a session's link.
func (s *Service) markAuto(gw, key string, now time.Time) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, l := p.linkLocked(gw, key); l != nil {
		l.AutoAt = now.UnixMilli()
		p.saveLocked()
	}
}

// turnOver reports the session's turn upstream has ended: BotArk reports no
// activity in it, and no message in it still runs a tool or the job. A
// message that says it runs but has not changed for ActivityStale no longer
// holds the turn open, as a recycled container never finishes it.
func (s *Service) turnOver(h *hub, key string) bool {
	if h.busyIn(key) {
		return false
	}
	list, fresh := h.cached(key)
	if !fresh {
		acc, sess, _ := strings.Cut(key, "/")
		ctx, cancel := context.WithTimeout(context.Background(), Timeout)
		var err error
		list, err = h.messages(ctx, acc, sess)
		cancel()
		if err != nil {
			return false
		}
	}
	for _, e := range list {
		if e.busy && !e.seen.IsZero() && time.Since(e.seen) < ActivityStale {
			return false
		}
	}
	return true
}
