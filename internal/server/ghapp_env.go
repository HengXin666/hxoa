package server

import (
	"context"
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
}

func (s *Server) ghAppSource() *ghapp.Source {
	s.ghApp.once.Do(func() {
		s.ghApp.src = &ghapp.Source{Path: filepath.Join(s.Store.DataDir(), ghapp.FileName), Client: &ghapp.Client{}}
	})
	return s.ghApp.src
}

// ghAppRun is what one exec gets from the App; nil runs the command as before
type ghAppRun struct {
	cfg      *ghapp.Config
	token    string
	coauthor string // the owner's "name <email>" from git config, credited on the bot's commits
	note     string // one stderr line saying why this command runs without the App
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
	return &ghAppRun{cfg: cfg, token: tok.Value, coauthor: ownerIdent(dir)}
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
	return name + " <" + mail + ">"
}

// gitCommit matches a command that starts with git commit, as hxoa git commit sends it
var gitCommit = regexp.MustCompile(`^(\s*git(?:\s+-[Cc]\s+\S+)*\s+commit)(?:\s|$)`)

// withCoauthor credits the owner on a git commit the bot makes, so it counts on their contribution graph.
// Only a command that starts with git commit gets the trailer; the user's gitconfig and hooks stay as they are
func (r *ghAppRun) withCoauthor(cmd string) string {
	if r == nil || r.token == "" || r.coauthor == "" || strings.Contains(cmd, "Co-authored-by:") {
		return cmd
	}
	m := gitCommit.FindStringSubmatchIndex(cmd)
	if m == nil {
		return cmd
	}
	at := m[3]
	return cmd[:at] + " --trailer " + shQuote("Co-authored-by: "+r.coauthor) + cmd[at:]
}

// env adds the token, the git credential and the bot identity to base
func (r *ghAppRun) env(base []string) []string {
	if r == nil || r.token == "" {
		return base
	}
	helper := `!f() { test "$1" = get && echo username=x-access-token && echo "password=$GH_TOKEN"; }; f`
	out := withGitConfig(base, [][2]string{{"credential.https://github.com.helper", ""}, {"credential.https://github.com.helper", helper}})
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
