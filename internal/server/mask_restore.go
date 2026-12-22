package server

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Inbound file content is restored three ways (issue #85): R is the real file,
// A = Out(R) is what the AI saw (same length, offsets agree byte for byte) and
// N is what the AI sent back. A diff of A against N decides every byte of the
// result: a stretch equal in A and N takes the bytes of R at that place (so the
// secrets and the aliases that were already in the file come back exactly);
// a stretch the AI inserted or changed lands as N wrote it, literally. The AI
// can therefore never make a new secret, and nothing already there is
// reinterpreted. The result must map back to exactly N (Out(result) == N),
// otherwise the write is refused, and the secret-count gate still runs after.

// restoreMaxD bounds the edit distance the diffs search; past it the region
// counts as rewritten (literal), which can only drop a secret, which the gate refuses
const restoreMaxD = 2000

// restoreWork bounds the steps one diff takes, (n+m) * d, so a huge rewrite
// stays fast (it falls back to literal, which the gate then judges)
const restoreWork = 50_000_000

// myers is the matched index pairs (ascending) of a shortest edit script
// between sequences of length n and m; ok is false past maxD edits
func myers(n, m int, eq func(i, j int) bool, maxD int) (pairs [][2]int, ok bool) {
	maxD = min(maxD, n+m, restoreWork/(n+m+1))
	off := maxD + 1
	v := make([]int32, 2*maxD+3)
	var trace [][]int32
	for d := 0; d <= maxD; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = int(v[off+k+1])
			} else {
				x = int(v[off+k-1]) + 1
			}
			y := x - k
			for x < n && y < m && eq(x, y) {
				x, y = x+1, y+1
			}
			v[off+k] = int32(x)
			if x >= n && y >= m {
				return myersBack(trace, d, n, m), true
			}
		}
		trace = append(trace, append([]int32(nil), v[off-d:off+d+1]...))
	}
	return nil, false
}

// myersBack walks the trace from (n, m) back to (0, 0); trace[d] holds v[-d..d] after step d
func myersBack(trace [][]int32, dEnd, n, m int) [][2]int {
	var pairs [][2]int
	x, y := n, m
	for d := dEnd; d > 0; d-- {
		prev := trace[d-1]
		at := func(k int) int { return int(prev[k+d-1]) }
		k := x - y
		pk := k - 1
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			pk = k + 1
		}
		px := at(pk)
		py := px - pk
		for x > px && y > py {
			x, y = x-1, y-1
			pairs = append(pairs, [2]int{x, y})
		}
		x, y = px, py
	}
	for x > 0 && y > 0 {
		x, y = x-1, y-1
		pairs = append(pairs, [2]int{x, y})
	}
	for i, j := 0, len(pairs)-1; i < j; i, j = i+1, j-1 {
		pairs[i], pairs[j] = pairs[j], pairs[i]
	}
	return pairs
}

// lineSpans are b's lines with their terminators, as [start, end) offsets
func lineSpans(b []byte) [][2]int {
	var out [][2]int
	for s := 0; s < len(b); {
		e := bytes.IndexByte(b[s:], '\n')
		if e < 0 {
			e = len(b)
		} else {
			e += s + 1
		}
		out = append(out, [2]int{s, e})
		s = e
	}
	return out
}

// restore is the real content for N, the AI's new version of the real file R
func (m *maskSet) restore(R, N []byte) ([]byte, error) {
	if isBinary(N) {
		return m.literal(N)
	}
	out := m.restoreSeg(R, m.Out(R), N)
	if !bytes.Equal(m.Out(out), N) {
		return nil, maskDenied(m.secretIn(N), "发来的内容里有明文本身, 或改动拼出了明文, 回传后无法一一还原")
	}
	return out, nil
}

// literal is N for a new file: kept as the AI wrote it; text that holds a
// secret itself is refused
func (m *maskSet) literal(N []byte) ([]byte, error) {
	if k := m.secretIn(N); k >= 0 {
		return nil, maskDenied(k, "发来的内容里有明文本身, 回传后无法一一还原")
	}
	return N, nil
}

// restoreSeg restores N against R (real) and A (its aliased view, same length);
// it does not check the result, the caller does
func (m *maskSet) restoreSeg(R, A, N []byte) []byte {
	if bytes.Equal(A, N) {
		return append([]byte(nil), R...)
	}
	la, ln := lineSpans(A), lineSpans(N)
	line := func(b []byte, s [2]int) []byte { return b[s[0]:s[1]] }
	pairs, ok := myers(len(la), len(ln), func(i, j int) bool { return bytes.Equal(line(A, la[i]), line(N, ln[j])) }, restoreMaxD)
	if !ok && len(la) == len(ln) {
		// too many changed lines to diff, but as many lines as before (a
		// search-and-replace kind of edit): line i stays line i
		out := make([]byte, 0, len(N))
		for i := range la {
			out = append(out, m.restoreHunk(line(R, la[i]), line(A, la[i]), line(N, ln[i]))...)
		}
		return out
	}
	if !ok {
		return m.restoreHunk(R, A, N)
	}
	out := make([]byte, 0, len(N))
	ai, ni := 0, 0 // next unmatched line
	pos := func(sp [][2]int, i, total int) int {
		if i < len(sp) {
			return sp[i][0]
		}
		return total
	}
	flush := func(a1, n1 int) {
		a0, a1b := pos(la, ai, len(A)), pos(la, a1, len(A))
		n0, n1b := pos(ln, ni, len(N)), pos(ln, n1, len(N))
		if a0 < a1b || n0 < n1b {
			out = append(out, m.restoreHunk(R[a0:a1b], A[a0:a1b], N[n0:n1b])...)
		}
	}
	for _, p := range pairs {
		flush(p[0], p[1])
		out = append(out, line(R, la[p[0]])...)
		ai, ni = p[0]+1, p[1]+1
	}
	flush(len(la), len(ln))
	return out
}

// token is one unit of the byte diff inside a hunk: a whole secret or alias
// occurrence (never split), or a single byte
type token struct {
	s, e int
	pat  bool // an occurrence
	fold bool // of an icase rule: equal in any casing
}

// spans are the occurrences of mt's patterns in b, left to right, not overlapping
func (mt *matcher) spans(b []byte) []token {
	var out []token
	for i := 0; i < len(b); i++ {
		if k := mt.at(b, i); k >= 0 {
			n := len(mt.from[k].text)
			out = append(out, token{i, i + n, true, mt.from[k].mode == foldCase})
			i += n - 1
		}
	}
	return out
}

// tokens cuts b into occurrences (merged where the span lists overlap) and single bytes
func tokens(n int, lists ...[]token) []token {
	var occ []token
	for _, l := range lists {
		occ = append(occ, l...)
	}
	sort.SliceStable(occ, func(i, j int) bool { return occ[i].s < occ[j].s })
	var merged []token
	for _, t := range occ {
		if l := len(merged); l > 0 && t.s < merged[l-1].e {
			merged[l-1].e = max(merged[l-1].e, t.e)
			merged[l-1].fold = merged[l-1].fold || t.fold
			continue
		}
		merged = append(merged, t)
	}
	var out []token
	at := 0
	for _, t := range merged {
		for ; at < t.s; at++ {
			out = append(out, token{s: at, e: at + 1})
		}
		out = append(out, t)
		at = t.e
	}
	for ; at < n; at++ {
		out = append(out, token{s: at, e: at + 1})
	}
	return out
}

// restoreHunk diffs one changed region token by token
func (m *maskSet) restoreHunk(R, A, N []byte) []byte {
	if len(A) == 0 || len(N) == 0 {
		return append([]byte(nil), N...)
	}
	ta := tokens(len(A), m.out.spans(R), m.in.spans(A))
	tn := tokens(len(N), m.in.spans(N))
	eq := func(i, j int) bool {
		a, n := A[ta[i].s:ta[i].e], N[tn[j].s:tn[j].e]
		if bytes.Equal(a, n) {
			return true
		}
		return ta[i].pat && tn[j].pat && ta[i].fold && tn[j].fold && equalFoldASCII(a, n)
	}
	// trim the common ends first, the diff only sees the middle
	p := 0
	for p < len(ta) && p < len(tn) && eq(p, p) {
		p++
	}
	q := 0
	for q < len(ta)-p && q < len(tn)-p && eq(len(ta)-1-q, len(tn)-1-q) {
		q++
	}
	mid, ok := myers(len(ta)-p-q, len(tn)-p-q, func(i, j int) bool { return eq(i+p, j+p) }, restoreMaxD)
	if !ok {
		mid = nil // the middle is rewritten
	}
	var pairs [][2]int
	for i := 0; i < p; i++ {
		pairs = append(pairs, [2]int{i, i})
	}
	for _, x := range mid {
		pairs = append(pairs, [2]int{x[0] + p, x[1] + p})
	}
	for i := q; i > 0; i-- {
		pairs = append(pairs, [2]int{len(ta) - i, len(tn) - i})
	}
	out := make([]byte, 0, len(N))
	nj := 0
	for _, pr := range pairs {
		for ; nj < pr[1]; nj++ {
			out = append(out, N[tn[nj].s:tn[nj].e]...)
		}
		a, n, r := ta[pr[0]], tn[pr[1]], R[ta[pr[0]].s:ta[pr[0]].e]
		if bytes.Equal(A[a.s:a.e], N[n.s:n.e]) {
			out = append(out, r...)
		} else { // the same occurrence recased: its real text in the AI's casing
			b := append([]byte(nil), N[n.s:n.e]...)
			transferCase(b, r)
			out = append(out, b...)
		}
		nj = pr[1] + 1
	}
	for ; nj < len(tn); nj++ {
		out = append(out, N[tn[nj].s:tn[nj].e]...)
	}
	return out
}

// natural state: a rule whose alias already occurs in the workspace as plain
// text. Free text (commands, patterns) then keeps that alias literal, since it
// cannot tell which one is meant
type maskNatural struct {
	flag    []atomic.Bool
	touched []atomic.Bool // set by a write; a background scan never clears it
	noted   sync.Map      // token id + rule: the notice was given
}

func (m *maskSet) isNatural(k int) bool { return m.nat != nil && m.nat.flag[k].Load() }

// markWritten records the aliases a write landed literally
func (m *maskSet) markWritten(data []byte) {
	if m.nat == nil {
		return
	}
	for k, p := range m.in.from {
		if p.in(data) {
			m.nat.touched[k].Store(true)
			m.nat.flag[k].Store(true)
		}
	}
}

// freeText maps free text from the AI (commands, stdin, patterns, notes):
// alias -> secret for rules whose alias is not natural; a natural alias stays
// literal and noted gets its rule once
func (m *maskSet) freeText(s string, noted func(int)) (string, error) {
	var keep []MaskRule
	lit := false
	for k, r := range m.rules {
		if m.isNatural(k) {
			if m.in.from[k].in([]byte(s)) {
				lit = true
				if noted != nil {
					noted(k)
				}
			}
			continue
		}
		keep = append(keep, r)
	}
	if !lit {
		return m.inbound(s)
	}
	sub := newMaskSet(keep)
	if k := sub.in.overlapping([]byte(s)); k >= 0 {
		return "", maskDenied(m.ruleOf(sub.rules[k]), "别名的几处出现互相重叠, 无法确定哪处该还原")
	}
	r := sub.InS(s)
	if m.OutS(r) != s {
		return "", maskDenied(m.secretIn([]byte(s)), "发来的内容里有明文本身, 回传后无法一一还原")
	}
	if k := sub.aliasIn([]byte(r)); k >= 0 {
		return "", maskDenied(m.ruleOf(sub.rules[k]), "还原后仍含别名")
	}
	return r, nil
}

func (m *maskSet) ruleOf(r MaskRule) int {
	for i, x := range m.rules {
		if x == r {
			return i
		}
	}
	return -1
}

// naturalNote is the once-per-token notice for a natural alias in free text
func naturalNote(k int) string {
	return fmt.Sprintf("脱敏规则 #%d 的别名在工作区里本来就有, 命令, 搜索等自由文字里的这个别名按字面使用, 不会还原成明文", k+1)
}

// inPath maps a path from the AI against the disk, component by component: a
// component that exists as written is used as is; else its alias -> secret form
// if that exists; else (a new name) it stays literal, and so does the rest
func (m *maskSet) inPath(root, p string) (string, error) {
	if m.aliasIn([]byte(p)) < 0 {
		if k := m.secretIn([]byte(p)); k >= 0 {
			return "", maskDenied(k, "发来的路径里有明文本身, 回传后无法一一还原")
		}
		return p, nil
	}
	parts := strings.Split(p, "/")
	cur, lost := "", false
	exists := func(rel string) bool {
		abs, err := resolve(root, rel, false)
		if err != nil {
			return false
		}
		_, err = os.Lstat(abs)
		return err == nil
	}
	for i, part := range parts {
		next := part
		if i > 0 {
			next = cur + "/" + part
		}
		if !lost && part != "" && m.aliasIn([]byte(part)) >= 0 && !exists(next) {
			mp := m.InS(part)
			alt := mp
			if i > 0 {
				alt = cur + "/" + mp
			}
			if mp != part && m.OutS(mp) == part && exists(alt) {
				next = alt
			}
		}
		if !lost && part != "" && !exists(next) {
			lost = true
		}
		cur = next
	}
	if m.OutS(cur) != p {
		return "", maskDenied(m.secretIn([]byte(p)), "发来的路径里有明文本身, 回传后无法一一还原")
	}
	return cur, nil
}
