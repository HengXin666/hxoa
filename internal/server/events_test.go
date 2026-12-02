package server

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRedactAndClip(t *testing.T) {
	cases := map[string]string{
		"hxoa login hx_0123456789abcdef0123 --base x":                "hxoa login *** --base x",
		"curl -H 'Authorization: Bearer abcdEFGH1234'":               "curl -H 'Authorization: Bearer ***'",
		"PASSWORD=hunter22 ./run":                                    "PASSWORD=*** ./run",
		"git push https://ghp_abcdefghijklmnopqrstuvwxyz@github.com": "git push https://***@github.com",
		"export api_key: sk-abcdefghijklmnopqrstuvwx":                "export api_key: ***",
		"cat AGENTS.md": "cat AGENTS.md",
	}
	for in, want := range cases {
		if got := redact(in); got != want {
			t.Errorf("redact(%q) = %q, want %q", in, got, want)
		}
	}
	if got := clip(strings.Repeat("中", 10), 4); got != "中中中中…" {
		t.Fatalf("clip: %q", got)
	}
}

func TestShellReads(t *testing.T) {
	got := shellReads(`cd blog && cat AGENTS.md | head -5; sed -n 1,40p .agents/skills/hx-wiki/SKILL.md
echo AGENTS.md; rg -n foo "wiki/my page.md" src/a.go; FOO=1 cat ~/.agents/skills/x/references/a.md; cat src/main.go`)
	want := []shellRead{
		{Dir: "blog", Path: "AGENTS.md"},
		{Dir: "blog", Path: ".agents/skills/hx-wiki/SKILL.md"},
		{Dir: "blog", Path: "wiki/my page.md"},
		{Dir: "blog", Path: "~/.agents/skills/x/references/a.md"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("shellReads:\n got %+v\nwant %+v", got, want)
	}
	if got := shellReads(`x=$(cat /h/AGENTS.md)`); len(got) != 1 || got[0].Path != "/h/AGENTS.md" {
		t.Fatalf("subshell: %+v", got)
	}
	for cmd, want := range map[string]string{
		"cd repo && git add -A && git commit -m 'x'": "repo",
		"git -C a/b -c user.name=x commit -q":        "a/b",
		"cd /abs && cd sub && git commit":            "/abs/sub",
	} {
		if d, ok := commitDir(cmd); !ok || d != want {
			t.Errorf("commitDir(%q) = %q %v, want %q", cmd, d, ok, want)
		}
	}
	if _, ok := commitDir("git log --oneline; echo git commit"); ok {
		t.Fatal("not a commit")
	}
	if got := resolveShell("/w/x", "../y", "AGENTS.md"); got != "/w/y/AGENTS.md" {
		t.Fatalf("resolveShell: %s", got)
	}
}

// fakeHome builds HX-Home with area blog linking repo R, which lives elsewhere.
func fakeHome(t *testing.T) (home, repo string) {
	t.Helper()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home, repo = filepath.Join(base, "HX-Home"), filepath.Join(base, "code", "R")
	for _, d := range []string{home + "/.git", home + "/blog", home + "/wiki", home + "/.agents/skills/s/references", home + "/.agents/skills/s/scripts", repo + "/.git", repo + "/src/deep"} {
		os.MkdirAll(d, 0o755)
	}
	for _, f := range []string{home + "/AGENTS.md", home + "/blog/AGENTS.md", home + "/.agents/rules.md", home + "/wiki/index.md",
		home + "/.agents/skills/s/SKILL.md", home + "/.agents/skills/s/references/a.md", home + "/.agents/skills/s/scripts/x.sh",
		repo + "/AGENTS.md", repo + "/src/AGENTS.md", repo + "/src/deep/f.go"} {
		os.WriteFile(f, []byte("x\n"), 0o644)
	}
	os.WriteFile(home+"/repos.tsv", []byte("blog\tR\n"), 0o644)
	if err := os.Symlink(repo, home+"/blog/R"); err != nil {
		t.Fatal(err)
	}
	return home, repo
}

func TestClassifyAndNeeds(t *testing.T) {
	home, repo := fakeHome(t)
	lay := buildLayout([]string{home})
	cls := func(p string) Class {
		real := realPath(p)
		return lay.classify(real, lay.repoOf(real, home, ""))
	}
	want := map[string]Class{
		home + "/AGENTS.md":                        {Kind: "agents_md", Layer: "home"},
		home + "/blog/AGENTS.md":                   {Kind: "agents_md", Layer: "area"},
		home + "/blog/R/AGENTS.md":                 {Kind: "agents_md", Layer: "repo"},
		repo + "/src/AGENTS.md":                    {Kind: "agents_md", Layer: "sub"},
		home + "/.agents/rules.md":                 {Kind: "rules", Scope: home},
		home + "/.agents/skills/s/SKILL.md":        {Kind: "skill", Skill: "s", Role: "skill_md", Scope: home},
		home + "/.agents/skills/s/references/a.md": {Kind: "skill", Skill: "s", Role: "reference", Scope: home},
		home + "/.agents/skills/s/scripts/x.sh":    {Kind: "skill", Skill: "s", Role: "script", Scope: home},
		home + "/wiki/index.md":                    {Kind: "wiki"},
		repo + "/src/deep/f.go":                    {Kind: "other"},
	}
	for p, w := range want {
		if got := cls(p); got != w {
			t.Errorf("classify(%s) = %+v, want %+v", strings.TrimPrefix(p, filepath.Dir(home)), got, w)
		}
	}
	real := realPath(home + "/blog/R/src/deep/f.go")
	r := lay.repoOf(real, home, "")
	if r.Area != "blog" || r.Name != "R" || r.Root != repo || r.Home != home {
		t.Fatalf("repoOf: %+v", r)
	}
	var got []string
	for _, n := range needs(real, r) {
		got = append(got, n.Layer+":"+strings.TrimPrefix(n.Real, filepath.Dir(home)+"/"))
	}
	if w := []string{"home:HX-Home/AGENTS.md", "area:HX-Home/blog/AGENTS.md", "repo:code/R/AGENTS.md", "sub:code/R/src/AGENTS.md"}; !reflect.DeepEqual(got, w) {
		t.Fatalf("needs: %v", got)
	}
	if r := lay.repoOf(realPath(home+"/console/x.ts"), home, ""); r.Area != "home" {
		t.Fatalf("home repo: %+v", r)
	}
}

func TestChainsAndSessions(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	agents := &Class{Kind: "agents_md"}
	repo := &RepoRef{Area: "blog", Name: "R", Root: "/r"}
	need := []Need{{"home", "/h/AGENTS.md"}, {"area", "/h/blog/AGENTS.md"}, {"repo", "/r/AGENTS.md"}}
	evs := []Event{
		{TS: at(0), Tok: "a", Op: "connect", Via: "login"},
		{TS: at(0), Tok: "a", Op: "read", Via: "login", Real: "/h/AGENTS.md", Class: agents},
		{TS: at(1), Tok: "a", Op: "exec", Real: "/h/blog/AGENTS.md", Class: agents},
		{TS: at(2), Tok: "a", Op: "write", Repo: repo, Need: need, Path: "src/a.go"},
		{TS: at(3), Tok: "a", Op: "read", Real: "/r/AGENTS.md", Class: agents},
		{TS: at(4), Tok: "a", Op: "write", Repo: repo, Need: need},
		// after a 40 minute gap: a new session that reads everything first
		{TS: at(44), Tok: "a", Op: "read", Real: "/h/AGENTS.md", Class: agents},
		{TS: at(45), Tok: "a", Op: "read", Real: "/h/blog/AGENTS.md", Class: agents},
		{TS: at(45), Tok: "a", Op: "read", Real: "/r/AGENTS.md", Class: agents},
		{TS: at(46), Tok: "a", Op: "write", Repo: repo, Need: need},
		{TS: at(5), Tok: "b", Op: "write", Repo: repo, Need: need},
	}
	ss := Sessionize(evs, SessionGap)
	if len(ss) != 3 {
		t.Fatalf("sessions: %d", len(ss))
	}
	byID := map[string]Session{}
	for _, s := range ss {
		byID[s.ID] = s
	}
	first := byID["a-"+itoa(int(at(0).Unix()))]
	if len(first.Chains) != 1 || first.Chains[0].OK || first.Verdict != "missed" {
		t.Fatalf("first: %+v", first)
	}
	var states []string
	for _, l := range first.Chains[0].Layers {
		states = append(states, l.Layer+"="+l.State)
	}
	if w := []string{"home=delivered", "area=read", "repo=missed"}; !reflect.DeepEqual(states, w) {
		t.Fatalf("layers: %v", states)
	}
	if second := byID["a-"+itoa(int(at(44).Unix()))]; second.Verdict != "ok" || !second.Chains[0].OK {
		t.Fatalf("second: %+v", second)
	}
	if b := byID["b-"+itoa(int(at(5).Unix()))]; b.Verdict != "no_agents" {
		t.Fatalf("b: %+v", b)
	}
}

// End to end through the agent API: a project token and its paired home
// token connect, read layers by file API and shell, write, and checkpoint.
func TestEventLogThroughAPI(t *testing.T) {
	s, _ := remoteServer(t)
	home, repo := fakeHome(t)
	hw, _ := s.Store.AddWorkspaceKind("HX-Home", home, false, true, true)
	rw, _ := s.Store.AddWorkspace("R", repo, false, true)
	if _, err := s.Store.UpdateWorkspace(rw.ID, nil, nil, nil, &hw.ID); err != nil {
		t.Fatal(err)
	}
	tok, _ := s.Store.AddToken(rw.ID, "hark")
	ht, _, err := s.Store.HomeToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s.Events = NewEventLog(dir, s.Store)
	do := func(secret, method, path, body string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+secret)
		s.AgentHandler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
	}
	do(ht.Secret, "GET", "/v1/hello", "")
	do(ht.Secret, "GET", "/v1/read?path=AGENTS.md", "") // inferred as the login print
	do(ht.Secret, "POST", "/v1/exec", `{"cmd":"cat blog/AGENTS.md .agents/skills/s/SKILL.md && echo hx_0123456789abcdef0123"}`)
	do(tok.Secret, "GET", "/v1/hello?via=login", "")
	do(tok.Secret, "GET", "/v1/read?path=AGENTS.md&via=login", "")
	do(tok.Secret, "GET", "/v1/read?path=src/deep/f.go", "") // unclassified read: not logged
	do(tok.Secret, "POST", "/v1/write", `{"path":"src/deep/new.go","content":"package x\n","if_match":"new"}`)
	do(tok.Secret, "POST", "/v1/ckpt", `{"phase":"verify","decision":"tests pass","evidence":"go test ./..."}`)
	os.RemoveAll(filepath.Join(repo, ".git"))
	exec.Command("git", "init", "-q", repo).Run()
	do(tok.Secret, "POST", "/v1/exec", `{"cmd":"git add -A && git -c user.name=a -c user.email=a@b commit -qm x","bg":true}`)
	var evs []Event
	for i := 0; i < 50; i++ {
		s.Events.Flush()
		if evs = ReadEvents(dir, time.Now().Add(-time.Hour)); evs[len(evs)-1].Op == "commit" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var ops []string
	for _, e := range evs {
		ops = append(ops, e.WS+":"+e.Op+":"+e.Via+":"+e.Path)
		if strings.Contains(e.Cmd, "hx_0123") {
			t.Fatal("secret in log")
		}
		if e.Tok != tok.ID || e.Label != "hark" {
			t.Fatalf("identity: %+v", e)
		}
	}
	want := []string{"HX-Home:connect:hello:", "HX-Home:read:login:AGENTS.md", "HX-Home:exec::blog/AGENTS.md",
		"HX-Home:exec::.agents/skills/s/SKILL.md", "R:connect:login:", "R:read:login:AGENTS.md",
		"R:write::src/deep/new.go", "R:ckpt::", "R:commit::."}
	if !reflect.DeepEqual(ops, want) {
		t.Fatalf("ops:\n got %v\nwant %v", ops, want)
	}
	if c := evs[len(evs)-1]; c.Code == nil || *c.Code != 0 || len(c.SHA) != 40 || c.Repo.Name != "R" {
		t.Fatalf("commit: %+v", c)
	}
	if evs[0].Link != ht.ID {
		t.Fatalf("link: %+v", evs[0])
	}
	ss := Sessionize(evs, SessionGap)
	if len(ss) != 1 || len(ss[0].Chains) != 1 || ss[0].Verdict != "missed" || len(ss[0].Workspaces) != 2 {
		t.Fatalf("session: %+v", ss)
	}
	var states []string
	for _, l := range ss[0].Chains[0].Layers {
		states = append(states, l.Layer+"="+l.State)
	}
	if w := []string{"home=delivered", "area=read", "repo=delivered", "sub=missed"}; !reflect.DeepEqual(states, w) {
		t.Fatalf("chain: %v", states)
	}
}
