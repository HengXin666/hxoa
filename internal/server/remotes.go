package server

import (
	"context"
	"os/exec"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Remote is one git remote of a workspace root, read from `git remote -v`.
// GitHub remotes carry Repo (owner/name) and Web; others only Host and Path.
// Kept as workspace metadata so later features (a peer hxoad cloning the same
// repository) can use it without asking the machine again.
type Remote struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Host string `json:"host,omitempty"`
	Path string `json:"path,omitempty"`
	Repo string `json:"repo,omitempty"` // owner/name, GitHub only
	Web  string `json:"web,omitempty"`  // https://github.com/owner/name, GitHub only
}

// remoteEvery is how often one workspace's remotes are read again at most.
const remoteEvery = 30 * time.Second

var (
	scpURL   = regexp.MustCompile(`^(?:[\w.-]+@)?([\w.-]+):(.+)$`)
	credPart = regexp.MustCompile(`^[^@/]*@`)
)

// parseRemote splits a remote url into host and path; local paths have no host.
func parseRemote(name, url string) Remote {
	r := Remote{Name: name, URL: url}
	u := url
	if i := strings.Index(u, "://"); i >= 0 {
		u = credPart.ReplaceAllString(u[i+3:], "")
		host, path, _ := strings.Cut(u, "/")
		if h, _, ok := strings.Cut(host, ":"); ok {
			host = h
		}
		r.Host, r.Path = strings.ToLower(host), path
	} else if m := scpURL.FindStringSubmatch(u); m != nil && len(m[1]) > 1 && !strings.HasPrefix(u, "/") && !strings.HasPrefix(u, ".") {
		r.Host, r.Path = strings.ToLower(m[1]), m[2]
	}
	if r.Host == "" {
		r.Path = strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git")
	} else {
		r.Path = strings.TrimSuffix(strings.Trim(r.Path, "/"), ".git")
	}
	if r.Host == "github.com" || r.Host == "www.github.com" || r.Host == "ssh.github.com" {
		if p := strings.Split(r.Path, "/"); len(p) == 2 && p[0] != "" && p[1] != "" {
			r.Repo = r.Path
			r.Web = "https://github.com/" + r.Repo
		}
	}
	// never keep a token embedded in an http(s) url; ssh users stay
	if i := strings.Index(url, "://"); i >= 0 && strings.HasPrefix(url, "http") && credPart.MatchString(url[i+3:]) {
		r.URL = url[:i+3] + credPart.ReplaceAllString(url[i+3:], "")
	}
	return r
}

// parseRemotes reads `git remote -v` output: one entry per remote (its fetch
// url), origin first, then by name.
func parseRemotes(out string) []Remote {
	seen := map[string]bool{}
	var rs []Remote
	for _, ln := range strings.Split(out, "\n") {
		f := strings.Fields(ln)
		if len(f) < 2 || seen[f[0]] || (len(f) > 2 && f[2] == "(push)") {
			continue
		}
		seen[f[0]] = true
		rs = append(rs, parseRemote(f[0], f[1]))
	}
	sort.SliceStable(rs, func(i, j int) bool {
		if (rs[i].Name == "origin") != (rs[j].Name == "origin") {
			return rs[i].Name == "origin"
		}
		return rs[i].Name < rs[j].Name
	})
	return rs
}

// SetRemotes stores a workspace's remotes; it writes state.json only on change.
func (s *Store) SetRemotes(id string, rs []Remote, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.ws[id]
	if w == nil {
		return
	}
	changed := !reflect.DeepEqual(w.Remotes, rs)
	w.Remotes, w.RemotesAt = rs, at
	if changed {
		s.dirty = true
		s.saveLocked()
	}
}

// remoteScan reads workspace remotes in the background, one at a time per workspace.
type remoteScan struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// refreshRemotes reads the workspace root's remotes unless it did so lately.
// A failed read (not a repository, git missing) keeps what was stored.
func (s *Server) refreshRemotes(ws *Workspace, force bool) {
	if s.Store == nil || ws == nil || ws.Path == "" {
		return
	}
	g := &s.remotes
	g.mu.Lock()
	if g.last == nil {
		g.last = map[string]time.Time{}
	}
	if !force && time.Since(g.last[ws.ID]) < remoteEvery {
		g.mu.Unlock()
		return
	}
	g.last[ws.ID] = time.Now()
	g.mu.Unlock()
	id, dir := ws.ID, ws.Path
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "-v").Output()
		if err != nil {
			return
		}
		s.Store.SetRemotes(id, parseRemotes(string(out)), time.Now())
	}()
}

// refreshAllRemotes fills in every workspace once, at startup.
func (s *Server) refreshAllRemotes() {
	if s.Store == nil {
		return
	}
	ws, _ := s.Store.Snapshot()
	for i := range ws {
		s.refreshRemotes(&ws[i], true)
	}
}

// spaceRemotes maps workspace names (what the overview groups by) to their remotes.
func spaceRemotes(store *Store) map[string][]Remote {
	out := map[string][]Remote{}
	if store == nil {
		return out
	}
	ws, _ := store.Snapshot()
	for _, w := range ws {
		if len(w.Remotes) > 0 {
			out[w.Name] = w.Remotes
		}
	}
	return out
}
