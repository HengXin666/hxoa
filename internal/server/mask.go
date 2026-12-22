package server

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

// MaskRule is one plaintext secret and the same-length alias the remote AI sees instead
type MaskRule struct {
	Secret string `json:"secret"`
	Alias  string `json:"alias"`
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
}

type matcher struct {
	from  [][]byte
	to    [][]byte
	first [256][]int // candidate patterns by first byte
}

func newMatcher(from, to []string) matcher {
	var m matcher
	for i := range from {
		m.from = append(m.from, []byte(from[i]))
		m.to = append(m.to, []byte(to[i]))
		m.first[from[i][0]] = append(m.first[from[i][0]], i)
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
		copy(out[i:], m.to[k])
		i += len(m.from[k]) - 1
	}
	if out == nil {
		return b
	}
	return out
}

func (m *matcher) at(b []byte, i int) int {
	for _, k := range m.first[b[i]] {
		if bytes.HasPrefix(b[i:], m.from[k]) {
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
			if !bytes.HasPrefix(b[i:], m.from[k]) {
				continue
			}
			if i < end {
				return k
			}
			end = max(end, i+len(m.from[k]))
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

// compileMask validates rules and builds the set; nil rules give a nil set
func compileMask(rules []MaskRule) (*maskSet, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if err := checkRules(rules); err != nil {
		return nil, err
	}
	var sec, ali []string
	for _, r := range rules {
		sec = append(sec, r.Secret)
		ali = append(ali, r.Alias)
	}
	m := &maskSet{rules: append([]MaskRule(nil), rules...)}
	m.out, m.in = newMatcher(sec, ali), newMatcher(ali, sec)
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
		pats = append(pats, r.Secret, r.Alias)
	}
	// pattern 2i is rule i's secret, 2i+1 its alias
	for a := range pats {
		for b := range pats {
			if a != b && strings.Contains(pats[b], pats[a]) {
				return fmt.Errorf("%s包含了%s, 映射会有歧义", patName(b), patName(a))
			}
			// a pattern overlapping itself is allowed: a secret's own copies never
			// leak, and inbound refuses text where alias copies overlap
			if k := overlap(pats[a], pats[b]); k > 0 && a != b {
				return fmt.Errorf("%s的结尾与%s的开头重叠 %d 字节, 映射会有歧义", patName(a), patName(b), k)
			}
		}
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
	for i, r := range m.rules {
		n[i] = bytes.Count(b, []byte(r.Secret))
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
	return errf(proto.CodeDenied, who+": "+why+"; 已拒绝, 本机文件未改动")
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
	max := big.NewInt(int64(len(aliasChars)))
	for i := range b {
		k, _ := rand.Int(rand.Reader, max)
		b[i] = aliasChars[k.Int64()]
	}
	return string(b)
}

// fillAliases draws an alias for every rule that has none, redrawing until the set
// is valid and found(candidates) reports none of them in the workspace
func fillAliases(rules []MaskRule, found func([]string) map[string]bool) ([]MaskRule, error) {
	out := append([]MaskRule(nil), rules...)
	var todo []int
	for i, r := range out {
		if err := checkSecret(i+1, r.Secret); err != nil {
			return nil, err
		}
		if r.Alias == "" {
			todo = append(todo, i)
		}
	}
	for try := 0; len(todo) > 0; try++ {
		if try == 50 {
			return nil, errors.New("生成不出与工作区不冲突的别名, 请手动指定")
		}
		var cands []string
		for _, i := range todo {
			out[i].Alias = randAlias(len(out[i].Secret))
			cands = append(cands, out[i].Alias)
		}
		hit := found(cands)
		var again []int
		for _, i := range todo {
			if hit[out[i].Alias] || ruleClash(out, i) {
				again = append(again, i)
			}
		}
		todo = again
	}
	return out, nil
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
	return checkRules(append(keep, rules[i])) != nil
}
