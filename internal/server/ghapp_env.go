package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/ghapp"
)

// ghAppState is the GitHub App the commands hxoad runs act as, when the owner set one up
type ghAppState struct {
	once sync.Once
	src  *ghapp.Source

	mu      sync.Mutex
	owner   string    // the owner's GitHub "login <id+login@users.noreply.github.com>", from their own gh login
	ownerAt time.Time // when owner was last asked for, so a failing gh costs one try a minute
}

func (s *Server) ghAppSource() *ghapp.Source {
	s.ghApp.once.Do(func() {
		s.ghApp.src = &ghapp.Source{Path: filepath.Join(s.Store.DataDir(), ghapp.FileName), Client: &ghapp.Client{}}
	})
	return s.ghApp.src
}

// ghAppRun is what one exec gets from the App; nil runs the command as before
type ghAppRun struct {
	cfg       *ghapp.Config
	token     string
	coauthors []string // "name <email>" each, credited on the bot's commits and squash merges
	kit       string   // the directory of the hooks and the gh that credit them (ghapp_kit.go)
	note      string   // one stderr line saying why this command runs without the App
}

// ghAppRunFor decides the App for a command run in dir: off when no App is
// set up, when no live token can be had, or when dir's GitHub origin is
// outside the installation
func (s *Server) ghAppRunFor(dir string) *ghAppRun {
	cfg, tok, err := s.ghAppSource().Get(context.Background())
	if cfg == nil && err == nil {
		return nil
	}
	if tok == nil {
		return &ghAppRun{note: "# GitHub App 令牌取不到, 这次用机主自己的 gh 登录: " + err.Error()}
	}
	if owner, name, ok := githubOrigin(dir); ok && !tok.Covers(owner, name) {
		return &ghAppRun{note: "# GitHub App " + cfg.Slug + " 没装到 " + owner + "/" + name + ", 这次用机主自己的 gh 登录"}
	}
	return &ghAppRun{cfg: cfg, token: tok.Value, coauthors: s.coauthors(cfg, dir), kit: filepath.Join(s.Store.DataDir(), "gh-app-kit")}
}

// coauthors is who the bot's commits credit: the configured list, or by default the owner
func (s *Server) coauthors(cfg *ghapp.Config, dir string) []string {
	list := []string{}
	if cfg.Coauthors != nil {
		list = *cfg.Coauthors
	} else if o := s.ghOwner(dir); o != "" {
		list = []string{o}
	}
	bot := cfg.BotName() + " <" + cfg.BotEmail() + ">"
	out := []string{}
	for _, a := range list {
		if a != bot {
			out = append(out, a)
		}
	}
	return out
}

// ghOwnerLookup asks the owner's own gh login who they are; tests replace it
var ghOwnerLookup = func(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", "api", "user", "--jq", `.login + " <" + (.id|tostring) + "+" + .login + "@users.noreply.github.com>"`)
	var env []string
	for _, e := range scrubEnv(os.Environ()) {
		if !strings.HasPrefix(e, "GH_TOKEN=") && !strings.HasPrefix(e, "GITHUB_TOKEN=") {
			env = append(env, e)
		}
	}
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return ghapp.ParseCoauthor(string(out))
}

// ghOwner is the owner's GitHub identity with its noreply address, which always counts on their
// contribution graph; when gh cannot tell, the git identity of dir
func (s *Server) ghOwner(dir string) string {
	st := &s.ghApp
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.owner == "" && time.Since(st.ownerAt) > time.Minute {
		st.ownerAt = time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		st.owner, _ = ghOwnerLookup(ctx)
		cancel()
	}
	if st.owner != "" {
		return st.owner
	}
	return ownerIdent(dir)
}

// ownerIdent is the owner's git identity in dir, read before the bot's is injected
func ownerIdent(dir string) string {
	get := func(k string) string {
		out, _ := exec.Command("git", "-C", dir, "config", "--get", k).Output()
		return strings.TrimSpace(string(out))
	}
	name, mail := get("user.name"), get("user.email")
	if name == "" || mail == "" {
		return ""
	}
	a, err := ghapp.ParseCoauthor(name + " <" + mail + ">")
	if err != nil {
		return ""
	}
	return a
}

// env adds the token, the git credential and the bot identity to base
func (r *ghAppRun) env(base []string) []string {
	if r == nil || r.token == "" {
		return base
	}
	helper := `!f() { test "$1" = get && echo username=x-access-token && echo "password=$GH_TOKEN"; }; f`
	out := withGitConfig(base, [][2]string{{"credential.https://github.com.helper", ""}, {"credential.https://github.com.helper", helper}})
	if len(r.coauthors) > 0 && r.kit != "" {
		if hooks, bin, err := kitDirs(r.kit); err == nil {
			out = withGitConfig(out, [][2]string{{"core.hooksPath", hooks}})
			out = withPath(out, bin)
			out = append(out, "HXOA_COAUTHORS="+strings.Join(r.coauthors, "\n"))
		}
	}
	name, mail := r.cfg.BotName(), r.cfg.BotEmail()
	return append(out, "GH_TOKEN="+r.token, "GITHUB_TOKEN="+r.token,
		"GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+mail, "GIT_COMMITTER_NAME="+name, "GIT_COMMITTER_EMAIL="+mail)
}

// mask hides the token in what goes back to the agent
func (r *ghAppRun) mask(s string) string {
	if r == nil || r.token == "" {
		return s
	}
	return strings.ReplaceAll(s, r.token, "[gh-app-token]")
}

func (r *ghAppRun) notice() string {
	if r == nil || r.note == "" {
		return ""
	}
	return r.note + "\n"
}

// withGitConfig appends command scope git config entries after the ones env already has
func withGitConfig(env []string, kv [][2]string) []string {
	n := 0
	out := make([]string, 0, len(env)+2*len(kv)+1)
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(v)
			continue
		}
		out = append(out, e)
	}
	for i, p := range kv {
		k := strconv.Itoa(n + i)
		out = append(out, "GIT_CONFIG_KEY_"+k+"="+p[0], "GIT_CONFIG_VALUE_"+k+"="+p[1])
	}
	return append(out, "GIT_CONFIG_COUNT="+strconv.Itoa(n+len(kv)))
}

// withPath puts dir first on PATH
func withPath(env []string, dir string) []string {
	out := make([]string, 0, len(env)+1)
	path := os.Getenv("PATH")
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "PATH="); ok {
			path = v
			continue
		}
		out = append(out, e)
	}
	return append(out, "PATH="+dir+string(os.PathListSeparator)+path)
}

var githubRemote = regexp.MustCompile(`^(?:https://(?:[^@/]+@)?github\.com/|git@github\.com:|ssh://git@github\.com/)([^/]+)/([^/]+?)(?:\.git)?/?$`)

// githubOrigin is the owner and name of dir's origin when it is on GitHub
func githubOrigin(dir string) (string, string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", "", false
	}
	m := githubRemote.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// runDir is the directory an exec runs in, root when rel does not resolve
func runDir(root, rel string) string {
	if rel != "" {
		if d, err := resolve(root, rel, false); err == nil {
			return d
		}
	}
	return root
}
