package server

import (
	"errors"
	"sort"
	"strings"
)

// A connection token can be narrowed: Paths keeps it to some directories of
// its workspace, RO keeps it from changing anything. Both are enforced by
// scopeGate (scope_gate.go) on every agent request.

const maxScopePaths = 32

// normPaths cleans scope prefixes: workspace-relative, no "..", no
// duplicates, none inside another. An empty list (or one naming the root)
// means the whole workspace and comes back nil.
func normPaths(in []string) ([]string, error) {
	if len(in) > maxScopePaths {
		return nil, errors.New("目录前缀最多 32 个")
	}
	var out []string
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		for _, seg := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
			if seg == ".." {
				return nil, errors.New("目录前缀里不能有 ..: " + p)
			}
		}
		c := cleanRel(p)
		if c == "" {
			return nil, nil // the root: everything
		}
		out = append(out, c)
	}
	sort.Strings(out)
	var keep []string
	for _, p := range out {
		if n := len(keep); n > 0 && (keep[n-1] == p || strings.HasPrefix(p, keep[n-1]+"/")) {
			continue
		}
		keep = append(keep, p)
	}
	return keep, nil
}

// SetTokenScope changes a connection's paths and / or read-only flag; a nil
// argument leaves that part alone.
func (s *Store) SetTokenScope(id string, paths *[]string, ro *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tokenByIDLocked(id)
	if t == nil {
		return errors.New("令牌不存在")
	}
	if paths != nil {
		t.Paths = append([]string(nil), (*paths)...)
		if len(t.Paths) == 0 {
			t.Paths = nil
		}
	}
	if ro != nil {
		t.RO = *ro
	}
	s.dirty = true
	return s.saveLocked()
}

// TokenPublic is a token without its secret, for anything that leaves the
// machine (remote admin, pushes): the outer Secret shadows the token's and
// stays empty, so it is never encoded.
type TokenPublic struct {
	Token
	Secret string `json:"secret,omitempty"`
}

func tokenPublic(t *Token) *TokenPublic {
	if t == nil {
		return nil
	}
	return &TokenPublic{Token: *t}
}
