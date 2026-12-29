package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Issues and pull requests each lane works on, read from its commands, their
// output and its checkpoints, with titles and states asked from GitHub.

const (
	actLinksMax   = 6
	ghOpenTTL     = 2 * time.Minute
	ghDoneTTL     = 30 * time.Minute
	ghFailTTL     = 10 * time.Minute
	ghCallTimeout = 15 * time.Second
)

// ActLink is one issue or pull request; Kind, Title and State stay empty until GitHub answers.
type ActLink struct {
	Repo  string    `json:"repo"` // owner/name
	Num   int       `json:"num"`
	Kind  string    `json:"kind,omitempty"`  // issue, pr
	Title string    `json:"title,omitempty"` // empty until GitHub answers
	State string    `json:"state,omitempty"` // open, closed, merged
	URL   string    `json:"url"`
	At    time.Time `json:"at"` // last mention
	// Diagram is the first SVG attachment in an issue body, the architecture or flow chart the repo rule asks for.
	Diagram string `json:"diagram,omitempty"`
}

// actRef is a mention; repo is empty when only the directory says which repository.
type actRef struct {
	repo, dir, kind string
	num             int
	at              time.Time
}

var (
	refURL    = regexp.MustCompile(`github\.com/([\w.-]+/[\w.-]+)/(issues|pull)/(\d+)`)
	refGh     = regexp.MustCompile(`\bgh\s+(issue|pr)\s+(?:view|edit|merge|close|reopen|comment|checks|review|ready|diff|checkout|develop)\s+#?(\d+)\b`)
	refRepo   = regexp.MustCompile(`(?:-R|--repo)[ =]['"]?([\w.-]+/[\w.-]+)`)
	refBranch = regexp.MustCompile(`(?:switch\s+-[cC]|checkout\s+-[bB]|-b)\s+(?:feat|fix|chore|docs|refactor|perf|test|build|ci|style)/(\d+)[-_]`)
	refCloses = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\s+#(\d+)\b`)
	refNamed  = regexp.MustCompile(`(?i)\b(issue|pr)\s*#(\d+)\b`)
	refBare   = regexp.MustCompile(`(?:^|[\s(（,，:：])#(\d+)\b`)
	cdLead    = regexp.MustCompile(`^\s*cd\s+("[^"]+"|'[^']+'|[^\s;&|]+)\s*(?:&&|;)`)
)

// refsIn finds mentions in text an agent wrote; bare also takes a lone #N, for checkpoints.
func refsIn(text string, bare bool) []actRef {
	var out []actRef
	add := func(repo, kind, n string) {
		v, err := strconv.Atoi(n)
		if err != nil || v <= 0 {
			return
		}
		for _, x := range out {
			if x.num == v && x.repo == repo {
				return
			}
		}
		out = append(out, actRef{repo: repo, kind: kind, num: v})
	}
	for _, m := range refURL.FindAllStringSubmatch(text, -1) {
		add(m[1], map[string]string{"issues": "issue", "pull": "pr"}[m[2]], m[3])
	}
	repo := ""
	if m := refRepo.FindStringSubmatch(text); m != nil {
		repo = m[1]
	}
	for _, m := range refGh.FindAllStringSubmatch(text, -1) {
		add(repo, m[1], m[2])
	}
	for _, m := range refBranch.FindAllStringSubmatch(text, -1) {
		add(repo, "issue", m[1])
	}
	for _, m := range refCloses.FindAllStringSubmatch(text, -1) {
		add(repo, "issue", m[1])
	}
	for _, m := range refNamed.FindAllStringSubmatch(text, -1) {
		add(repo, strings.ToLower(m[1]), m[2])
	}
	if bare {
		for _, m := range refBare.FindAllStringSubmatch(text, -1) {
			add(repo, "", m[1])
		}
	}
	return out
}

// execDir is where a command runs: its --dir, then a leading cd.
func execDir(root, dir, cmd string) string {
	d := absIn(root, dir)
	if m := cdLead.FindStringSubmatch(cmd); m != nil {
		p := strings.Trim(m[1], `"'`)
		if strings.HasPrefix(p, "~") || strings.Contains(p, "$") {
			return d
		}
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return filepath.Join(d, p)
	}
	return d
}

// noteRefs records mentions made in dir; the caller holds a.mu.
func (e *actEntry) noteRefs(refs []actRef, dir string, at time.Time) {
	if dir == "" {
		dir = e.dir
	}
	for _, r := range refs {
		r.at = at
		if r.repo == "" {
			r.dir = dir
		}
		kept := []actRef{r}
		for _, x := range e.refs {
			same := x.num == r.num && x.repo == r.repo && x.dir == r.dir
			if !same && len(kept) < 2*actLinksMax {
				kept = append(kept, x)
			} else if same && r.kind == "" {
				kept[0].kind = x.kind
			}
		}
		e.refs = kept
	}
}

// addRefs records mentions found after a command ended, such as the URL gh pr create prints.
func (a *activity) addRefs(k actKey, refs []actRef, dir string, at time.Time) {
	if len(refs) == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.m[k]; e != nil {
		e.noteRefs(refs, dir, at)
	}
}

// links resolves the lane's mentions, newest first; the caller holds a.mu.
func (e *actEntry) links(gh *ghLinks) []ActLink {
	out := []ActLink{}
	seen := map[string]bool{}
	for _, r := range e.refs {
		repo := r.repo
		if repo == "" {
			repo = gh.slug(r.dir)
		}
		key := repo + "#" + strconv.Itoa(r.num)
		if repo == "" || seen[key] {
			continue
		}
		seen[key] = true
		in, ok := gh.info(repo, r.num)
		if in.missing {
			continue
		}
		l := ActLink{Repo: repo, Num: r.num, Kind: r.kind, At: r.at, URL: "https://github.com/" + repo + "/issues/" + strconv.Itoa(r.num)}
		if ok && in.URL != "" {
			l.Kind, l.Title, l.State, l.URL, l.Diagram = in.Kind, in.Title, in.State, in.URL, in.Diagram
		}
		out = append(out, l)
		if len(out) == actLinksMax {
			break
		}
	}
	return out
}

type ghInfo struct {
	Kind, Title, State, URL string
	Diagram                 string
	missing                 bool // GitHub has no such issue, so the mention named the wrong repository
	at                      time.Time
	ttl                     time.Duration
}

type ghSlug struct {
	repo string
	at   time.Time
}

// ghLinks caches what git and gh answer; lookups never block, a miss starts a fetch.
type ghLinks struct {
	mu    sync.Mutex
	slugs map[string]ghSlug
	infos map[string]ghInfo
	busy  map[string]bool
	cis   map[string]ciEntry
	noGh  bool // gh is not installed, so CI is inferred
	sem   chan struct{}
	run   func(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

func newGhLinks() *ghLinks {
	return &ghLinks{slugs: map[string]ghSlug{}, infos: map[string]ghInfo{}, busy: map[string]bool{}, cis: map[string]ciEntry{}, sem: make(chan struct{}, 2), run: runCmd}
}

func runCmd(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = dir
	if name == "gh" {
		if env := bgReadEnv(args); env != nil {
			c.Env = append(os.Environ(), env...)
		}
	}
	return c.Output()
}

// fetch runs fn once per key in the background.
func (g *ghLinks) fetch(key string, fn func(ctx context.Context)) {
	if g.busy[key] {
		return
	}
	g.busy[key] = true
	go func() {
		g.sem <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), ghCallTimeout)
		fn(ctx)
		cancel()
		<-g.sem
		g.mu.Lock()
		delete(g.busy, key)
		g.mu.Unlock()
	}()
}

// notFound tells a 404 from gh api, which prints the error body, from a failure worth retrying.
func notFound(out []byte, err error) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		out = append(out, ee.Stderr...)
	}
	return err != nil && strings.Contains(string(out), "Not Found")
}

var ghRemote = regexp.MustCompile(`github\.com[:/]([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

// slug is the GitHub owner/name of the repository holding dir, "" while unknown.
func (g *ghLinks) slug(dir string) string {
	if dir == "" {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.slugs[dir]
	if !ok || time.Since(s.at) > ghDoneTTL {
		g.fetch("dir:"+dir, func(ctx context.Context) {
			out, _ := g.run(ctx, dir, "git", "remote", "get-url", "origin")
			repo := ""
			if m := ghRemote.FindStringSubmatch(strings.TrimSpace(string(out))); m != nil {
				repo = m[1]
			}
			g.mu.Lock()
			g.slugs[dir] = ghSlug{repo, time.Now()}
			g.mu.Unlock()
		})
	}
	return s.repo
}

// info is what GitHub said about repo#num, refreshed in the background once stale.
func (g *ghLinks) info(repo string, num int) (ghInfo, bool) {
	key := repo + "#" + strconv.Itoa(num)
	g.mu.Lock()
	defer g.mu.Unlock()
	in, ok := g.infos[key]
	if !ok || time.Since(in.at) > in.ttl {
		g.fetch(key, func(ctx context.Context) {
			got := ghInfo{at: time.Now(), ttl: ghFailTTL}
			out, err := g.run(ctx, "", "gh", "api", "repos/"+repo+"/issues/"+strconv.Itoa(num))
			var v struct {
				Title string `json:"title"`
				State string `json:"state"`
				URL   string `json:"html_url"`
				Body  string `json:"body"`
				Pull  *struct {
					Merged *string `json:"merged_at"`
				} `json:"pull_request"`
			}
			if err == nil && json.Unmarshal(out, &v) == nil && v.URL != "" {
				got.Kind, got.Title, got.State, got.URL = "issue", v.Title, v.State, v.URL
				if m := svgAsset.FindStringSubmatch(v.Body); m != nil {
					got.Diagram = firstOf(m[1], m[2], m[3])
				}
				if v.Pull != nil {
					got.Kind = "pr"
					if v.Pull.Merged != nil {
						got.State = "merged"
					}
				}
				got.ttl = ghDoneTTL
				if got.State == "open" {
					got.ttl = ghOpenTTL
				}
			} else if notFound(out, err) {
				got.missing, got.ttl = true, ghDoneTTL
			} else if ok {
				got.Kind, got.Title, got.State, got.URL, got.Diagram = in.Kind, in.Title, in.State, in.URL, in.Diagram
			}
			g.mu.Lock()
			g.infos[key] = got
			g.mu.Unlock()
		})
	}
	return in, ok
}
