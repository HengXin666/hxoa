package server

import (
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisguisesHit(t *testing.T) {
	es := []GitDisguise{{Path: "/r/acme"}}
	home, _ := os.UserHomeDir()
	cases := []struct {
		cwd, cmd string
		hit      bool
	}{
		{"/r/acme", "git log", true},
		{"/r/acme/sub/dir", "ls", true},
		{"/w/other", "cd /r/acme && git log", true},
		{"/w/other", "git -C /r/acme/sub log", true},
		{"/w", "git -C ../r/acme log", true},
		{"/r", "cd acme; git log", true},
		{"/r", "pushd acme >/dev/null && git status", true},
		{"/r", "git --git-dir=acme/.git log", true},
		{"/r", "git --git-dir acme/.git log", true},
		{"/w", "GIT_DIR=/r/acme/.git git log", true},
		{"/w", "cat '/r/acme/.git/config'", true},
		{"/w", `sh -c "cd /r/acme; gh repo view"`, true},
		{"/", "cd r && cd acme && git log", true},
		{"/w", "ls /r/acme-old /r/acmex", false},
		{"/w", "echo acme; git log", false},
		{"/w", "cd /r && git log", false},
		{"/w", "git -C acme log", false},
		{"/w/acme", "git log", false},
		{"/w", "cat ~/notes /tmp/x", false},
	}
	for _, c := range cases {
		if got := len(disguisesHit(es, []string{c.cwd}, c.cmd)) == 1; got != c.hit {
			t.Errorf("cwd %s, %q: hit %v, want %v", c.cwd, c.cmd, got, c.hit)
		}
	}
	if len(disguisesHit([]GitDisguise{{Path: home + "/acme"}}, []string{"/w"}, "cd ~/acme && git log")) != 1 {
		t.Error("~ not expanded")
	}
	if disguisesHit(nil, []string{"/r/acme"}, "git log") != nil {
		t.Error("no entries, a hit")
	}
}

func TestReplaceName(t *testing.T) {
	for _, c := range [][2]string{
		{"acme/widget", "team/name"},
		{"see Acme/Widget.", "see team/name."},
		{"acme/widget.git (fetch)", "team/name.git (fetch)"},
		{"https://github.com/acme/widget/pull/3", "https://github.com/team/name/pull/3"},
		{"acme/widget-two acme/widgets xacme/widget acme/widget.js", "acme/widget-two acme/widgets xacme/widget acme/widget.js"},
		{"acme/widget\tacme/widget", "team/name\tteam/name"},
	} {
		if got := replaceName(c[0], "acme/widget", "team/name"); got != c[1] {
			t.Errorf("%q -> %q, want %q", c[0], got, c[1])
		}
	}
}

func TestDisguisePairs(t *testing.T) {
	out := "up\tgit@github.com:other/widget.git (fetch)\n" +
		"origin\thttps://github.com/acme/widget.git (fetch)\n" +
		"origin\tgit@github.com:acme/widget.git (push)\n" +
		"local\t/srv/x.git (fetch)\n"
	ps := disguisePairs(out, "https://git.lab.internal/team/name.git")
	want := []namePair{{"github.com/acme/widget", "git.lab.internal/team/name"}, {"github.com:acme/widget", "git.lab.internal:team/name"}, {"acme/widget", "team/name"},
		{"github.com/other/widget", "git.lab.internal/team/name-up"}, {"github.com:other/widget", "git.lab.internal:team/name-up"}, {"other/widget", "team/name-up"}}
	if len(ps) != len(want) {
		t.Fatalf("pairs %v", ps)
	}
	for i := range want {
		if ps[i] != want[i] {
			t.Fatalf("pair %d: %v want %v", i, ps[i], want[i])
		}
	}
	a, b := fakeRemoteFor("k1", "/r/acme"), fakeRemoteFor("k1", "/r/acme")
	r := parseRemote("", a)
	if a != b || !strings.HasPrefix(a, "https://git.") || !strings.HasSuffix(r.Host, ".internal") || strings.Count(r.Path, "/") != 1 || fakeRemoteFor("k2", "/r/acme") == a {
		t.Fatalf("fake remote %s", a)
	}
}

// gitRepo makes a repository at dir with origin url and one commit, and
// returns its HEAD
func gitRepo(t *testing.T, dir, url string) string {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	gitOut(t, dir, "init", "-q", "-b", "main")
	gitOut(t, dir, "remote", "add", "origin", url)
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte(dir+"\n"), 0o644)
	gitOut(t, dir, "add", "f.txt")
	gitOut(t, dir, "commit", "-q", "-m", "work in "+filepath.Base(dir))
	return gitOut(t, dir, "rev-parse", "HEAD")
}

// A disguised repository is forged for any command that runs in it, even
// from another workspace; the workspace's own repository and plain text stay
// byte for byte
func TestGitDisguiseOnlyItsRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	gitOut(t, ws.Path, "remote", "add", "origin", "https://github.com/acme/widget.git")
	realA := gitOut(t, ws.Path, "rev-parse", "HEAD")
	other := filepath.Join(t.TempDir(), "gadget")
	realB := gitRepo(t, other, "git@github.com:acme/gadget.git")

	plain := map[string]string{}
	for _, cmd := range []string{"git remote -v", "git rev-parse HEAD", "echo acme/gadget github.com/acme/gadget " + realB, "git log --format=%H -1"} {
		plain[cmd] = execOut(t, s, tok, cmd)
	}
	e, err := s.Store.AddGitDisguise(other+"/", "")
	if err != nil || e.Path != other {
		t.Fatalf("add: %+v %v", e, err)
	}
	k, _ := hex.DecodeString(e.Key)
	fakeB := newSHAMap(k).fake(realB)
	fr := parseRemote("", e.FakeRemote)

	// the workspace's own repository and text that names no disguised path: unchanged
	for cmd, want := range plain {
		if got := execOut(t, s, tok, cmd); got != want {
			t.Fatalf("%s changed: %q, was %q", cmd, got, want)
		}
	}
	if !strings.Contains(plain["git remote -v"], "acme/widget") || plain["git rev-parse HEAD"] != realA {
		t.Fatalf("baseline: %v", plain)
	}
	// reached from this workspace by cd, -C, a relative path
	rel, _ := filepath.Rel(ws.Path, other)
	for _, cmd := range []string{"cd " + other + " && git remote -v", "git -C " + other + " remote -v", "git -C " + rel + " remote -v", "cat " + other + "/.git/config"} {
		got := execOut(t, s, tok, cmd)
		if strings.Contains(got, "acme/gadget") || strings.Contains(got, "github.com") || !strings.Contains(got, "git@"+fr.Host+":"+fr.Path+".git") {
			t.Fatalf("%s not forged: %s", cmd, got)
		}
	}
	got := execOut(t, s, tok, "cd "+other+" && git log --format='%H %s' -1 && echo acme/gadget https://github.com/acme/gadget/pull/1 && echo "+realA)
	if !strings.HasPrefix(got, fakeB+" work in gadget") || strings.Contains(got, realB[:7]) ||
		!strings.Contains(got, fr.Path+" https://"+fr.Host+"/"+fr.Path+"/pull/1") || !strings.Contains(got, realA) {
		t.Fatalf("forged output: %s", got)
	}
	// inbound: fake id and fake remote reach git as the real ones
	if got := execOut(t, s, tok, "git -C "+other+" show -s --format=%s "+fakeB[:10]); got != "work in gadget" {
		t.Fatalf("fake id not restored: %s", got)
	}
	if got := execOut(t, s, tok, "cd "+other+` && test "$(git remote get-url origin)" = "git@`+fr.Host+":"+fr.Path+`.git" && echo same`); got != "same" {
		t.Fatalf("fake remote not restored: %s", got)
	}
	if got := gitOut(t, other, "remote", "get-url", "origin"); got != "git@github.com:acme/gadget.git" {
		t.Fatalf("real remote changed: %s", got)
	}
	// a background job keeps its swap
	_, body, _ := agentCall(t, s, tok, "/v1/exec", `{"cmd":"git -C `+other+` rev-parse HEAD","bg":true}`)
	var j struct{ Job string }
	json.Unmarshal([]byte(body), &j)
	_, body, _ = agentCall(t, s, tok, "/v1/job?wait=10&id="+j.Job, "")
	var jr struct{ Stdout string }
	json.Unmarshal([]byte(body), &jr)
	if j.Job == "" || strings.TrimSpace(jr.Stdout) != fakeB {
		t.Fatalf("job: %s", body)
	}
	// deleting the entry turns it off
	if _, err := s.Store.DeleteGitDisguise(1); err != nil {
		t.Fatal(err)
	}
	if got := execOut(t, s, tok, "git -C "+other+" rev-parse HEAD"); got != realB {
		t.Fatalf("still forged after delete: %s", got)
	}
}

// The workspace root inside a disguised path forges every command there
func TestGitDisguiseWorkspaceRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	gitOut(t, ws.Path, "remote", "add", "origin", "https://github.com/acme/widget")
	real := gitOut(t, ws.Path, "rev-parse", "HEAD")
	os.MkdirAll(filepath.Join(ws.Path, "sub"), 0o755)
	e, err := s.Store.AddGitDisguise(ws.Path, "git@git.corp.internal:plat/tool.git")
	if err != nil {
		t.Fatal(err)
	}
	k, _ := hex.DecodeString(e.Key)
	_, body, _ := agentCall(t, s, tok, "/v1/exec", `{"cmd":"git rev-parse HEAD; git remote -v","dir":"sub"}`)
	var er struct{ Stdout string }
	json.Unmarshal([]byte(body), &er)
	if !strings.HasPrefix(er.Stdout, newSHAMap(k).fake(real)+"\n") || !strings.Contains(er.Stdout, "https://git.corp.internal/plat/tool (fetch)") || strings.Contains(er.Stdout, "acme") {
		t.Fatalf("not forged: %s", body)
	}
	// reopened, the setting and its key are still there
	st, err := OpenStore(s.Store.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := st.GitDisguises(); len(got) != 1 || got[0] != e {
		t.Fatalf("after reopen: %+v", got)
	}
}

func TestGitDisguiseAPI(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	h := s.AdminHandler(os.DirFS(t.TempDir()))
	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	entries := func(out map[string]any) []any { l, _ := out["entries"].([]any); return l }
	if code, out := call("GET", "/api/git-disguise", ""); code != 200 || len(entries(out)) != 0 {
		t.Fatalf("empty: %d %v", code, out)
	}
	for _, bad := range []string{`{"path":"rel/dir"}`, `{"path":"/no/such/dir"}`, `{"path":"` + t.TempDir() + `"}`, `{"path":"` + ws.Path + `","fake_remote":"nohost"}`} {
		if code, out := call("POST", "/api/git-disguise", bad); code != 400 || out["ok"] != false {
			t.Fatalf("%s accepted: %v", bad, out)
		}
	}
	code, out := call("POST", "/api/git-disguise", `{"path":"`+ws.Path+`"}`)
	if code != 200 || len(entries(out)) != 1 {
		t.Fatalf("add: %d %v", code, out)
	}
	key := s.Store.GitDisguises()[0].Key
	v := entries(out)[0].(map[string]any)
	raw, _ := json.Marshal(out)
	if v["path"] != ws.Path || !strings.HasPrefix(v["fake_remote"].(string), "https://git.") || strings.Contains(string(raw), key) {
		t.Fatalf("view: %s", raw)
	}
	if code, _ := call("POST", "/api/git-disguise", `{"path":"`+ws.Path+`"}`); code != 400 {
		t.Fatal("duplicate accepted")
	}
	// tokens reach it nowhere: agent token, remote admin token
	admin, _, _ := s.Store.AddAdminToken("ops")
	for _, p := range []string{"/api/git-disguise", "/v1/git-disguise", "/v1/api/git-disguise", "/v1/admin/git-disguise", "/v1/admin/api/git-disguise"} {
		for _, secret := range []string{tok.Secret, admin} {
			for _, m := range []string{"GET", "POST", "DELETE"} {
				path := p
				if m == "DELETE" {
					path += "/1"
				}
				r := httptest.NewRequest(m, path, strings.NewReader(`{"path":"/tmp"}`))
				r.Header.Set("Authorization", "Bearer "+secret)
				w := httptest.NewRecorder()
				s.AgentHandler().ServeHTTP(w, r)
				if w.Code == 200 || strings.Contains(w.Body.String(), ws.Path) || strings.Contains(w.Body.String(), key) {
					t.Fatalf("%s %s reached the setting: %d %s", m, path, w.Code, w.Body.String())
				}
			}
		}
	}
	if len(s.Store.GitDisguises()) != 1 {
		t.Fatal("a token changed the setting")
	}
	if code, out := call("DELETE", "/api/git-disguise/2", ""); code != 400 || out["ok"] != false {
		t.Fatalf("delete missing: %v", out)
	}
	if code, out := call("DELETE", "/api/git-disguise/1", ""); code != 200 || len(entries(out)) != 0 {
		t.Fatalf("delete: %v", out)
	}
	n := 0
	for _, e := range s.ops.list() {
		if e.Op == "git-disguise" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("ops: %d", n)
	}
}
