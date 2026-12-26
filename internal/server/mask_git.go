package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"regexp"
	"strings"
)

// Commit ids of a workspace whose remote is hidden (mask_remote.go) are
// fabricated too: a real object id would let anyone look the commit up on the
// public host. Each hex digit is substituted by its position: digit d at
// position i becomes perm_i(d), perm_i a cyclic permutation of the 16 digits
// drawn from the workspace's secret key. The mapping is a bijection per
// position, so it maps both ways, an abbreviated id is the prefix of the full
// one on both sides, and no digit ever stays as it was (a cycle has no fixed
// point). Only tokens that name a real object are touched (checked against
// the repository), so ordinary hex text passes as it is.

// gitKeyBytes is the size of a workspace's commit id key
const gitKeyBytes = 32

// shaMap is one workspace's substitution, by position and digit value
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

// gitMap is the commit id mapping of one request: the workspace's map and
// the repository it checks tokens against
type gitMap struct {
	m   *shaMap
	dir string
}

// gitMapFor is c's mapping, nil when its workspace does not hide its remote
func (s *Server) gitMapFor(c *reqCtx) *gitMap {
	key := s.Store.GitKey(c.ws.ID)
	if key == nil {
		return nil
	}
	return &gitMap{m: newSHAMap(key), dir: c.root}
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

// GitKey is the commit id key of workspace id, nil when it does not hide its remote
func (s *Store) GitKey(id string) []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, err := hex.DecodeString(s.gitKeys[id])
	if err != nil || len(k) != gitKeyBytes {
		return nil
	}
	return k
}

// EnsureGitKey turns commit id fabrication on for workspace id, keeping its
// key when it has one, so ids the AI already saw stay valid
func (s *Store) EnsureGitKey(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gitKeys[id] != "" {
		return
	}
	b := make([]byte, gitKeyBytes)
	rand.Read(b)
	if s.gitKeys == nil {
		s.gitKeys = map[string]string{}
	}
	s.gitKeys[id] = hex.EncodeToString(b)
	s.dirty = true
	s.saveLocked()
}

// hostTLDs are internal-looking last labels by length
var hostTLDs = map[int]string{3: "lan", 4: "corp", 5: "intra", 8: "internal"}

// hostAlias is a fabricated, internal-looking host of host's exact shape
// (letters stay letters, digits digits, dots and dashes in place, as an icase
// rule needs), deterministic for one seed and try: the last label becomes an
// internal suffix of its length when there is one (lan, corp, intra,
// internal), a first label of 5+ letters starts with "git", the rest are
// pronounceable words. Later tries, for when that clashes with another rule
// (a shared first or last letter overlaps), drop the "git" head from try 4
// and the suffix from try 8
func hostAlias(host, seed string, try int) string {
	mac := hmac.New(sha256.New, []byte(seed))
	mac.Write([]byte(host + "\x00" + itoa(try)))
	stream := mac.Sum(nil)
	n := 0
	next := func(set string) byte {
		if n == len(stream) {
			mac.Write(stream)
			stream, n = mac.Sum(nil), 0
		}
		c := set[int(stream[n])%len(set)]
		n++
		return c
	}
	word := func(l string) string {
		b := []byte(l)
		vowel := false
		for i, c := range b {
			switch {
			case isASCIILetter(c):
				if vowel {
					b[i] = next(aliasVowel)
				} else {
					b[i] = next(aliasCons)
				}
				vowel = !vowel
			case c >= '0' && c <= '9':
				b[i] = next(aliasDigits)
				vowel = false
			default:
				vowel = false
			}
		}
		return string(b)
	}
	letters := func(l string) bool {
		for i := 0; i < len(l); i++ {
			if !isASCIILetter(l[i]) {
				return false
			}
		}
		return l != ""
	}
	labels := strings.Split(host, ".")
	for i, l := range labels {
		switch tld := hostTLDs[len(l)]; {
		case i == len(labels)-1 && i > 0 && tld != "" && letters(l) && try < 8:
			labels[i] = tld
		case i == 0 && len(l) >= 5 && letters(l[:3]) && try < 4:
			labels[i] = "git" + word(l[3:])
		default:
			labels[i] = word(l)
		}
	}
	return strings.Join(labels, ".")
}

// mapReply fabricates the ids in an exec or job reply
func (g *gitMap) mapReply(stdout, stderr *string) {
	if g == nil {
		return
	}
	*stdout, *stderr = g.out(*stdout), g.out(*stderr)
}
