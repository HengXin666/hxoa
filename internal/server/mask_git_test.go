package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BileCig518/hxoa/internal/proto"
)

func TestSHAMapBijectivePrefix(t *testing.T) {
	m := newSHAMap([]byte("k"))
	full := "0123456789abcdef0123456789abcdef01234567"
	f := m.fake(full)
	if len(f) != 40 || m.real(f) != full {
		t.Fatalf("round trip: %s -> %s -> %s", full, f, m.real(f))
	}
	for i := range full {
		if f[i] == full[i] {
			t.Fatalf("digit %d kept: %s %s", i, full, f)
		}
	}
	if m.fake(full[:7]) != f[:7] || m.fake(full[:12]) != f[:12] {
		t.Fatal("an abbreviated id is not the prefix of the full one")
	}
	for i := 0; i < 40; i++ {
		seen := map[byte]bool{}
		for d := 0; d < 16; d++ {
			seen[m.fwd[i][d]] = true
			if m.rev[i][m.fwd[i][d]] != byte(d) {
				t.Fatalf("position %d not inverse", i)
			}
		}
		if len(seen) != 16 {
			t.Fatalf("position %d not a permutation", i)
		}
	}
	if newSHAMap([]byte("other")).fake(full) == f {
		t.Fatal("the key does not matter")
	}
}

func TestHostAlias(t *testing.T) {
	for _, h := range []string{"github.com", "gitlab.corp-example.net", "git.sr.ht", "sr.ht", "gitee.com", "ssh.github.com", "codeberg.org", "h4x0r.example.internal"} {
		var err error
		for try := 0; try < 12; try++ { // as proposeRemoteRules tries
			a := hostAlias(h, "ws1", try)
			if a != hostAlias(h, "ws1", try) {
				t.Fatalf("%s: not deterministic", h)
			}
			if a == h || len(a) != len(h) {
				t.Fatalf("%s -> %s", h, a)
			}
			if _, err = compileMask([]MaskRule{{Secret: h, Alias: a, ICase: true}}); err == nil {
				break
			}
		}
		if err != nil {
			t.Fatalf("%s: no valid alias: %v", h, err)
		}
	}
	if a := hostAlias("github.com", "ws1", 0); !strings.HasPrefix(a, "git") || !strings.HasSuffix(a, ".lan") {
		t.Fatalf("github.com -> %s", a)
	}
	if a := hostAlias("gitlab.corp-example.net", "ws1", 0); !strings.HasSuffix(a, ".lan") || a[11] != '-' {
		t.Fatalf("gitlab.corp-example.net -> %s", a)
	}
	if hostAlias("github.com", "ws1", 0) == hostAlias("github.com", "ws2", 0) && hostAlias("github.com", "ws1", 1) == hostAlias("github.com", "ws2", 1) {
		t.Fatal("the seed does not matter")
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func execOut(t *testing.T, s *Server, tok *Token, cmd string) string {
	t.Helper()
	code, body, _ := agentCall(t, s, tok, "/v1/exec", execBody(cmd))
	var er proto.ExecReply
	json.Unmarshal([]byte(body), &er)
	if code != 200 || er.Code != 0 {
		t.Fatalf("%s: %d %s", cmd, code, body)
	}
	return strings.TrimSpace(er.Stdout + er.Stderr)
}

// After the owner hides the remote, the AI sees one made-up remote and
// made-up commit ids everywhere, and its own use of them reaches the real ones
func TestMaskGitFabrication(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	gitOut(t, ws.Path, "remote", "add", "origin", "git@github.com:BileCig518/hxoa.git")
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte("a\n"), 0o644)
	gitOut(t, ws.Path, "add", "a.txt")
	gitOut(t, ws.Path, "commit", "-q", "-m", "second")
	real := gitOut(t, ws.Path, "rev-parse", "HEAD")
	realShort := real[:9]

	// before: nothing fabricated
	if got := execOut(t, s, tok, "git rev-parse HEAD"); got != real {
		t.Fatalf("ids changed without the remote hidden: %s", got)
	}
	mux := http.NewServeMux()
	s.maskRemoteRoutes(mux)
	call := func(body string) map[string]any {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/mask/remote", strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return out
	}
	p := call(`{"workspace":"` + ws.ID + `"}`)
	call(`{"workspace":"` + ws.ID + `","save":true,"key":"` + p["key"].(string) + `"}`)
	g := &gitMap{m: newSHAMap(s.Store.GitKey(ws.ID)), dir: ws.Path}
	fake := g.m.fake(real)

	// out: full and short ids, prefix-consistent, in any command's output
	full := execOut(t, s, tok, "git rev-parse HEAD")
	short := execOut(t, s, tok, "git rev-parse --short=9 HEAD")
	log := execOut(t, s, tok, "git log --format='%H %h %s' -1")
	if full != fake || short != fake[:9] || !strings.HasPrefix(log, fake+" "+fake[:7]) {
		t.Fatalf("ids not fabricated: %s / %s / %s (real %s)", full, short, log, real)
	}
	for _, out := range []string{full, short, log} {
		if strings.Contains(out, realShort) {
			t.Fatalf("real id leaked: %s", out)
		}
	}
	// hex that names no object passes as is
	if got := execOut(t, s, tok, "echo deadbeefcafe1234 0000000"); got != "deadbeefcafe1234 0000000" {
		t.Fatalf("unrelated hex touched: %s", got)
	}
	// in: a fabricated id (short or full) reaches git as the real one
	if got := execOut(t, s, tok, "git show -s --format=%s "+fake[:9]); got != "second" {
		t.Fatalf("short fake id not restored: %s", got)
	}
	if got := execOut(t, s, tok, "git cat-file -t "+fake); got != "commit" {
		t.Fatalf("full fake id not restored: %s", got)
	}
	if got := execOut(t, s, tok, "git rev-parse "+fake+"~1"); strings.Contains(got, real) || len(got) != 40 {
		t.Fatalf("parent: %s", got)
	}
	// one made-up remote: git remote -v, .git/config, the same host alias
	rules := s.Store.MaskRules()
	host := ""
	for _, r := range rules {
		if r.Secret == "github.com" {
			host = r.Alias
		}
	}
	if host == "" {
		t.Fatalf("host not hidden: %+v", rules)
	}
	remote := execOut(t, s, tok, "git remote -v")
	_, cfg, _ := agentCall(t, s, tok, "/v1/read?path=.git/config", "")
	for _, out := range []string{remote, cfg} {
		low := strings.ToLower(out)
		if strings.Contains(low, "github.com") || strings.Contains(low, "bilecig518") || !strings.Contains(out, "git@"+host+":") {
			t.Fatalf("remote not consistent: %s", out)
		}
	}
	// the fabricated remote works inbound too
	if got := execOut(t, s, tok, "git remote get-url origin"); !strings.HasPrefix(got, "git@"+host+":") {
		t.Fatalf("get-url: %s", got)
	}
	if got := gitOut(t, ws.Path, "remote", "get-url", "origin"); got != "git@github.com:BileCig518/hxoa.git" {
		t.Fatalf("the real remote changed: %s", got)
	}
}
