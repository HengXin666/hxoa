package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/ghapp"
	"github.com/HengXin666/hxoa/internal/proto"
)

const testToken = "app-token-for-tests"

func testApp() *ghAppRun {
	return &ghAppRun{cfg: &ghapp.Config{Slug: "hx-agent", BotID: 9001}, token: testToken}
}

// isolatedGit is an env whose global git config hands out the owner's own credential
func isolatedGit(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	cfg := "[credential]\n\thelper = \"!f() { echo username=owner; echo password=$OWNER_CRED; }; f\"\n[user]\n\tname = Owner\n\temail = owner@example.com\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") && !strings.HasPrefix(e, "HOME=") && !strings.HasPrefix(e, "XDG_CONFIG_HOME=") {
			env = append(env, e)
		}
	}
	return append(env, "HOME="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "OWNER_CRED=owner-cred")
}

func appGit(t *testing.T, env []string, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env, cmd.Dir, cmd.Stdin = env, t.TempDir(), strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// credFor asks git for the credential of host and returns its username and secret
func credFor(t *testing.T, env []string, host string) (string, string) {
	t.Helper()
	got := map[string]string{}
	for _, l := range strings.Split(appGit(t, env, "protocol=https\nhost="+host+"\n\n", "credential", "fill"), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	return got["username"], got["pass"+"word"]
}

func TestGitHubCredentialIsTheAppToken(t *testing.T) {
	base := isolatedGit(t)
	if u, p := credFor(t, base, "github.com"); u != "owner" || p != "owner-cred" {
		t.Fatalf("without the App git should use the owner's helper, got %s %s", u, p)
	}
	if u, p := credFor(t, testApp().env(base), "github.com"); u != "x-access-token" || p != testToken {
		t.Fatalf("with the App github.com should get the App token, got %s %s", u, p)
	}
	if u, _ := credFor(t, testApp().env(base), "gitlab.com"); u != "owner" {
		t.Fatalf("other hosts keep the owner's helper, got %s", u)
	}
}

func TestCommitsAreTheBots(t *testing.T) {
	env := testApp().env(isolatedGit(t))
	for _, v := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		if out := appGit(t, env, "", "var", v); !strings.HasPrefix(out, "hx-agent[bot] <9001+hx-agent[bot]@users.noreply.github.com>") {
			t.Fatalf("%s = %q", v, out)
		}
	}
}

func TestEarlierCommandConfigStays(t *testing.T) {
	base := append(isolatedGit(t), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.pager", "GIT_CONFIG_VALUE_0=cat")
	env := testApp().env(base)
	if out := appGit(t, env, "", "config", "--get", "core.pager"); out != "cat\n" {
		t.Fatalf("core.pager = %q", out)
	}
	n := 0
	for _, e := range env {
		if strings.HasPrefix(e, "GIT_CONFIG_COUNT=") {
			n++
			if e != "GIT_CONFIG_COUNT=3" {
				t.Fatalf("got %s", e)
			}
		}
	}
	if n != 1 {
		t.Fatalf("GIT_CONFIG_COUNT appears %d times", n)
	}
}

func TestNoAppLeavesEnvAlone(t *testing.T) {
	var r *ghAppRun
	base := []string{"A=1"}
	if got := r.env(base); len(got) != 1 || r.mask("x") != "x" || r.notice() != "" {
		t.Fatalf("nil run changed something: %v", got)
	}
}

func TestExecOutputHidesToken(t *testing.T) {
	root := t.TempDir()
	r, err := doExecIn(root, "tok", &proto.ExecReq{Cmd: `echo "t=$GH_TOKEN"; echo "e=$GITHUB_TOKEN" >&2`, Timeout: 10}, nil, testApp(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.Stdout+r.Stderr, testToken) || !strings.Contains(r.Stdout, "t=[gh-app-token]") || !strings.Contains(r.Stderr, "e=[gh-app-token]") {
		t.Fatalf("stdout %q stderr %q", r.Stdout, r.Stderr)
	}
}

func TestGitHubOrigin(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/HengXin666/hxoa.git":  "HengXin666/hxoa",
		"https://x-access-token@github.com/a/b":       "a/b",
		"git@github.com:HengXin666/HXLoLis.git":       "HengXin666/HXLoLis",
		"ssh://git@github.com/a/b.c.git":              "a/b.c",
		"https://gitlab.com/a/b.git":                  "",
		"https://github.com.evil.example.com/a/b.git": "",
	} {
		m := githubRemote.FindStringSubmatch(url)
		got := ""
		if m != nil {
			got = m[1] + "/" + m[2]
		}
		if got != want {
			t.Errorf("%s -> %q, want %q", url, got, want)
		}
	}
}

// appServer is a Server whose App is installed on HengXin666/hxoa only
func appServer(t *testing.T) *Server {
	t.Helper()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations/7/access_tokens":
			fmt.Fprintf(w, `{"token":"app-token-for-tests","expires_at":%q,"repository_selection":"selected"}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case "/installation/repositories":
			fmt.Fprint(w, `{"repositories":[{"full_name":"HengXin666/hxoa"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gh.Close)
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	kp := filepath.Join(dir, "app.pem")
	os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
	cfg := &ghapp.Config{AppID: 42, InstallationID: 7, KeyPath: kp, Account: "HengXin666", Slug: "hx-agent", BotID: 9001}
	if err := ghapp.Save(filepath.Join(dir, ghapp.FileName), cfg); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: store}
	s.ghAppSource().Client.API = gh.URL
	return s
}

func repoWithOrigin(t *testing.T, url string) string {
	t.Helper()
	d := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		if out, err := exec.Command("git", append([]string{"-C", d}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	return d
}

func TestAppOnlyInsideTheInstallation(t *testing.T) {
	s := appServer(t)
	if r := s.ghAppRunFor(repoWithOrigin(t, "git@github.com:HengXin666/hxoa.git"), "", ""); r == nil || r.token == "" {
		t.Fatalf("an installed repo should get the token: %+v", r)
	}
	if r := s.ghAppRunFor(t.TempDir(), "", ""); r == nil || r.token == "" {
		t.Fatalf("a directory with no GitHub origin should get the token: %+v", r)
	}
	r := s.ghAppRunFor(repoWithOrigin(t, "https://github.com/HengXin666/other.git"), "", "")
	if r == nil || r.token != "" || !strings.Contains(r.notice(), "没装到 HengXin666/other") {
		t.Fatalf("a repo outside the installation runs as the owner with a note: %+v", r)
	}
}

func TestNoAppConfigured(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if r := (&Server{Store: store}).ghAppRunFor(t.TempDir(), "", ""); r != nil {
		t.Fatalf("no config should change nothing: %+v", r)
	}
}

// coauthorApp is the test App crediting two people, its kit under a temp dir
func coauthorApp(t *testing.T) *ghAppRun {
	app := testApp()
	app.coauthors = []string{"Owner <1+owner@users.noreply.github.com>", "Pal <pal@example.com>"}
	app.kit = t.TempDir()
	return app
}

func runSh(t *testing.T, env []string, dir, script string) string {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Env, cmd.Dir = env, dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

func TestEveryBotCommitCreditsCoauthors(t *testing.T) {
	app := coauthorApp(t)
	env := app.env(isolatedGit(t))
	d := t.TempDir()
	runSh(t, env, d, "git init -q repo && mkdir -p repo/.git/hooks && printf '#!/bin/sh\\necho own-hook >> \"$(git rev-parse --git-dir)/ran\"\\n' > repo/.git/hooks/commit-msg && chmod +x repo/.git/hooks/commit-msg")
	for _, c := range []string{
		"cd repo && git commit -q --allow-empty -m one",
		"git -C repo commit -q --allow-empty -m two",
		"(cd repo; echo x > f; git add f; git commit -q --no-verify -m three)",
		"git -C repo commit -q --amend --no-edit",
		"sh -c 'cd repo && git commit -q --allow-empty -F - <<EOF\nfour\n\nCo-authored-by: Pal <pal@example.com>\nEOF'",
	} {
		runSh(t, env, d, c)
	}
	log := runSh(t, env, d, "git -C repo log --format='%an|%B@@'")
	commits := strings.Split(strings.TrimSpace(log), "@@")
	if len(commits) != 5 { // four, three (amended, --no-verify), two, one and the empty tail
		t.Fatalf("log: %s", log)
	}
	for _, c := range commits {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.HasPrefix(c, "hx-agent[bot]|") {
			t.Errorf("not the bot's: %q", c)
		}
		for _, a := range app.coauthors {
			if n := strings.Count(c, "Co-authored-by: "+a); n != 1 {
				t.Errorf("%q credits %s %d times", c, a, n)
			}
		}
	}
	if ran := runSh(t, env, d, "cat repo/.git/ran"); strings.Count(ran, "own-hook") != 4 {
		t.Errorf("the repo's own commit-msg hook should still run on each verified commit: %q", ran)
	}
}

func TestOwnHooksPathStillRuns(t *testing.T) {
	app := coauthorApp(t)
	env := app.env(isolatedGit(t))
	d := t.TempDir()
	runSh(t, env, d, "git init -q . && mkdir hk && printf '#!/bin/sh\\nexit 1\\n' > hk/pre-commit && chmod +x hk/pre-commit && git config core.hooksPath hk")
	cmd := exec.Command("bash", "-c", "git commit -q --allow-empty -m blocked")
	cmd.Env, cmd.Dir = env, d
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the repo's core.hooksPath pre-commit should still block: %s", out)
	}
}

func TestNoCoauthorsLeavesGitAlone(t *testing.T) {
	app := testApp()
	app.kit = t.TempDir()
	env := app.env(isolatedGit(t))
	d := t.TempDir()
	runSh(t, env, d, "git init -q . && git commit -q --allow-empty -m solo")
	if out := runSh(t, env, d, "git log -1 --format=%B; git config --get core.hooksPath || true"); strings.Contains(out, "Co-authored-by") || strings.Contains(out, app.kit) {
		t.Fatalf("an empty list credits nobody and adds no hooks: %q", out)
	}
}

// fakeGh is a gh earlier on PATH than the kit's would find after stepping aside: it prints its args
func fakeGh(t *testing.T, env []string) []string {
	t.Helper()
	d := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1 $2\" = \"pr view\" ]; then printf 'feat: a\\nfix: b\\n'; exit 0; fi\nprintf '%s\\n' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "PATH="); ok {
			bin, rest, _ := strings.Cut(v, ":")
			e = "PATH=" + bin + ":" + d + ":" + rest
		}
		out = append(out, e)
	}
	return out
}

func TestSquashMergeCreditsCoauthors(t *testing.T) {
	app := coauthorApp(t)
	env := fakeGh(t, app.env(isolatedGit(t)))
	want := "--body\n* feat: a\n* fix: b\n\nCo-authored-by: Owner <1+owner@users.noreply.github.com>\nCo-authored-by: Pal <pal@example.com>\n"
	for _, c := range []string{"gh pr merge 12 --squash", "cd /tmp && gh pr merge 12 --squash -R a/b"} {
		if out := runSh(t, env, t.TempDir(), c); !strings.HasSuffix(out, want) {
			t.Errorf("%s: %q", c, out)
		}
	}
	for _, c := range []string{"gh pr merge 12 --squash --body mine", "gh pr merge 12 --rebase", "gh pr view 12", "gh issue list"} {
		if out := runSh(t, env, t.TempDir(), c); strings.Contains(out, "Co-authored-by") {
			t.Errorf("%s should pass through untouched: %q", c, out)
		}
	}
}

func TestCoauthorsDefaultToOwnerAndSkipTheBot(t *testing.T) {
	s := appServer(t)
	old := ghOwnerLookup
	t.Cleanup(func() { ghOwnerLookup = old })
	ghOwnerLookup = func(context.Context) (string, error) {
		return "HengXin666 <66+HengXin666@users.noreply.github.com>", nil
	}
	r := s.ghAppRunFor(t.TempDir(), "", "")
	if len(r.coauthors) != 1 || r.coauthors[0] != "HengXin666 <66+HengXin666@users.noreply.github.com>" {
		t.Fatalf("default: %v", r.coauthors)
	}
	cfg, _ := ghapp.Load(s.ghAppSource().Path)
	list := []string{"hx-agent[bot] <9001+hx-agent[bot]@users.noreply.github.com>", "A <a@b.c>"}
	cfg.Coauthors = &list
	if got := s.coauthors(cfg, t.TempDir()); len(got) != 1 || got[0] != "A <a@b.c>" {
		t.Fatalf("configured list without the bot: %v", got)
	}
	cfg.Coauthors = &[]string{}
	if got := s.coauthors(cfg, t.TempDir()); len(got) != 0 {
		t.Fatalf("off: %v", got)
	}
}
