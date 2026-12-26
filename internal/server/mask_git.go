package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"os/exec"
	"regexp"
	"strings"
)

// Commit ids of a repository the owner disguised (git_disguise.go) are
// fabricated too: a real object id would let anyone look the commit up on the
// public host. Each hex digit is substituted by its position: digit d at
// position i becomes perm_i(d), perm_i a cyclic permutation of the 16 digits
// drawn from the entry's secret key. The mapping is a bijection per
// position, so it maps both ways, an abbreviated id is the prefix of the full
// one on both sides, and no digit ever stays as it was (a cycle has no fixed
// point). Only tokens that name a real object are touched (checked against
// the repository), so ordinary hex text passes as it is.

// gitKeyBytes is the size of a disguise entry's commit id key
const gitKeyBytes = 32

// shaMap is one entry's substitution, by position and digit value
type shaMap struct {
	fwd, rev [40][16]byte
}

func newSHAMap(key []byte) *shaMap {
	m := &shaMap{}
	for i := range m.fwd {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte{'s', 'h', 'a', byte(i)})
		r := mac.Sum(nil)
		p := [16]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
		for j := 15; j > 0; j-- { // Sattolo: one cycle through all 16
			k := int(r[j]) % j
			p[j], p[k] = p[k], p[j]
		}
		for d, to := range p {
			m.fwd[i][d], m.rev[i][to] = to, byte(d)
		}
	}
	return m
}

const hexDigits = "0123456789abcdef"

func hexVal(c byte) byte {
	if c <= '9' {
		return c - '0'
	}
	return c - 'a' + 10
}

func (m *shaMap) apply(t string, tab *[40][16]byte) string {
	b := []byte(t)
	for i, c := range b {
		b[i] = hexDigits[tab[i][hexVal(c)]]
	}
	return string(b)
}

// fake is the id the AI sees for real id t; real undoes it
func (m *shaMap) fake(t string) string { return m.apply(t, &m.fwd) }
func (m *shaMap) real(t string) string { return m.apply(t, &m.rev) }

// shaToken is a lowercase hex word that could be an object id, whole or abbreviated
var shaToken = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)

// maxSHATokens caps the distinct tokens checked per text
const maxSHATokens = 4096

// gitObjects says which of toks name an object in the repository at dir
// (var for tests). One git process checks them all.
var gitObjects = func(dir string, toks []string) map[string]bool {
	ok := map[string]bool{}
	if len(toks) == 0 {
		return ok
	}
	cmd := exec.Command("git", "-C", dir, "cat-file", "--batch-check=%(objectname)")
	cmd.Stdin = strings.NewReader(strings.Join(toks, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return ok
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i, ln := range lines {
		// a found object prints its full id; missing or ambiguous ones print the token and why
		if i < len(toks) && len(ln) == 40 && strings.HasPrefix(ln, toks[i]) {
			ok[toks[i]] = true
		}
	}
	return ok
}

// gitMap is the commit id mapping of one disguised repository
// (git_disguise.go): its map and the repository it checks tokens against
type gitMap struct {
	m   *shaMap
	dir string
}

// swap replaces each token of text that to maps onto a real object with its
// image; real gives the id checked for a token
func (g *gitMap) swap(text string, to func(string) string, real func(string) string) string {
	if g == nil || text == "" {
		return text
	}
	seen := map[string]bool{}
	var toks, check []string
	for _, t := range shaToken.FindAllString(text, -1) {
		if !seen[t] && len(toks) < maxSHATokens {
			seen[t] = true
			toks = append(toks, t)
			check = append(check, real(t))
		}
	}
	if len(toks) == 0 {
		return text
	}
	found := gitObjects(g.dir, check)
	return shaToken.ReplaceAllStringFunc(text, func(t string) string {
		if seen[t] && found[real(t)] {
			return to(t)
		}
		return t
	})
}

// out fabricates the real object ids in text bound for the AI
func (g *gitMap) out(text string) string {
	if g == nil {
		return text
	}
	return g.swap(text, g.m.fake, func(t string) string { return t })
}

// in turns the fabricated ids in text from the AI back into real ones
func (g *gitMap) in(text string) string {
	if g == nil {
		return text
	}
	return g.swap(text, g.m.real, g.m.real)
}
