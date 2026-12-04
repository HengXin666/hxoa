package server

import "path/filepath"

func (s *Store) Tunnel() TunnelConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.tunnel
}

func (s *Store) SetTunnel(c TunnelConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tunnel = c
	s.dirty = true
	s.saveLocked()
}

// UpdateConfig returns how the panel updates hxoad.
func (s *Store) UpdateConfig() UpdateConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.update
}

func (s *Store) SetUpdateConfig(c UpdateConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.update = c
	s.dirty = true
	return s.saveLocked()
}

// DataDir is where state, logs and a downloaded cloudflared live.
func (s *Store) DataDir() string { return filepath.Dir(s.path) }

// SetCheck records the last commit gate of a connection.
func (s *Store) SetCheck(id string, c *CheckState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tok := range s.tokens {
		if tok.ID == id {
			tok.Check = c
			s.dirty = true
			return
		}
	}
}
