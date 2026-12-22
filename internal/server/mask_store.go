package server

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Mask rules are global: one ordered list in the state file applies to every
// workspace this hxoad serves (projects, home libraries, worker worktrees). It
// lives beside, not inside, the workspaces, so no listing that serialises a
// Workspace can carry it

// maskScanMax is the largest file the alias check reads
const maskScanMax = 16 << 20

// MaskSet is the compiled global rule set shared by every connection; nil when
// there are no rules. A stored set that no longer validates fails closed: every
// agent request is refused
func (s *Store) MaskSet() (*maskSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.maskErr != nil {
		return nil, s.maskErr
	}
	return s.maskSet, nil
}

// MaskRules is a copy of the global rules, for the panel's masked view
func (s *Store) MaskRules() []MaskRule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]MaskRule(nil), s.mask...)
}

// maskRoots are every directory the alias check covers: each workspace's path
// and its worker worktrees (under .hxoa/workers, which the scan itself skips)
func (s *Store) maskRoots() []string {
	s.mu.RLock()
	var paths []string
	for _, w := range s.ws {
		paths = append(paths, w.Path)
	}
	s.mu.RUnlock()
	sort.Strings(paths)
	seen := map[string]bool{}
	var roots []string
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			roots = append(roots, p)
		}
	}
	for _, p := range paths {
		add(p)
		ents, _ := os.ReadDir(filepath.Join(p, ".hxoa", "workers"))
		for _, e := range ents {
			if e.IsDir() {
				add(filepath.Join(p, ".hxoa", "workers", e.Name()))
			}
		}
	}
	return roots
}

// SetMask replaces the global rules after filling missing aliases and checking
// them against the files of every workspace; an empty list turns masking off
func (s *Store) SetMask(rules []MaskRule) ([]MaskRule, error) {
	rules, err := PrepareMask(s.maskRoots(), rules)
	if err != nil {
		return nil, err
	}
	m, _ := compileMask(rules)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mask, s.maskSet, s.maskErr = rules, m, nil
	s.dirty = true
	return rules, s.saveLocked()
}

// PrepareMask fills missing aliases and validates the set against the files under every root
func PrepareMask(roots []string, rules []MaskRule) ([]MaskRule, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	rules, err := fillAliases(rules, func(c []needle) map[string]bool { return scanRoots(roots, c) })
	if err != nil {
		return nil, err
	}
	if _, err := compileMask(rules); err != nil {
		return nil, err
	}
	var al []needle
	for _, r := range rules {
		al = append(al, r.aliasNeedle())
	}
	hit := scanRoots(roots, al)
	for i, r := range rules {
		if hit[r.Alias] {
			how := ""
			if r.ICase {
				how = " (忽略大小写)"
			}
			return nil, errors.New("规则 #" + itoa(i+1) + " 的别名" + how + "已出现在某个工作区的文件或路径里, 回写时无法区分; 换一个别名")
		}
	}
	return rules, nil
}

// scanRoots reports, by text, which candidates occur under any root
func scanRoots(roots []string, cands []needle) map[string]bool {
	hit := map[string]bool{}
	for _, r := range roots {
		var rest []needle
		for _, c := range cands {
			if !hit[c.text] {
				rest = append(rest, c)
			}
		}
		if len(rest) == 0 {
			break
		}
		for c := range scanFor(r, rest) {
			hit[c] = true
		}
	}
	return hit
}

// mergeMaskRules is the global list built from the old per-workspace lists, in
// the order given: an exact duplicate is dropped, and so is a later rule for a
// secret already mapped (the first alias wins); the result is validated as a whole
// by loadMasksLocked
func mergeMaskRules(global []MaskRule, lists ...[]MaskRule) []MaskRule {
	out := append([]MaskRule(nil), global...)
	seen := map[string]bool{}
	for _, r := range out {
		seen[r.Secret] = true
	}
	for _, l := range lists {
		for _, r := range l {
			if !seen[r.Secret] {
				seen[r.Secret] = true
				out = append(out, r)
			}
		}
	}
	return out
}

// loadMasksLocked compiles the stored global rules at startup, folding in the
// per-workspace lists older versions stored (oldest workspace first); it says
// whether it migrated anything, so the caller saves the new shape
func (s *Store) loadMasksLocked(global []MaskRule, legacy map[string][]MaskRule) bool {
	var ids []string
	for id := range legacy {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.ws[ids[i]], s.ws[ids[j]]
		if a != nil && b != nil && !a.Created.Equal(b.Created) {
			return a.Created.Before(b.Created)
		}
		return ids[i] < ids[j]
	})
	var lists [][]MaskRule
	for _, id := range ids {
		lists = append(lists, legacy[id])
	}
	rules := mergeMaskRules(global, lists...)
	if len(rules) == 0 {
		rules = nil
	}
	s.mask, s.maskSet, s.maskErr = rules, nil, nil
	m, err := compileMask(rules)
	if err != nil {
		s.maskErr = errf(proto.CodeDenied, "脱敏规则无效 ("+err.Error()+"), 已拒绝所有请求; 让机主在面板修正")
	} else {
		s.maskSet = m
	}
	return len(legacy) > 0
}

// scanFor reports, by text, which candidates occur in a path name or a text file
// under root, skipping what ls and grep skip; a fold candidate matches any casing
func scanFor(root string, cands []needle) map[string]bool {
	hit := map[string]bool{}
	if len(cands) == 0 {
		return hit
	}
	pats := make([]pattern, len(cands))
	for i, c := range cands {
		pats[i] = c.pattern()
	}
	look := func(b []byte) {
		for i, c := range cands {
			if !hit[c.text] && pats[i].in(b) {
				hit[c.text] = true
			}
		}
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if d.IsDir() && skipDirs[d.Name()] {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(root, p)
		look([]byte(filepath.ToSlash(rel)))
		if !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > maskScanMax {
			return nil
		}
		b, err := os.ReadFile(p)
		if err == nil && !isBinary(b) {
			look(b)
		}
		if len(hit) == len(cands) {
			return filepath.SkipAll
		}
		return nil
	})
	return hit
}

// isBinary is the read endpoint's test: a NUL in the first 8000 bytes or invalid UTF-8
func isBinary(b []byte) bool {
	return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 || !isUTF8(b)
}

func isUTF8(b []byte) bool { return utf8.Valid(b) }
