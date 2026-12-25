package server

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

// MaskRule is one plaintext secret and the same-length alias the remote AI sees
// instead; an ICase rule matches either side in any ASCII casing and carries the
// casing over to the other side
type MaskRule struct {
	Secret string `json:"secret"`
	Alias  string `json:"alias"`
	ICase  bool   `json:"icase,omitempty"`
}

// maskMinLen keeps short rules from matching ordinary protocol text (ids, words)
const maskMinLen = 3

// maskSet maps secret <-> alias for one workspace; rules are validated so that no
// pattern (secret or alias) contains or overlaps another rule's, which makes a left
// to right scan unambiguous and Out and In exact inverses on text with no stray alias
type maskSet struct {
	rules []MaskRule
	out   matcher // secrets
	in    matcher // aliases
	nat   *maskNatural
}

// caseMode is how one rule's patterns compare and replace: exact bytes, or
// ASCII case folded with the matched casing carried onto the replacement.
// Every scan goes through a rule's mode, so no caller branches on ICase
type caseMode struct {
	eq    func(a, b []byte) bool  // a and b have the same length
	index func(s, sep []byte) int // first match of sep in s, -1 when none
	put   func(dst, to []byte)    // dst holds the matched text; overwrite it with to
}

var (
	exactCase = &caseMode{eq: bytes.Equal, index: bytes.Index, put: func(dst, to []byte) { copy(dst, to) }}
	foldCase  = &caseMode{eq: equalFoldASCII, index: indexFoldASCII, put: transferCase}
)

func (r MaskRule) mode() *caseMode {
	if r.ICase {
		return foldCase
	}
	return exactCase
}

// pattern is one side of a rule with the mode it is matched in
type pattern struct {
	text []byte
	mode *caseMode
}

// prefixOf says b starts with p
func (p pattern) prefixOf(b []byte) bool {
	return len(b) >= len(p.text) && p.mode.eq(b[:len(p.text)], p.text)
}

func (p pattern) in(b []byte) bool { return p.mode.index(b, p.text) >= 0 }

// count is the number of non-overlapping matches, left to right
func (p pattern) count(b []byte) int {
	n := 0
	for {
		i := p.mode.index(b, p.text)
		if i < 0 {
			return n
		}
		n++
		b = b[i+len(p.text):]
	}
}

func isASCIILetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func lowerASCII(c byte) byte {
	if isASCIILetter(c) {
		return c | 0x20
	}
	return c
}

func equalFoldASCII(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if lowerASCII(a[i]) != lowerASCII(b[i]) {
			return false
		}
	}
	return true
}

func indexFoldASCII(s, sep []byte) int {
	n := len(sep)
	if n == 0 {
		return 0
	}
	c := lowerASCII(sep[0])
	for i := 0; i+n <= len(s); i++ {
		if lowerASCII(s[i]) == c && equalFoldASCII(s[i:i+n], sep) {
			return i
		}
	}
	return -1
}

// foldASCII lowers the ASCII letters of s, leaving every other byte
func foldASCII(s string) string {
	b := []byte(s)
	for i := range b {
		b[i] = lowerASCII(b[i])
	}
	return string(b)
}

// transferCase overwrites dst with to, giving each letter of to the case of the
// letter dst held at that position; a position where dst has no letter takes
// to's byte as is
func transferCase(dst, to []byte) {
	for i, c := range to {
		if isASCIILetter(dst[i]) && isASCIILetter(c) {
			c = c&^0x20 | dst[i]&0x20
		}
		dst[i] = c
	}
}

type matcher struct {
	from  []pattern
	to    [][]byte
	first [256][]int // candidate patterns by first byte, both casings for a folded one
}

func newMatcher(from, to []string, modes []*caseMode) matcher {
	var m matcher
	for i := range from {
		m.from = append(m.from, pattern{[]byte(from[i]), modes[i]})
		m.to = append(m.to, []byte(to[i]))
		c := from[i][0]
		m.first[c] = append(m.first[c], i)
		if modes[i] == foldCase && isASCIILetter(c) {
			c ^= 0x20
			m.first[c] = append(m.first[c], i)
		}
	}
	return m
}

// replace swaps every pattern for its counterpart; it returns b itself when nothing matched
func (m *matcher) replace(b []byte) []byte {
	var out []byte
	for i := 0; i < len(b); i++ {
		k := m.at(b, i)
		if k < 0 {
			continue
		}
		if out == nil {
			out = append(make([]byte, 0, len(b)), b...)
		}
		n := len(m.from[k].text)
		m.from[k].mode.put(out[i:i+n], m.to[k])
		i += n - 1
	}
	if out == nil {
		return b
	}
	return out
}

func (m *matcher) at(b []byte, i int) int {
	for _, k := range m.first[b[i]] {
		if m.from[k].prefixOf(b[i:]) {
			return k
		}
	}
	return -1
}

// overlapping is a rule whose pattern occurs in b overlapping another
// occurrence, -1 when every occurrence stands apart
func (m *matcher) overlapping(b []byte) int {
	end := -1
	for i := range b {
		for _, k := range m.first[b[i]] {
			if !m.from[k].prefixOf(b[i:]) {
				continue
			}
			if i < end {
				return k
			}
			end = max(end, i+len(m.from[k].text))
		}
	}
	return -1
}

// find is the index of the first rule whose pattern is in b, -1 when none
func (m *matcher) find(b []byte) int {
	for i := range b {
		if k := m.at(b, i); k >= 0 {
			return k
		}
	}
	return -1
}

// newMaskSet builds the matchers of rules taken as they are, unvalidated
func newMaskSet(rules []MaskRule) *maskSet {
	var sec, ali []string
	var modes []*caseMode
	for _, r := range rules {
		sec, ali, modes = append(sec, r.Secret), append(ali, r.Alias), append(modes, r.mode())
	}
	return &maskSet{rules: rules, out: newMatcher(sec, ali, modes), in: newMatcher(ali, sec, modes)}
}

// compileMask validates rules and builds the set; nil rules give a nil set
func compileMask(rules []MaskRule) (*maskSet, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if err := checkRules(rules); err != nil {
		return nil, err
	}
	m := newMaskSet(append([]MaskRule(nil), rules...))
	m.nat = &maskNatural{flag: make([]atomic.Bool, len(rules)), touched: make([]atomic.Bool, len(rules))}
	return m, nil
}

// checkRules refuses a set that cannot be mapped both ways without loss; errors
// name rules by number (1-based), never by their text
func checkRules(rules []MaskRule) error {
	var pats []string
	for i, r := range rules {
		n := i + 1
		if err := checkSecret(n, r.Secret); err != nil {
			return err
		}
		switch {
		case len(r.Alias) != len(r.Secret):
			return fmt.Errorf("规则 #%d: 别名必须与明文字节数相同 (%d), 现在是 %d", n, len(r.Secret), len(r.Alias))
		case r.Alias == r.Secret:
			return fmt.Errorf("规则 #%d: 别名不能等于明文", n)
		}
		if !utf8.ValidString(r.Alias) || strings.ContainsAny(r.Alias, "\n\r\x00") {
			return fmt.Errorf("规则 #%d: 别名必须是 UTF-8 且不含换行或 NUL", n)
		}
		if r.ICase {
			if err := checkICase(n, r); err != nil {
				return err
			}
		}
		pats = append(pats, r.Secret, r.Alias)
	}
	// pattern 2i is rule i's secret, 2i+1 its alias; a pair is compared case
	// folded when either rule is icase
	for a := range pats {
		for b := range pats {
			if a == b {
				// a pattern overlapping itself is allowed: a secret's own copies never
				// leak, and inbound refuses text where alias copies overlap
				continue
			}
			pa, pb := pats[a], pats[b]
			if rules[a/2].ICase || rules[b/2].ICase {
				pa, pb = foldASCII(pa), foldASCII(pb)
			}
			if strings.Contains(pb, pa) {
				return fmt.Errorf("%s包含了%s, 映射会有歧义", patName(b), patName(a))
			}
			if k := overlap(pa, pb); k > 0 {
				return fmt.Errorf("%s的结尾与%s的开头重叠 %d 字节, 映射会有歧义", patName(a), patName(b), k)
			}
		}
	}
	return nil
}

// checkICase: case can only be carried across where both sides have a letter
func checkICase(n int, r MaskRule) error {
	for i := 0; i < len(r.Secret); i++ {
		if isASCIILetter(r.Secret[i]) != isASCIILetter(r.Alias[i]) {
			return fmt.Errorf("规则 #%d: 忽略大小写的规则, 明文和别名的 ASCII 字母必须在相同的字节位置 (第 %d 字节不对齐)", n, i+1)
		}
	}
	if foldASCII(r.Secret) == foldASCII(r.Alias) {
		return fmt.Errorf("规则 #%d: 忽略大小写的规则, 别名不能只是明文换了大小写", n)
	}
	return nil
}

func checkSecret(n int, sec string) error {
	switch {
	case len(sec) < maskMinLen:
		return fmt.Errorf("规则 #%d: 明文至少 %d 字节", n, maskMinLen)
	case !utf8.ValidString(sec) || strings.ContainsAny(sec, "\n\r\x00"):
		return fmt.Errorf("规则 #%d: 明文必须是 UTF-8 且不含换行或 NUL", n)
	}
	return nil
}

func patName(i int) string {
	if i%2 == 0 {
		return fmt.Sprintf("规则 #%d 的明文", i/2+1)
	}
	return fmt.Sprintf("规则 #%d 的别名", i/2+1)
}

// overlap is the longest proper suffix of a that is a prefix of b, 0 when none
func overlap(a, b string) int {
	for k := min(len(a), len(b)) - 1; k > 0; k-- {
		if a[len(a)-k:] == b[:k] {
			return k
		}
	}
	return 0
}

// Out turns secrets into aliases: everything bound for the AI
func (m *maskSet) Out(b []byte) []byte {
	if m == nil {
		return b
	}
	return m.out.replace(b)
}

// In turns aliases back into secrets: everything the AI sends
func (m *maskSet) In(b []byte) []byte {
	if m == nil {
		return b
	}
	return m.in.replace(b)
}

func (m *maskSet) OutS(s string) string { return string(m.Out([]byte(s))) }
func (m *maskSet) InS(s string) string  { return string(m.In([]byte(s))) }

// secretIn and aliasIn are the first rule whose secret / alias is in b, -1 when none
func (m *maskSet) secretIn(b []byte) int {
	if m == nil {
		return -1
	}
	return m.out.find(b)
}

func (m *maskSet) aliasIn(b []byte) int {
	if m == nil {
		return -1
	}
	return m.in.find(b)
}

// counts is how often each secret occurs in b
func (m *maskSet) counts(b []byte) []int {
	n := make([]int, len(m.rules))
	for i, p := range m.out.from {
		n[i] = p.count(b)
	}
	return n
}

// inbound maps one string from the AI and proves the round trip: the text must
// come back unchanged through Out, so nothing the AI wrote is reinterpreted
func (m *maskSet) inbound(s string) (string, error) {
	if k := m.in.overlapping([]byte(s)); k >= 0 {
		return "", maskDenied(k, "别名的几处出现互相重叠, 无法确定哪处该还原")
	}
	r := m.InS(s)
	if m.OutS(r) != s {
		return "", maskDenied(m.secretIn([]byte(s)), "发来的内容里有明文本身, 回传后无法一一还原")
	}
	if k := m.aliasIn([]byte(r)); k >= 0 {
		return "", maskDenied(k, "还原后仍含别名")
	}
	return r, nil
}

func maskDenied(rule int, why string) error {
	who := "脱敏规则"
	if rule >= 0 {
		who = fmt.Sprintf("脱敏规则 #%d", rule+1)
	}
	return maskErrf(proto.CodeDenied, who+": "+why+"; 已拒绝, 本机文件未改动")
}

// maskedView shows a secret in the panel without its text: the first and last
// character for long secrets, only the length for short ones
func maskedView(secret string) string {
	n := len(secret)
	if utf8.RuneCountInString(secret) < 8 {
		return fmt.Sprintf("(%d 字节)", n)
	}
	f, _ := utf8.DecodeRuneInString(secret)
	l, _ := utf8.DecodeLastRuneInString(secret)
	return fmt.Sprintf("%c…%c (%d 字节)", f, l, n)
}

const aliasChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// randAlias is a random [A-Za-z0-9] string of n bytes
func randAlias(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = randFrom(aliasChars)
	}
	return string(b)
}

func randFrom(set string) byte {
	k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
	return set[k.Int64()]
}

var aliasLetters, aliasDigits = aliasChars[:52], aliasChars[52:]

// plainAliasFor is a random alias for r: [A-Za-z0-9] for an exact rule; for an
// icase rule a letter wherever the secret has one and a digit everywhere else
func plainAliasFor(r MaskRule) string {
	if !r.ICase {
		return randAlias(len(r.Secret))
	}
	b := make([]byte, len(r.Secret))
	for i := range b {
		if isASCIILetter(r.Secret[i]) {
			b[i] = randFrom(aliasLetters)
		} else {
			b[i] = randFrom(aliasDigits)
		}
	}
	return string(b)
}

// tokenPrefix is the public head of a token format (hk_live_, sk-proj-,
// ghp_, AKIA); it is kept only when at least tokenTail bytes with a digit follow
var tokenPrefix = regexp.MustCompile(`^(?:AKIA|ASIA|(?:[A-Za-z]{1,6}[_-]){1,3})`)

const tokenTail = 16

// randAliasFor is a random alias for r shaped like its secret, so a reader
// who knows the format sees nothing odd: a token prefix stays, every other
// ASCII byte that is not a letter or digit (separators, punctuation) stays,
// and each letter or digit is redrawn in its class (lowercase, uppercase,
// digit; a-f or A-F when the rest is hex). A non-ASCII byte becomes a letter
// or digit as in plainAliasFor
func randAliasFor(r MaskRule) string { return shapedAlias(r, true) }

// shapedAlias is randAliasFor, without keeping the token prefix unless prefix
func shapedAlias(r MaskRule, prefix bool) string {
	sec := r.Secret
	keep := 0
	if loc := tokenPrefix.FindStringIndex(sec); prefix && loc != nil {
		if rest := sec[loc[1]:]; len(rest) >= tokenTail && strings.ContainsAny(rest, aliasDigits) {
			keep = loc[1]
		}
	}
	lower, upper := hexOnly(sec[keep:], "abcdef"), hexOnly(sec[keep:], "ABCDEF")
	plain := plainAliasFor(r)
	b := []byte(sec)
	for i := keep; i < len(b); i++ {
		switch c := b[i]; {
		case c >= 'a' && c <= 'z' && lower:
			b[i] = randFrom("abcdef")
		case c >= 'a' && c <= 'z':
			b[i] = randFrom(aliasChars[26:52])
		case c >= 'A' && c <= 'Z' && upper:
			b[i] = randFrom("ABCDEF")
		case c >= 'A' && c <= 'Z':
			b[i] = randFrom(aliasChars[:26])
		case c >= '0' && c <= '9':
			b[i] = randFrom(aliasDigits)
		case c >= 0x80:
			b[i] = plain[i]
		}
	}
	return string(b)
}

// hexOnly says s has at least 8 letters and digits, all of them digits or in letters
func hexOnly(s, letters string) bool {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
		case isASCIILetter(c) && strings.IndexByte(letters, c) < 0:
			return false
		case !isASCIILetter(c):
			continue
		}
		n++
	}
	return n >= 8
}

// needle is a text the workspace scan looks for; fold matches any ASCII casing
type needle struct {
	text string
	fold bool
}

func (r MaskRule) aliasNeedle() needle { return needle{r.Alias, r.ICase} }

func (n needle) pattern() pattern {
	p := pattern{[]byte(n.text), exactCase}
	if n.fold {
		p.mode = foldCase
	}
	return p
}

// aliasCands is how many aliases are drawn for each rule without one; the
// workspace scan then prefers one that is not already there
const aliasCands = 6

// drawAliases gives every rule without an alias up to aliasCands candidates,
// each valid against the rest of the set (other rules' secrets and aliases).
// It never looks at the workspace: an alias may coexist with plain text there,
// so the set it returns (the first candidates) is always usable as is
func drawAliases(rules []MaskRule) ([]MaskRule, map[int][]string, error) {
	out := append([]MaskRule(nil), rules...)
	cands := map[int][]string{}
	for i, r := range out {
		if err := checkSecret(i+1, r.Secret); err != nil {
			return nil, nil, err
		}
	}
	for i := range out {
		if out[i].Alias != "" {
			continue
		}
		var got []string
		for try := 0; try < 200 && len(got) < aliasCands; try++ {
			switch {
			case try < 100:
				out[i].Alias = randAliasFor(out[i])
			case try < 150: // the kept prefix overlaps the secret's end (AKIA...A)
				out[i].Alias = shapedAlias(out[i], false)
			default: // too little to redraw (mostly punctuation)
				out[i].Alias = plainAliasFor(out[i])
			}
			if ruleClash(out, i) || out[i].Alias == out[i].Secret {
				continue
			}
			dup := false
			for _, g := range got {
				dup = dup || g == out[i].Alias
			}
			if !dup {
				got = append(got, out[i].Alias)
			}
		}
		if len(got) == 0 {
			return nil, nil, errors.New("规则 #" + itoa(i+1) + ": 生成不出与其它规则不冲突的别名, 请手动指定")
		}
		out[i].Alias = got[0]
		cands[i] = got
	}
	return out, cands, nil
}

// ruleClash says rule i's alias makes the set invalid while the rest is fine
func ruleClash(rules []MaskRule, i int) bool {
	others := append(append([]MaskRule(nil), rules[:i]...), rules[i+1:]...)
	var keep []MaskRule
	for _, r := range others {
		if r.Alias != "" {
			keep = append(keep, r)
		}
	}
	if checkRules(keep) != nil {
		return false // the clash is elsewhere; checkRules on the whole set reports it
	}
	r := rules[i]
	if r.ICase && foldASCII(r.Secret) == foldASCII(r.Alias) {
		return true
	}
	return checkRules(append(keep, r)) != nil
}
