package cloudagent

import (
	"sort"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// MaxDepth is how deep dispatches chain: A (0) dispatches B (1), B C (2), C D (3).
const MaxDepth = 3

// Depth is how many dispatches down a token's agent is; 0 for one nobody dispatched.
func (s *Service) Depth(tokID string) int {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.depthLocked(tokID)
}

func (p *pendStore) depthLocked(tokID string) int {
	l := p.links[tokID]
	if l == nil {
		return 0
	}
	return max(l.Depth, 1)
}

// Owns reports a session tok sent to; account "" or gw "" match any.
func (s *Service) Owns(tok, gw, account, session string) bool {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, x := range p.items {
		if x.Tok == tok && x.Session == session && (gw == "" || x.Gateway == gw) && (account == "" || x.Account == account) {
			return true
		}
	}
	return false
}

// childrenLocked is one line per agent the token tokID dispatched, newest first.
func (p *pendStore) childrenLocked(tokID string, now time.Time) []proto.CloudChild {
	var out []proto.CloudChild
	var at []int64
	for _, l := range p.links {
		if l.Tok != tokID {
			continue
		}
		c := proto.CloudChild{Agent: l.Agent, Session: l.Key, Line: l.Progress.Line(now)}
		var last int64
		for _, x := range p.items {
			if x.Tok == tokID && x.Gateway == l.Gateway && x.key() == l.Key && x.At >= last {
				last, c.State = x.At, x.State
			}
		}
		out = append(out, c)
		at = append(at, last)
	}
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return at[idx[a]] > at[idx[b]] })
	sorted := make([]proto.CloudChild, len(out))
	for i, j := range idx {
		sorted[i] = out[j]
	}
	return sorted
}

// withChildren puts the dispatched agent's own children on the newest item per minted token.
func (s *Service) withChildren(items []proto.CloudItem) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	seen := map[string]bool{}
	for i := range items {
		id := items[i].TokenID
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		items[i].Children = p.childrenLocked(id, time.Now())
	}
}

// progressOf is a copy of the progress of a session's dispatched agent, nil when none.
func (s *Service) progressOf(gw, key string) *proto.CloudProgress {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.links {
		if l.Gateway == gw && l.Key == key {
			c := l.Progress
			c.Plan = append([]proto.CloudStep(nil), l.Progress.Plan...)
			return &c
		}
	}
	return nil
}
