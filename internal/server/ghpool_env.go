package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HengXin666/hxoa/internal/ghapp"
	"github.com/HengXin666/hxoa/internal/ghpool"
)

// The pool spreads GitHub reads over every App and the owner's own gh login, each with its own rate limit.
// A write keeps a fixed identity by role: the author App commits, pushes and opens PRs, the review App reviews

const (
	ownerMember   = "owner"
	poolStaleAge  = time.Minute      // how old a rate limit reading may be before it is read again
	ownerTokenAge = 10 * time.Minute // how long the owner's gh token is reused before gh is asked again
)

// roleApp is one configured App as a command could use it now
type roleApp struct {
	role string
	src  *ghapp.Source
	cfg  *ghapp.Config
	tok  *ghapp.Token
	err  error
}

func (a *roleApp) member() string { return "app:" + a.cfg.Slug }

// roleSource is the Source of role's App file, made once per file
func (s *Server) roleSource(role string) *ghapp.Source {
	if role == ghapp.RoleAuthor {
		return s.ghAppSource()
	}
	st := &s.ghApp
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.roles == nil {
		st.roles = map[string]*ghapp.Source{}
	}
	if src := st.roles[role]; src != nil {
		return src
	}
	name, _ := ghapp.RoleFile(role)
	src := &ghapp.Source{Path: filepath.Join(s.Store.DataDir(), name), Client: &ghapp.Client{API: s.ghAppSource().Client.API}}
	st.roles[role] = src
	return src
}

// ghApps is every configured App with its token, author first
func (s *Server) ghApps(ctx context.Context) []*roleApp {
	var out []*roleApp
	for _, role := range ghapp.Roles(s.Store.DataDir()) {
		src := s.roleSource(role)
		cfg, tok, err := src.Get(ctx)
		if cfg == nil && err == nil {
			continue
		}
		out = append(out, &roleApp{role: role, src: src, cfg: cfg, tok: tok, err: err})
	}
	return out
}

// appFor is the App that writes as role: that role's own, else the author's
func appFor(apps []*roleApp, role string) *roleApp {
	var author *roleApp
	for _, a := range apps {
		if a.role == role && a.cfg != nil {
			return a
		}
		if a.role == ghapp.RoleAuthor {
			author = a
		}
	}
	return author
}

// ghOwnerToken asks the owner's own gh login for its token; tests replace it
var ghOwnerToken = func(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", "auth", "token")
	cmd.Env = ownerEnv()
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// ownerEnv is hxoad's environment without a token that would hide the owner's own gh login
func ownerEnv() []string {
	var env []string
	for _, e := range scrubEnv(os.Environ()) {
		if !strings.HasPrefix(e, "GH_TOKEN=") && !strings.HasPrefix(e, "GITHUB_TOKEN=") {
			env = append(env, e)
		}
	}
	return env
}

func (s *Server) ownerToken() string {
	st := &s.ghApp
	st.mu.Lock()
	defer st.mu.Unlock()
	if time.Since(st.ownerTokAt) > ownerTokenAge {
		st.ownerTokAt = time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		st.ownerTok, _ = ghOwnerToken(ctx)
		cancel()
	}
	return st.ownerTok
}

// poolMember is one identity the pool can hand a read to
type poolMember struct {
	name  string
	token string
	app   *roleApp // nil for the owner
}

// poolMembers are the Apps with a live token and, unless the owner opted out, the owner's login.
// The pool's members are set to them, keeping what was read about their limits
func (s *Server) poolMembers(apps []*roleApp) []poolMember {
	conf, err := ghapp.LoadPool(s.Store.DataDir())
	if err != nil {
		conf = &ghapp.Pool{}
	}
	var out []poolMember
	var set []ghpool.Member
	seen := map[string]bool{}
	for _, a := range apps {
		if a.tok == nil || seen[a.member()] {
			continue
		}
		seen[a.member()] = true
		out = append(out, poolMember{name: a.member(), token: a.tok.Value, app: a})
		set = append(set, ghpool.Member{Name: a.member(), Weight: conf.Weights[a.member()]})
	}
	if !conf.NoOwner {
		if tok := s.ownerToken(); tok != "" {
			out = append(out, poolMember{name: ownerMember, token: tok})
			set = append(set, ghpool.Member{Name: ownerMember, Weight: conf.Weights[ownerMember], Reserve: conf.Reserve()})
		}
	}
	s.ghApp.pool.Set(set)
	return out
}

// pickRead is the member a read on res in dir should spend, nil when none can
func (s *Server) pickRead(apps []*roleApp, dir string, res ghpool.Resource) *poolMember {
	owner, name, onGitHub := githubOrigin(dir)
	return s.pickReadFor(apps, owner, name, onGitHub, res)
}

// pickReadFor is pickRead for a known repository; onGitHub false lets any App read
func (s *Server) pickReadFor(apps []*roleApp, owner, name string, onGitHub bool, res ghpool.Resource) *poolMember {
	members := s.poolMembers(apps)
	byName := map[string]*poolMember{}
	for i := range members {
		byName[members[i].name] = &members[i]
	}
	allowed := func(n string) bool {
		m := byName[n]
		return m != nil && (m.app == nil || !onGitHub || m.app.tok.Covers(owner, name))
	}
	go s.refreshPool(context.Background(), members, false)
	if n, ok := s.ghApp.pool.Pick(res, allowed); ok {
		return byName[n]
	}
	return nil
}

// refreshPool reads the rate limits of the members whose reading is stale (all of them when force).
// GET /rate_limit does not count against the limit. One refresh runs at a time
func (s *Server) refreshPool(ctx context.Context, members []poolMember, force bool) {
	st := &s.ghApp
	st.mu.Lock()
	if st.refreshing {
		st.mu.Unlock()
		return
	}
	st.refreshing = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		st.refreshing = false
		st.mu.Unlock()
	}()
	stale := map[string]bool{}
	for _, r := range []ghpool.Resource{ghpool.Core, ghpool.GraphQL} {
		for _, n := range st.pool.Stale(r, poolStaleAge) {
			stale[n] = true
		}
	}
	api := s.ghAppSource().Client.API
	if api == "" {
		api = "https://api.github.com"
	}
	for _, m := range members {
		if force || stale[m.name] {
			s.readRateLimit(ctx, api, m)
		}
	}
}

func (s *Server) readRateLimit(ctx context.Context, api string, m poolMember) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(api, "/")+"/rate_limit", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "token "+m.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	s.ghApp.pool.Observe(m.name, resp.Header)
	var body struct {
		Resources map[string]struct {
			Limit     int   `json:"limit"`
			Remaining int   `json:"remaining"`
			Reset     int64 `json:"reset"`
		} `json:"resources"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&body) != nil {
		return
	}
	for _, r := range []ghpool.Resource{ghpool.Core, ghpool.GraphQL} {
		if b, ok := body.Resources[string(r)]; ok {
			s.ghApp.pool.Record(m.name, r, ghpool.Usage{Limit: b.Limit, Remaining: b.Remaining, Reset: time.Unix(b.Reset, 0)})
		}
	}
}

// bgReads is the Server whose pool hxoad's own background gh reads use; set once the agent side starts
var bgReads atomic.Pointer[Server]

// bgReadEnv is what a background gh call adds to its environment, nothing before the agent side starts
func bgReadEnv(args []string) []string {
	if s := bgReads.Load(); s != nil {
		return s.ghReadEnv(args)
	}
	return nil
}

// ghReadEnv is the token a gh command hxoad runs on its own (args without "gh") should read with:
// GH_TOKEN of the pool's pick, or nothing for the owner's own login. Writes, and reads whose repository
// cannot be told from the arguments (a viewer query reads the owner's own account), stay the owner's
func (s *Server) ghReadEnv(args []string) []string {
	use := ghpool.Classify("gh " + shJoin(args))
	owner, name, ok := repoOfArgs(args)
	if !use.Read() || !ok {
		return nil
	}
	apps := s.ghApps(context.Background())
	if len(apps) == 0 {
		return nil
	}
	m := s.pickReadFor(apps, owner, name, true, use.Res)
	if m == nil || m.app == nil {
		return nil
	}
	return []string{"GH_TOKEN=" + m.token, "GITHUB_TOKEN=" + m.token}
}

var repoPath = regexp.MustCompile(`^/?repos/([^/]+)/([^/?]+)`)

// repoOfArgs is the repository a gh call names with -R or a repos/<owner>/<name> path
func repoOfArgs(args []string) (string, string, bool) {
	for i, a := range args {
		v := ""
		switch {
		case (a == "-R" || a == "--repo") && i+1 < len(args):
			v = args[i+1]
		case strings.HasPrefix(a, "--repo="):
			v = strings.TrimPrefix(a, "--repo=")
		}
		if o, n, ok := strings.Cut(v, "/"); ok && o != "" && n != "" && !strings.Contains(n, "/") {
			return o, n, true
		}
		if m := repoPath.FindStringSubmatch(a); m != nil {
			return m[1], m[2], true
		}
	}
	return "", "", false
}

func shJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shQuote(a)
	}
	return strings.Join(q, " ")
}
