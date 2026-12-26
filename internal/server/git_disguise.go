package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Git disguise (#152): the owner lists repository paths on this machine. A
// command that runs inside one of them, from any workspace (its cwd is in
// there, or the command names a path in there: cd X, git -C X, --git-dir=X),
// sees that repository's remote forged: its remote urls, its owner/name and
// its commit ids are swapped for a made-up remote and made-up ids, and the
// AI's own use of them is swapped back before the command runs. Nothing else
// is touched: other repositories, other paths and a command that reaches no
// listed path keep their output byte for byte. This is output rewriting, not
// a mask rule: no length or overlap constraint applies. The list and its keys
// are panel only.

// GitDisguise is one disguised repository path.
type GitDisguise struct {
	Path       string `json:"path"`        // absolute, cleaned
	FakeRemote string `json:"fake_remote"` // what its remote looks like to the AI
	Key        string `json:"key"`         // hex, commit id mapping (mask_git.go); never shown
}

// GitDisguises is a copy of the list.
func (s *Store) GitDisguises() []GitDisguise {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]GitDisguise(nil), s.disguise...)
}

// gitTopLevel is the work tree root of the repository at dir (var for tests).
var gitTopLevel = func(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	return strings.TrimSpace(string(out)), err
}

// AddGitDisguise adds path; fake is generated when empty.
func (s *Store) AddGitDisguise(path, fake string) (GitDisguise, error) {
	path = strings.TrimSpace(path)
	fake = strings.TrimSpace(fake)
	if !filepath.IsAbs(path) {
		return GitDisguise{}, errors.New("路径要写绝对路径")
	}
	path = filepath.Clean(path)
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return GitDisguise{}, errors.New("目录不存在: " + path)
	}
	if _, err := gitTopLevel(path); err != nil {
		return GitDisguise{}, errors.New("不是 git 仓库: " + path)
	}
	if fake != "" {
		r := parseRemote("", fake)
		if r.Host == "" || !strings.Contains(r.Path, "/") || strings.ContainsAny(fake, " \t\r\n") {
			return GitDisguise{}, errors.New("假远端要像 https://host/owner/name.git 或 git@host:owner/name.git")
		}
	}
	b := make([]byte, gitKeyBytes)
	rand.Read(b)
	e := GitDisguise{Path: path, FakeRemote: fake, Key: hex.EncodeToString(b)}
	if e.FakeRemote == "" {
		e.FakeRemote = fakeRemoteFor(e.Key, path)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.disguise {
		if d.Path == path {
			return GitDisguise{}, errors.New("已经在列表里: " + path)
		}
	}
	s.disguise = append(s.disguise, e)
	s.dirty = true
	return e, s.saveLocked()
}

// DeleteGitDisguise removes entry n (1-based).
func (s *Store) DeleteGitDisguise(n int) (GitDisguise, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n < 1 || n > len(s.disguise) {
		return GitDisguise{}, errors.New("没有第 " + itoa(n) + " 条")
	}
	e := s.disguise[n-1]
	s.disguise = append(s.disguise[:n-1:n-1], s.disguise[n:]...)
	s.dirty = true
	return e, s.saveLocked()
}

// fakeRemoteFor is an internal-looking remote, the same for one key and path:
// https://git.<word>.internal/<team>/<name>.git
func fakeRemoteFor(key, path string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("remote\x00" + path))
	stream := mac.Sum(nil)
	n := 0
	word := func(l int) string {
		b := make([]byte, l)
		for i := range b {
			if n == len(stream) {
				mac.Write(stream)
				stream, n = mac.Sum(nil), 0
			}
			set := aliasCons
			if i%2 == 1 {
				set = aliasVowel
			}
			b[i] = set[int(stream[n])%len(set)]
			n++
		}
		return string(b)
	}
	return "https://git." + word(5) + ".internal/" + word(4) + "/" + word(6) + ".git"
}

// pathByte is a byte that continues a name: a match must not have one on its left
func pathByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
}

func wordByte(c byte) bool { return pathByte(c) && c != '.' }

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// replaceName replaces old with new in text, ASCII case ignored, only where
// old stands as a whole name: no name byte on its left, and on its right no
// word byte nor a dot that starts another name (".git" is fine)
func replaceName(text, old, new string) string {
	if old == "" {
		return text
	}
	low, lo := asciiLower(text), asciiLower(old)
	var b strings.Builder
	last := 0
	for i := 0; ; {
		k := strings.Index(low[i:], lo)
		if k < 0 {
			break
		}
		at, end := i+k, i+k+len(lo)
		ok := at == 0 || !pathByte(text[at-1])
		if ok && end < len(text) {
			c := text[end]
			switch {
			case wordByte(c):
				ok = false
			case c == '.' && end+1 < len(text) && wordByte(text[end+1]):
				ok = strings.HasPrefix(low[end:], ".git") && (end+4 == len(text) || !wordByte(text[end+4]))
			}
		}
		if ok {
			b.WriteString(text[last:at])
			b.WriteString(new)
			last = end
			i = end
		} else {
			i = at + 1
		}
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// namePair is one real remote name and its fake
type namePair struct{ real, fake string }

// disguisePairs are the real -> fake names of the remotes in `git remote -v`
// output: host/owner/name, host:owner/name (scp form) and the bare
// owner/name, for each remote with a host; the first (origin first) gets the
// fake remote's owner/name, others its name with their remote's name added
func disguisePairs(remotes, fake string) []namePair {
	f := parseRemote("", fake)
	if f.Host == "" || f.Path == "" {
		return nil
	}
	type rem struct{ name, host, path string }
	var rs []rem
	seen := map[string]bool{}
	for _, ln := range strings.Split(remotes, "\n") {
		fl := strings.Fields(ln)
		if len(fl) < 2 {
			continue
		}
		r := parseRemote(fl[0], fl[1])
		k := asciiLower(r.Host + "/" + r.Path)
		if r.Host == "" || !strings.Contains(r.Path, "/") || seen[k] {
			continue
		}
		seen[k] = true
		x := rem{fl[0], r.Host, r.Path}
		if fl[0] == "origin" {
			rs = append([]rem{x}, rs...)
		} else {
			rs = append(rs, x)
		}
	}
	var out []namePair
	used := map[string]bool{}
	for i, r := range rs {
		fp := f.Path
		if i > 0 {
			fp += "-" + asciiLower(r.name)
			for j := 2; used[fp]; j++ {
				fp = f.Path + "-" + asciiLower(r.name) + itoa(j)
			}
		}
		used[fp] = true
		out = append(out, namePair{r.host + "/" + r.path, f.Host + "/" + fp},
			namePair{r.host + ":" + r.path, f.Host + ":" + fp}, namePair{r.path, fp})
	}
	return out
}

// disguiseRun is one affected entry for one request
type disguiseRun struct {
	pairs []namePair
	g     *gitMap
}

// disguiseSet is what a request swaps; nil swaps nothing
type disguiseSet []*disguiseRun

func newDisguiseRun(e GitDisguise) *disguiseRun {
	d := &disguiseRun{}
	if out, err := gitRemotesOut(e.Path); err == nil {
		d.pairs = disguisePairs(out, e.FakeRemote)
	}
	if k, err := hex.DecodeString(e.Key); err == nil && len(k) == gitKeyBytes {
		d.g = &gitMap{m: newSHAMap(k), dir: e.Path}
	}
	return d
}

// out turns real ids and remote names in text bound for the AI into fakes
func (ds disguiseSet) out(text string) string {
	for _, d := range ds {
		text = d.g.out(text)
		for _, p := range d.pairs {
			text = replaceName(text, p.real, p.fake)
		}
	}
	return text
}

// in turns the fakes in text from the AI back into the real ones
func (ds disguiseSet) in(text string) string {
	for _, d := range ds {
		for _, p := range d.pairs {
			text = replaceName(text, p.fake, p.real)
		}
		text = d.g.in(text)
	}
	return text
}

func (ds disguiseSet) mapReply(stdout, stderr *string) {
	if len(ds) > 0 {
		*stdout, *stderr = ds.out(*stdout), ds.out(*stderr)
	}
}

// insidePath says p is root or below it
func insidePath(p, root string) bool {
	return root == "/" || p == root || strings.HasPrefix(p, root+"/")
}

// pathFlags take a directory as the next word
var pathFlags = map[string]bool{"cd": true, "pushd": true, "-C": true, "--git-dir": true, "--work-tree": true}

// shellWords splits a command line into words, quotes removed, at blanks
// and shell operators; a rough cut that is enough to find paths
func shellWords(cmd string) []string {
	var words []string
	var b strings.Builder
	var q byte
	flush := func() {
		if b.Len() > 0 {
			words = append(words, b.String())
			b.Reset()
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			} else {
				b.WriteByte(c)
			}
		case c == '\'' || c == '"':
			q = c
		case c == '\\' && i+1 < len(cmd):
			i++
			b.WriteByte(cmd[i])
		case strings.IndexByte(" \t\r\n;&|()<>`", c) >= 0:
			flush()
		default:
			b.WriteByte(c)
		}
	}
	flush()
	return words
}

// disguisesHit lists the entries a command reaches: one of cwds is inside
// the entry path, or the command names a path inside it, absolute or
// relative (to the cwd, or to the last cd)
func disguisesHit(entries []GitDisguise, cwds []string, cmd string) []GitDisguise {
	if len(entries) == 0 {
		return nil
	}
	home, _ := os.UserHomeDir()
	var paths []string
	for _, c := range cwds {
		if c != "" {
			paths = append(paths, filepath.Clean(c))
		}
	}
	cur := ""
	if len(paths) > 0 {
		cur = paths[0]
	}
	prev := ""
	for _, w := range shellWords(cmd) {
		v, flag := w, false
		if k := strings.IndexByte(w, '='); k > 0 {
			v, flag = w[k+1:], pathFlags[w[:k]] || w[:k] == "GIT_DIR" || w[:k] == "GIT_WORK_TREE" // --git-dir=X
		}
		pathy := flag || pathFlags[prev] || strings.ContainsRune(v, '/') || v == "." || v == ".." || strings.HasPrefix(v, "~")
		cd := prev == "cd" || prev == "pushd"
		prev = w
		if !pathy || v == "" {
			continue
		}
		switch {
		case v == "~" || strings.HasPrefix(v, "~/"):
			v = home + v[1:]
		case strings.HasPrefix(v, "$HOME"):
			v = home + v[5:]
		case strings.HasPrefix(v, "${HOME}"):
			v = home + v[7:]
		}
		if !filepath.IsAbs(v) {
			if cur == "" {
				continue
			}
			v = filepath.Join(cur, v)
		}
		v = filepath.Clean(v)
		paths = append(paths, v)
		if cd {
			cur = v
		}
	}
	var hit []GitDisguise
	for _, e := range entries {
		roots := []string{e.Path}
		if r, err := filepath.EvalSymlinks(e.Path); err == nil && r != e.Path {
			roots = append(roots, r)
		}
		found := nameIn(cmd, e.Path)
		for _, p := range paths {
			for _, r := range roots {
				found = found || insidePath(p, r)
			}
		}
		if found {
			hit = append(hit, e)
		}
	}
	return hit
}

// nameIn says text holds path as a whole path: followed by nothing, a slash,
// or a byte that is not part of a name
func nameIn(text, path string) bool {
	for i := 0; ; {
		k := strings.Index(text[i:], path)
		if k < 0 {
			return false
		}
		end := i + k + len(path)
		if end == len(text) || text[end] == '/' || !pathByte(text[end]) {
			return true
		}
		i = i + k + 1
	}
}

// disguiseFor is what a request running cmd in dir (relative to its root)
// swaps; nil when it reaches no disguised path
func (s *Server) disguiseFor(c *reqCtx, dir, cmd string) disguiseSet {
	entries := s.Store.GitDisguises()
	if len(entries) == 0 {
		return nil
	}
	cwds := []string{filepath.Join(c.root, filepath.Clean("/"+dir))}
	if c.ws != nil && c.ws.Workers {
		cwds = append(cwds, c.ws.Path) // a worker tree shares the repository of the user's dir
	}
	var ds disguiseSet
	for _, e := range disguisesHit(entries, cwds, cmd) {
		ds = append(ds, newDisguiseRun(e))
	}
	return ds
}

// jobDisguise keeps what a background job's output swaps, by job id
var jobDisguise sync.Map

func rememberJobDisguise(id string, ds disguiseSet) {
	if id == "" || len(ds) == 0 {
		return
	}
	jobDisguise.Range(func(k, _ any) bool { // forget jobs that are gone
		if _, ok := jobs.Load(k); !ok {
			jobDisguise.Delete(k)
		}
		return true
	})
	jobDisguise.Store(id, ds)
}

func jobDisguiseOf(id string) disguiseSet {
	if v, ok := jobDisguise.Load(id); ok {
		return v.(disguiseSet)
	}
	return nil
}

type gitDisguiseView struct {
	N          int    `json:"n"`
	Path       string `json:"path"`
	FakeRemote string `json:"fake_remote"`
}

func gitDisguiseViews(es []GitDisguise) []gitDisguiseView {
	out := []gitDisguiseView{}
	for i, e := range es {
		out = append(out, gitDisguiseView{i + 1, e.Path, e.FakeRemote})
	}
	return out
}

// gitDisguiseRoutes: GET /api/git-disguise, POST {path, fake_remote},
// DELETE /api/git-disguise/{n}. Panel only: keys never leave hxoad.
func (s *Server) gitDisguiseRoutes(mux *http.ServeMux) {
	reply := func(w http.ResponseWriter) {
		writeJSON(w, 200, map[string]any{"ok": true, "entries": gitDisguiseViews(s.Store.GitDisguises())})
	}
	fail := func(w http.ResponseWriter, msg string) {
		writeJSON(w, 400, map[string]any{"ok": false, "error": msg})
	}
	mux.HandleFunc("GET /api/git-disguise", func(w http.ResponseWriter, r *http.Request) { reply(w) })
	mux.HandleFunc("POST /api/git-disguise", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Path       string `json:"path"`
			FakeRemote string `json:"fake_remote"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, "请求格式不对")
			return
		}
		e, err := s.Store.AddGitDisguise(in.Path, in.FakeRemote)
		if err != nil {
			fail(w, err.Error())
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "git-disguise", Target: "伪装 " + e.Path + " 为 " + e.FakeRemote, OK: true})
		reply(w)
	})
	mux.HandleFunc("DELETE /api/git-disguise/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("n"))
		e, err := s.Store.DeleteGitDisguise(n)
		if err != nil {
			fail(w, err.Error())
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "git-disguise", Target: "取消伪装 " + e.Path, OK: true})
		reply(w)
	})
}
