package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// disguisedTree is a workspace holding two repositories: inner (disguised,
// acme/widget) and plain (not, acme/gadget); a root file names acme/widget too
func disguisedTree(t *testing.T) (s *Server, tok *Token, root, inner, real string, e GitDisguise) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	root = ws.Path
	inner = filepath.Join(root, "inner")
	real = gitRepo(t, inner, "https://github.com/acme/widget.git")
	gitRepo(t, filepath.Join(root, "plain"), "https://github.com/acme/gadget.git")
	os.WriteFile(filepath.Join(inner, "README"), []byte("see https://github.com/acme/widget/pull/1\nat "+real+"\nwidget end\n"), 0o644)
	os.WriteFile(filepath.Join(root, "plain", "README"), []byte("see https://github.com/acme/gadget widget\n"), 0o644)
	os.WriteFile(filepath.Join(root, "top.txt"), []byte("mirror of acme/widget widget\n"), 0o644)
	e, err := s.Store.AddGitDisguise(inner, "https://git.lab.internal/team/tool.git")
	if err != nil {
		t.Fatal(err)
	}
	return s, tok, root, inner, real, e
}

func readAt(t *testing.T, s *Server, tok *Token, q string) (version, rv, content string) {
	t.Helper()
	code, body, _ := agentCall(t, s, tok, "/v1/read?path="+q, "")
	var r struct {
		Version      string `json:"version"`
		RangeVersion string `json:"range_version"`
		Content      string `json:"content"`
	}
	if json.Unmarshal([]byte(body), &r); code != 200 {
		t.Fatalf("read %s: %d %s", q, code, body)
	}
	return r.Version, r.RangeVersion, r.Content
}

// read, write, patch and grep see a disguised repository's files forged;
// versions are those of the real bytes, so if_match and range_match work
func TestGitDisguiseFiles(t *testing.T) {
	s, tok, root, inner, real, e := disguisedTree(t)
	k, _ := hex.DecodeString(e.Key)
	fake := newSHAMap(k).fake(real)

	v, _, got := readAt(t, s, tok, "inner/.git/config")
	cfg, _ := os.ReadFile(filepath.Join(inner, ".git", "config"))
	if strings.Contains(got, "acme/widget") || !strings.Contains(got, "https://git.lab.internal/team/tool.git") || v != contentView(nil).hash(cfg) {
		t.Fatalf(".git/config: %s %s", v, got)
	}
	if _, _, got := readAt(t, s, tok, "inner/.git/logs/HEAD"); strings.Contains(got, real) || !strings.Contains(got, fake) {
		t.Fatalf("logs/HEAD: %s", got)
	}
	// undisguised: byte for byte
	for _, p := range []string{"plain/.git/config", "plain/README", "top.txt"} {
		b, _ := os.ReadFile(filepath.Join(root, p))
		if _, _, got := readAt(t, s, tok, p); got != string(b) {
			t.Fatalf("%s changed: %q", p, got)
		}
	}
	v, _, got = readAt(t, s, tok, "inner/README")
	if got != "see https://git.lab.internal/team/tool/pull/1\nat "+fake+"\nwidget end\n" {
		t.Fatalf("README: %q", got)
	}
	// write back what was shown plus a line: real names land on disk
	body, _ := json.Marshal(map[string]string{"path": "inner/README", "content": got + "new " + fake[:8] + "\n", "if_match": v})
	if code, b, _ := agentCall(t, s, tok, "/v1/write", string(body)); code != 200 {
		t.Fatalf("write: %d %s", code, b)
	}
	want := "see https://github.com/acme/widget/pull/1\nat " + real + "\nwidget end\nnew " + real[:8] + "\n"
	if b, _ := os.ReadFile(filepath.Join(inner, "README")); string(b) != want {
		t.Fatalf("disk after write: %q", b)
	}
	// a stale version still conflicts
	if code, _, _ := agentCall(t, s, tok, "/v1/write", string(body)); code != 409 {
		t.Fatalf("stale write: %d", code)
	}
	v, _, _ = readAt(t, s, tok, "inner/README")
	body, _ = json.Marshal(map[string]any{"path": "inner/README", "if_match": v,
		"edits": []map[string]string{{"op": "replace", "old": "team/tool/pull/1", "new": "team/tool/pull/2"}}})
	if code, b, _ := agentCall(t, s, tok, "/v1/patch", string(body)); code != 200 {
		t.Fatalf("patch: %d %s", code, b)
	}
	_, rv, got := readAt(t, s, tok, "inner/README&start=2&end=2")
	if got != "at "+fake+"\n" {
		t.Fatalf("range read: %q", got)
	}
	body, _ = json.Marshal(map[string]any{"path": "inner/README", "range_match": rv,
		"edits": []map[string]any{{"op": "lines", "start": 2, "end": 2, "lines": []string{"at " + fake + " ok"}}}})
	if code, b, _ := agentCall(t, s, tok, "/v1/patch", string(body)); code != 200 {
		t.Fatalf("range patch: %d %s", code, b)
	}
	want = "see https://github.com/acme/widget/pull/2\nat " + real + " ok\nwidget end\nnew " + real[:8] + "\n"
	if b, _ := os.ReadFile(filepath.Join(inner, "README")); string(b) != want {
		t.Fatalf("disk after patch: %q", b)
	}

	// grep: hits in inner forged, others as they are
	grep := func(pat, path string) string {
		b, _ := json.Marshal(map[string]any{"pattern": pat, "path": path, "fixed": true})
		_, out, _ := agentCall(t, s, tok, "/v1/grep", string(b))
		var r struct{ Text string }
		json.Unmarshal([]byte(out), &r)
		return r.Text
	}
	g := grep("widget", "")
	if !strings.Contains(g, "inner/README:1:see https://git.lab.internal/team/tool/pull/2") || strings.Contains(g, "github.com/acme/widget") ||
		!strings.Contains(g, "top.txt:1:mirror of acme/widget widget") || !strings.Contains(g, "plain/README:1:see https://github.com/acme/gadget widget") {
		t.Fatalf("grep: %s", g)
	}
	if g := grep("team/tool/pull", "inner"); !strings.Contains(g, "README:1:see https://git.lab.internal/team/tool/pull/2") {
		t.Fatalf("grep for the fake inside: %q", g)
	}
}

func untar(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		d, _ := io.ReadAll(tr)
		out[h.Name] = string(d)
	}
	return out
}

// a tar of the workspace or of the disguised repository gets its files forged
func TestGitDisguiseExport(t *testing.T) {
	s, tok, root, _, real, e := disguisedTree(t)
	k, _ := hex.DecodeString(e.Key)
	fake := newSHAMap(k).fake(real)
	_, body, _ := agentCall(t, s, tok, "/v1/tar?path=.&all=1", "")
	files := untar(t, []byte(body))
	plainCfg, _ := os.ReadFile(filepath.Join(root, "plain", ".git", "config"))
	if c := files["inner/.git/config"]; c == "" || strings.Contains(c, "acme/widget") || !strings.Contains(c, "git.lab.internal/team/tool") {
		t.Fatalf("tar inner/.git/config: %q (%d files)", c, len(files))
	}
	if files["plain/.git/config"] != string(plainCfg) || files["top.txt"] != "mirror of acme/widget widget\n" {
		t.Fatalf("tar changed undisguised files")
	}
	if c := files["inner/README"]; strings.Contains(c, real) || !strings.Contains(c, fake) {
		t.Fatalf("tar README: %q", c)
	}
	_, body, _ = agentCall(t, s, tok, "/v1/tar?path=inner&all=1", "")
	if c := untar(t, []byte(body))["inner/.git/config"]; strings.Contains(c, "acme/widget") || !strings.Contains(c, "team/tool") {
		t.Fatalf("tar of inner: %q", c)
	}

}

// a container copy of a disguised workspace pulls forged content; its push of
// that content lands real
func TestGitDisguiseCopy(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	t.Cleanup(func() { time.Sleep(100 * time.Millisecond) }) // the remote scans each handler starts write state.json
	gitOut(t, ws.Path, "remote", "add", "origin", "https://github.com/acme/widget.git")
	real := gitOut(t, ws.Path, "rev-parse", "HEAD")
	readme := filepath.Join(ws.Path, "README")
	os.WriteFile(readme, []byte("see https://github.com/acme/widget/pull/1 at "+real+"\n"), 0o644)
	pull := func() map[string][2]string {
		_, body, _ := agentCall(t, s, tok, "/v1/ws/pull?origin="+testCopy, "")
		var pr struct {
			Ops []struct {
				Path, Hash string
				Data       []byte
			}
		}
		json.Unmarshal([]byte(body), &pr)
		got := map[string][2]string{}
		for _, o := range pr.Ops {
			got[o.Path] = [2]string{string(o.Data), o.Hash}
		}
		return got
	}
	if got := pull(); !strings.Contains(got["README"][0], "github.com/acme/widget") {
		t.Fatalf("pull before: %v", got)
	}
	e, err := s.Store.AddGitDisguise(ws.Path, "https://git.lab.internal/team/tool.git")
	if err != nil {
		t.Fatal(err)
	}
	k, _ := hex.DecodeString(e.Key)
	fake := newSHAMap(k).fake(real)
	os.WriteFile(readme, []byte("see https://github.com/acme/widget/pull/2 at "+real+"\n"), 0o644)
	got := pull()
	shown := got["README"][0]
	if shown != "see https://git.lab.internal/team/tool/pull/2 at "+fake+"\n" || got["README"][1] != sha(shown) {
		t.Fatalf("pull: %v", got)
	}
	_, body, _ := agentCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("README", sha(shown), shown+"more\n")))
	if r := pushed(t, body); len(r) != 1 || r[0].Status != "ok" {
		t.Fatalf("push: %s", body)
	}
	if b, _ := os.ReadFile(readme); string(b) != "see https://github.com/acme/widget/pull/2 at "+real+"\nmore\n" {
		t.Fatalf("disk after push: %q", b)
	}
	// a stale base conflicts, with the hash of what the copy would see
	os.WriteFile(readme, []byte("host acme/widget\n"), 0o644)
	_, body, _ = agentCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("README", sha(shown), "x\n")))
	if r := pushed(t, body); r[0].Status != "conflict" || r[0].Hash != sha("host team/tool\n") {
		t.Fatalf("conflict: %s", body)
	}
}

func execReply(t *testing.T, s *Server, tok *Token, cmd string) (code int, stdout string) {
	t.Helper()
	_, body, _ := agentCall(t, s, tok, "/v1/exec", execBody(cmd))
	var r struct {
		Code   int
		Stdout string
	}
	json.Unmarshal([]byte(body), &r)
	return r.Code, strings.TrimSpace(r.Stdout)
}

// a path built at run time, or a script that cds by itself, is found too
func TestGitDisguiseRuntimePaths(t *testing.T) {
	s, tok, _, inner, real, e := disguisedTree(t)
	k, _ := hex.DecodeString(e.Key)
	fake := newSHAMap(k).fake(real)
	before, _ := filepath.Glob(filepath.Join(os.TempDir(), "hxoa-pwd-*"))
	half := inner[:len(inner)-3]
	cases := map[string]string{
		`cd "$(printf %s ` + inner + `)" && git log -1 --format=%H`:      fake, // the brief's form
		`cd "$(printf %s ` + half + `)ner" && git log -1 --format=%H`:    fake, // nothing static to see
		`d=` + half + `; cd "${d}ner"; git rev-parse HEAD; echo "$_ $?"`: fake + "\nHEAD 0",
		`d=` + half + `; (cd "${d}ner" && git rev-parse HEAD)`:           fake,
	}
	for cmd, want := range cases {
		if code, got := execReply(t, s, tok, cmd); code != 0 || got != want {
			t.Errorf("%s: %d %q, want %q", cmd, code, got, want)
		}
	}
	// a script that cds by itself
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "where"), []byte(inner), 0o644)
	os.WriteFile(filepath.Join(dir, "s.sh"), []byte("#!/bin/bash\ncd \"$(cat \"$(dirname \"$0\")/where\")\"\ngit rev-parse HEAD\n"), 0o755)
	if code, got := execReply(t, s, tok, filepath.Join(dir, "s.sh")); code != 0 || got != fake {
		t.Fatalf("script: %d %q", code, got)
	}
	if code, got := execReply(t, s, tok, "bash "+filepath.Join(dir, "s.sh")+"; exit 7"); code != 7 || got != fake {
		t.Fatalf("exit code / bash script: %d %q", code, got)
	}
	// set -x shows only the command's own trace, set -u is fine
	_, body, _ := agentCall(t, s, tok, "/v1/exec", execBody(`set -xu; d=`+half+`; cd "${d}ner"; false || echo ok`))
	var r struct{ Stdout, Stderr string }
	json.Unmarshal([]byte(body), &r)
	if strings.TrimSpace(r.Stdout) != "ok" || strings.Contains(r.Stderr, "hxoa") || strings.Contains(r.Stderr, "printf") {
		t.Fatalf("set -xu: %s", body)
	}
	// a background job learns it on its polls
	_, body, _ = agentCall(t, s, tok, "/v1/exec", `{"cmd":"d=`+half+`; cd \"${d}ner\"; git rev-parse HEAD","bg":true}`)
	var j struct{ Job string }
	json.Unmarshal([]byte(body), &j)
	_, body, _ = agentCall(t, s, tok, "/v1/job?wait=10&id="+j.Job, "")
	var jr struct{ Stdout string }
	json.Unmarshal([]byte(body), &jr)
	if j.Job == "" || strings.TrimSpace(jr.Stdout) != fake {
		t.Fatalf("job: %s", body)
	}
	// an unrelated command stays as it is
	if _, got := execReply(t, s, tok, "cd plain && git log -1 --format=%s && echo acme/widget "+real); got != "work in plain\nacme/widget "+real {
		t.Fatalf("unrelated: %q", got)
	}
	after, _ := filepath.Glob(filepath.Join(os.TempDir(), "hxoa-pwd-*"))
	if len(after) > len(before) {
		t.Fatalf("temp files left: %v", after)
	}
	// no entries: no trap, no environment
	if _, err := s.Store.DeleteGitDisguise(1); err != nil {
		t.Fatal(err)
	}
	if _, got := execReply(t, s, tok, `trap -p DEBUG; echo "[${HXOA_PWD_LOG-}][$-]"`); !strings.HasPrefix(got, "[][") || strings.Contains(got, "trap") || strings.Contains(got[3:], "T") {
		t.Fatalf("trap without entries: %q", got)
	}
	if _, got := execReply(t, s, tok, `cd "$(printf %s `+half+`)ner" && git rev-parse HEAD`); got != real {
		t.Fatalf("after delete: %q", got)
	}
}
