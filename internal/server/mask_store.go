package server

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Mask rules are global: one ordered list in the state file applies to every
// workspace this hxoad serves (projects, home libraries, worker worktrees). It
// lives beside, not inside, the workspaces, so no listing that serialises a
// Workspace can carry it

// maskScanMax is the largest file the alias scan reads
const maskScanMax = 1 << 20

// maskScanBudget bounds the scan a rule check or save waits for; what it does
// not reach is reported as partial and finished in the background
const maskScanBudget = 800 * time.Millisecond

// maskFoundMax is how many places a check lists
const maskFoundMax = 5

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

// maskRoot is one directory the alias scan covers, with the name the panel shows
type maskRoot struct{ name, path string }

func pathRoots(paths ...string) []maskRoot {
	var out []maskRoot
	for _, p := range paths {
		out = append(out, maskRoot{filepath.Base(p), p})
	}
	return out
}

// maskRoots are every directory the alias scan covers: each workspace's path
// and its worker worktrees (under .hxoa/workers, which the scan itself skips)
func (s *Store) maskRoots() []maskRoot {
	s.mu.RLock()
	var ws []maskRoot
	for _, w := range s.ws {
		ws = append(ws, maskRoot{w.Name, w.Path})
	}
	s.mu.RUnlock()
	sort.Slice(ws, func(i, j int) bool { return ws[i].path < ws[j].path })
	seen := map[string]bool{}
	var roots []maskRoot
	add := func(r maskRoot) {
		if r.path != "" && !seen[r.path] {
			seen[r.path] = true
			roots = append(roots, r)
		}
	}
	for _, w := range ws {
		add(w)
		ents, _ := os.ReadDir(filepath.Join(w.path, ".hxoa", "workers"))
		for _, e := range ents {
			if e.IsDir() {
				add(maskRoot{w.name + " (worker " + e.Name() + ")", filepath.Join(w.path, ".hxoa", "workers", e.Name())})
			}
		}
	}
	return roots
}

// SetMask replaces the global rules after filling missing aliases; an empty
// list turns masking off. An alias already in the workspace is allowed (it
// coexists, see restore); the scan for it is bounded and finished in the background
func (s *Store) SetMask(rules []MaskRule) (*MaskPrep, error) {
	roots := s.maskRoots()
	prep, err := PrepareMask(roots, rules)
	if err != nil {
		return nil, err
	}
	m, _ := compileMask(prep.Rules)
	if m != nil {
		for k, n := range prep.natural {
			m.nat.flag[k].Store(n)
		}
	}
	s.mu.Lock()
	s.mask, s.maskSet, s.maskErr = prep.Rules, m, nil
	s.dirty = true
	err = s.saveLocked()
	s.mu.Unlock()
	if m != nil && prep.Partial {
		go m.scanNatural(roots)
	}
	return prep, err
}

// MaskFound is one place an alias already occurs; line 0 is a path name
type MaskFound struct {
	Rule      int    `json:"rule"`
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
}

// MaskPrep is a checked rule set with where its aliases already occur
type MaskPrep struct {
	Rules   []MaskRule
	Found   []MaskFound
	Partial bool   // the scan ran out of budget; Found may miss places
	natural []bool // per rule: the alias occurs (or could not be ruled out)
}

// PrepareMask fills missing aliases, validates the set, and scans every root
// once, within maskScanBudget, for where the aliases already occur
func PrepareMask(roots []maskRoot, rules []MaskRule) (*MaskPrep, error) {
	if len(rules) == 0 {
		return &MaskPrep{}, nil
	}
	rules, cands, err := drawAliases(rules)
	if err != nil {
		return nil, err
	}
	if _, err := compileMask(rules); err != nil {
		return nil, err
	}
	// one pass: every alias, plus the spare candidates of drawn ones
	var nd []needle
	idx := map[string]int{}
	add := func(n needle) {
		if _, ok := idx[n.text]; !ok {
			idx[n.text] = len(nd)
			nd = append(nd, n)
		}
	}
	for i, r := range rules {
		add(r.aliasNeedle())
		for _, c := range cands[i] {
			add(needle{c, r.ICase})
		}
	}
	report := make([]bool, len(nd))
	for _, r := range rules {
		report[idx[r.Alias]] = true
	}
	sc := scanAliases(roots, nd, report, time.Now().Add(maskScanBudget))
	// a drawn alias: the first candidate not seen, else the first
	picked := append([]MaskRule(nil), rules...)
	for i, cs := range cands {
		for _, c := range cs {
			if !sc.hit[idx[c]] {
				picked[i].Alias = c
				break
			}
		}
	}
	if checkRules(picked) == nil {
		rules = picked
	}
	prep := &MaskPrep{Rules: rules, Partial: !sc.complete}
	view, _ := compileMask(rules) // a found path never shows a secret
	for i, r := range rules {
		k := idx[r.Alias]
		prep.natural = append(prep.natural, sc.hit[k] || !sc.complete)
		for _, h := range sc.hits[k] {
			if len(prep.Found) < maskFoundMax {
				h.Rule = i + 1
				h.Path, h.Workspace = view.OutS(h.Path), view.OutS(h.Workspace)
				prep.Found = append(prep.Found, h)
			}
		}
	}
	return prep, nil
}

type aliasScan struct {
	hit      []bool
	hits     [][]MaskFound // for reported needles, up to maskFoundMax each
	complete bool
}

// scanAliases walks every root once looking for all needles in path names and
// text files (skipping what ls and grep skip, worktrees, binary files and files
// over maskScanMax); it stops at the deadline (zero: none), or once every
// needle is seen and maskFoundMax places of reported needles are listed
func scanAliases(roots []maskRoot, nd []needle, report []bool, deadline time.Time) aliasScan {
	sc := aliasScan{hit: make([]bool, len(nd)), hits: make([][]MaskFound, len(nd))}
	pats := make([]pattern, len(nd))
	for i, n := range nd {
		pats[i] = n.pattern()
	}
	seen, listed := 0, 0
	done := func() bool { return seen == len(nd) && (listed >= maskFoundMax || !anyTrue(report)) }
	look := func(r maskRoot, rel string, b []byte, name bool) {
		for i, p := range pats {
			if sc.hit[i] && (!report[i] || listed >= maskFoundMax) {
				continue
			}
			at := p.mode.index(b, p.text)
			if at < 0 {
				continue
			}
			if !sc.hit[i] {
				sc.hit[i] = true
				seen++
			}
			if report[i] && listed < maskFoundMax {
				line := 0
				if !name {
					line = bytes.Count(b[:at], []byte("\n")) + 1
				}
				sc.hits[i] = append(sc.hits[i], MaskFound{Workspace: r.name, Path: rel, Line: line})
				listed++
			}
		}
	}
	stopped := false
	for _, r := range roots {
		if stopped || len(nd) == 0 {
			break
		}
		n := 0
		_ = filepath.WalkDir(r.path, func(p string, d fs.DirEntry, err error) error {
			if n++; n%64 == 0 && !deadline.IsZero() && time.Now().After(deadline) {
				stopped = true
				return filepath.SkipAll
			}
			if err != nil || p == r.path {
				return nil
			}
			if d.IsDir() && (skipDirs[d.Name()] || maskSkipDirs[d.Name()]) {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(r.path, p)
			rel = filepath.ToSlash(rel)
			look(r, rel, []byte(d.Name()), true)
			if d.Type().IsRegular() {
				if info, err := d.Info(); err == nil && info.Size() <= maskScanMax {
					if b, err := os.ReadFile(p); err == nil && !isBinary(b) {
						look(r, rel, b, false)
					}
				}
			}
			if done() {
				stopped = true
				return filepath.SkipAll
			}
			return nil
		})
	}
	sc.complete = !stopped || seen == len(nd)
	return sc
}

// maskSkipDirs are skipped by the alias scan beside skipDirs: worktrees
var maskSkipDirs = map[string]bool{".wt": true, ".hxoa-wt": true}

func anyTrue(b []bool) bool {
	for _, x := range b {
		if x {
			return true
		}
	}
	return false
}

// scanNatural finishes, without a budget, the natural check of every rule not
// yet seen; a rule a write marked natural meanwhile stays natural
func (m *maskSet) scanNatural(roots []maskRoot) {
	var nd []needle
	var ks []int
	for k, r := range m.rules {
		nd, ks = append(nd, r.aliasNeedle()), append(ks, k)
	}
	sc := scanAliases(roots, nd, make([]bool, len(nd)), time.Time{})
	for i, k := range ks {
		if !sc.hit[i] && !m.nat.touched[k].Load() {
			m.nat.flag[k].Store(false)
		}
	}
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
		s.maskErr = maskErrf(proto.CodeDenied, "脱敏规则无效 ("+err.Error()+"), 已拒绝所有请求; 让机主在面板修正")
	} else {
		s.maskSet = m
		if m != nil {
			// natural until the background scan says otherwise (fails toward literal)
			for k := range m.rules {
				m.nat.flag[k].Store(true)
			}
			go func() { m.scanNatural(s.maskRoots()) }()
		}
	}
	return len(legacy) > 0
}

// isBinary is the read endpoint's test: a NUL in the first 8000 bytes or invalid UTF-8
func isBinary(b []byte) bool {
	return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 || !isUTF8(b)
}

func isUTF8(b []byte) bool { return utf8.Valid(b) }
