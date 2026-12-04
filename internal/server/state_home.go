package server

import (
	"errors"
	"time"
)

// HomeToken returns the token paired with t in its workspace's home repo,
// making one with the same name when needed (or adopting a token of that
// name already there). nil when the workspace has no home repo.
func (s *Store) HomeToken(t *Token) (*Token, *Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.tokenByIDLocked(t.ID)
	if cur == nil {
		return nil, nil, errors.New("令牌不存在")
	}
	w := s.ws[cur.Workspace]
	if w == nil || w.Home == "" || s.ws[w.Home] == nil {
		return nil, nil, nil
	}
	h := s.ws[w.Home]
	if p := s.tokenByIDLocked(cur.Home); p != nil && p.Workspace == h.ID {
		cp, ch := *p, *h
		return &cp, &ch, nil
	}
	var p *Token
	for _, o := range s.tokens {
		if o.Workspace == h.ID && o.Label == cur.Label && !s.pairedElsewhereLocked(o.ID, cur.Workspace) {
			p = o
		}
	}
	if p == nil {
		p = &Token{ID: randHex(4), Secret: "hx_" + randHex(16), Workspace: h.ID, Label: cur.Label, Created: time.Now(), Auto: true}
		s.tokens[p.Secret] = p
	}
	cur.Home = p.ID
	s.dirty = true
	s.saveLocked()
	cp, ch := *p, *h
	return &cp, &ch, nil
}

// pairedElsewhereLocked reports whether a token of another project already
// pairs with home token id, so a second project's same-named connection gets
// its own and the two stay apart in the panel and in observability.
func (s *Store) pairedElsewhereLocked(id, ws string) bool {
	for _, t := range s.tokens {
		if t.Home == id && t.Workspace != ws {
			return true
		}
	}
	return false
}

func (s *Store) tokenByIDLocked(id string) *Token {
	if id == "" {
		return nil
	}
	for _, t := range s.tokens {
		if t.ID == id {
			return t
		}
	}
	return nil
}
