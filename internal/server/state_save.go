package server

import (
	"encoding/json"
	"os"
	"sort"
	"time"
)

func (s *Store) flushLoop() {
	for range time.Tick(5 * time.Second) {
		s.mu.Lock()
		if s.dirty {
			s.saveLocked()
		}
		s.mu.Unlock()
	}
}

func (s *Store) saveLocked() error {
	tc := s.tunnel
	f := stateFile{Tunnel: &tc}
	if s.update != (UpdateConfig{}) {
		uc := s.update
		f.Update = &uc
	}
	if s.baseline.Cutoff != nil || s.baseline.Locked {
		b := s.baseline
		f.Observe = &b
	}
	if s.push.URL != "" {
		pc := s.push
		f.Push = &pc
	}
	if len(s.monitor.Hidden)+len(s.monitor.Restored) > 0 || s.monitor.DoneHideMin > 0 || s.monitor.IdleArchiveMin > 0 {
		m := s.monitor
		f.Monitor = &m
	}
	if len(s.tasks) > 0 {
		f.PstackTasks = s.tasks
	}
	if len(s.mask) > 0 {
		f.Mask = s.mask
	}
	if len(s.disguise) > 0 {
		f.GitDisguise = s.disguise
	}
	if time.Now().Before(s.strictTo) {
		u := s.strictTo
		f.StrictUntil = &u
	}
	if s.recycle != (RecycleConfig{}) {
		rc := s.recycle
		f.Recycle = &rc
	}
	for _, w := range s.ws {
		f.Workspaces = append(f.Workspaces, w)
	}
	for _, t := range s.tokens {
		f.Tokens = append(f.Tokens, t)
	}
	for _, a := range s.admins {
		f.Admins = append(f.Admins, a)
	}
	sort.Slice(f.Admins, func(i, j int) bool { return f.Admins[i].Created.Before(f.Admins[j].Created) })
	sort.Slice(f.Workspaces, func(i, j int) bool { return f.Workspaces[i].Created.Before(f.Workspaces[j].Created) })
	sort.Slice(f.Tokens, func(i, j int) bool { return f.Tokens[i].Created.Before(f.Tokens[j].Created) })
	raw, _ := json.MarshalIndent(f, "", "  ")
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	s.dirty = false
	return os.Rename(tmp, s.path)
}
