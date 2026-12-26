package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

const (
	maskS1 = "sk-live-1234567890"
	maskA1 = "XX-fake-0000000000"
	maskS2 = `pa"ss\wd` // JSON escapes both a quote and a backslash
	maskA2 = `G"G-G-GG` // hand-picked alias with a quote
)

const maskConfig = "A=1\nKEY=" + maskS1 + "\nPW=" + maskS2 + "\nB=2\n"

func maskWS(t *testing.T) (*Server, *Workspace, *Token) {
	t.Helper()
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	put := func(rel, body string) {
		p := filepath.Join(ws.Path, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("config.env", maskConfig)
	put("keys/"+maskS1+".txt", "hello\n")
	put("bin.dat", "\x00\x01"+maskS1+"\x00")
	put("plain.bin", "\x00\x01nothing")
	if _, err := s.Store.SetMask([]MaskRule{{Secret: maskS1, Alias: maskA1}, {Secret: maskS2, Alias: maskA2}}); err != nil {
		t.Fatal(err)
	}
	return s, ws, tok
}

// noLeak fails when a secret is in raw reply bytes, as is or JSON-escaped
func noLeak(t *testing.T, what string, body string, notes []string) {
	t.Helper()
	all := body + strings.Join(notes, "\n")
	for _, s := range []string{maskS1, maskS2, `pa\"ss\\wd`} {
		if strings.Contains(all, s) {
			t.Fatalf("%s leaks %q: %s", what, s, all)
		}
	}
}

func maskCall(t *testing.T, s *Server, tok *Token, path, body string) (int, string, []string) {
	t.Helper()
	code, out, notes := agentCall(t, s, tok, path, body)
	noLeak(t, path, out, notes)
	return code, out, notes
}

func backups(s *Server, ws *Workspace) int {
	ents, _ := os.ReadDir(filepath.Join(s.Store.DataDir(), "mask-backup", ws.ID))
	return len(ents)
}

func TestMaskReadSide(t *testing.T) {
	s, ws, tok := maskWS(t)
	m, _ := s.Store.MaskSet()
	code, body, _ := maskCall(t, s, tok, "/v1/read?path=config.env", "")
	var rr proto.ReadReply
	json.Unmarshal([]byte(body), &rr)
	if code != 200 || rr.Content != m.OutS(maskConfig) || rr.Version != proto.Hash(m.Out([]byte(maskConfig))) || rr.Lines != 4 {
		t.Fatalf("read: %d %s", code, body)
	}
	// ranges and line numbers are what an unmasked read gives; versions are over the aliased content
	plain, _ := doReadV(ws.Path, "config.env", 2, 3, m.Out)
	_, body, _ = maskCall(t, s, tok, "/v1/read?path=config.env&start=2&end=3", "")
	json.Unmarshal([]byte(body), &rr)
	if rr.Start != plain.Start || rr.End != plain.End || rr.RangeVersion != plain.RangeVersion || len(rr.Content) != len(plain.Content) {
		t.Fatalf("range: %+v vs %+v", rr, plain)
	}
	if code, body, _ := maskCall(t, s, tok, "/v1/read?path=keys/"+maskA1+".txt", ""); code != 200 || !strings.Contains(body, "hello") {
		t.Fatalf("read by alias path: %d %s", code, body)
	}
	if _, body, _ := maskCall(t, s, tok, "/v1/ls?path=keys", ""); !strings.Contains(body, maskA1+".txt") {
		t.Fatalf("ls: %s", body)
	}
	if _, body, _ := maskCall(t, s, tok, "/v1/grep", `{"pattern":"`+maskA1+`","fixed":true}`); !strings.Contains(body, "config.env") || !strings.Contains(body, maskA1) {
		t.Fatalf("grep by alias: %s", body)
	}
	_, body, _ = maskCall(t, s, tok, "/v1/exec", execBody("cat config.env; ls keys; grep -c '"+maskA1+"' config.env"))
	var er proto.ExecReply
	json.Unmarshal([]byte(body), &er)
	if !strings.Contains(er.Stdout, "KEY="+maskA1) || !strings.Contains(er.Stdout, "PW="+maskA2) || !strings.HasSuffix(er.Stdout, "\n1\n") {
		t.Fatalf("exec: %s", body)
	}
	_, body, _ = maskCall(t, s, tok, "/v1/exec", `{"cmd":"cat config.env","bg":true}`)
	json.Unmarshal([]byte(body), &er)
	_, body, _ = maskCall(t, s, tok, "/v1/job?id="+er.Job+"&wait=10", "")
	if json.Unmarshal([]byte(body), &er); !strings.Contains(er.Stdout, maskA1) {
		t.Fatalf("job: %s", body)
	}
	s.collab.push(tok.ID, "另一个连接改了 KEY="+maskS1)
	if _, _, notes := maskCall(t, s, tok, "/v1/hello", ""); len(notes) == 0 || !strings.Contains(notes[0], maskA1) {
		t.Fatalf("notice: %v", notes)
	}
}

func TestMaskTar(t *testing.T) {
	s, _, tok := maskWS(t)
	code, body, _ := agentCall(t, s, tok, "/v1/tar?path=", "")
	if code != 200 {
		t.Fatalf("tar: %d %s", code, body)
	}
	zr, err := gzip.NewReader(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		b, _ := io.ReadAll(tr)
		files[h.Name] = string(b)
		noLeak(t, "tar "+h.Name, h.Name+string(b), nil)
	}
	if !strings.Contains(files["config.env"], maskA1) || files["keys/"+maskA1+".txt"] != "hello\n" || files["plain.bin"] == "" {
		t.Fatalf("tar files: %v", files)
	}
	if _, ok := files["bin.dat"]; ok {
		t.Fatal("binary file with a secret went into the tar")
	}
	if _, _, notes := maskCall(t, s, tok, "/v1/hello", ""); len(notes) == 0 || !strings.Contains(notes[0], "bin.dat") {
		t.Fatalf("tar notice: %v", notes)
	}
}

func TestMaskWriteSide(t *testing.T) {
	s, ws, tok := maskWS(t)
	m, _ := s.Store.MaskSet()
	disk := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(ws.Path, rel))
		return string(b)
	}
	if code, body, _ := maskCall(t, s, tok, "/v1/write", `{"path":"new.txt","content":"t=`+maskA1+`\n","if_match":"new"}`); code != 200 || disk("new.txt") != "t="+maskA1+"\n" {
		t.Fatalf("write: %d %s %q", code, body, disk("new.txt"))
	}
	v := proto.Hash(m.Out([]byte(maskConfig)))
	patch := func(old, new string) (int, string) {
		b, _ := json.Marshal(proto.PatchReq{Path: "config.env", IfMatch: v, Edits: []proto.Edit{{Op: "replace", Old: old, New: new}}})
		code, body, _ := maskCall(t, s, tok, "/v1/patch", string(b))
		return code, body
	}
	code, body := patch("PW="+maskA2+"\nB=2", "PW="+maskA2+"\nB=3")
	want := strings.Replace(maskConfig, "B=2", "B=3", 1)
	if code != 200 || disk("config.env") != want || backups(s, ws) != 1 {
		t.Fatalf("allowed patch: %d %s %q backups=%d", code, body, disk("config.env"), backups(s, ws))
	}
	v = proto.Hash(m.Out([]byte(want)))
	refused := []func() (int, string){
		func() (int, string) { return patch("KEY="+maskA1+"\n", "") },
		func() (int, string) { return patch(maskA2, "nothing") },
		func() (int, string) {
			b, _ := json.Marshal(proto.PatchReq{Path: "config.env", IfMatch: v, Edits: []proto.Edit{{Op: "lines", Start: 2, End: 2}}})
			c, body, _ := maskCall(t, s, tok, "/v1/patch", string(b))
			return c, body
		},
		func() (int, string) {
			c, body, _ := maskCall(t, s, tok, "/v1/write", `{"path":"config.env","content":"gone\n","if_match":"*"}`)
			return c, body
		},
		func() (int, string) {
			c, body, _ := maskCall(t, s, tok, "/v1/rm", `{"path":"config.env","if_match":"*"}`)
			return c, body
		},
		func() (int, string) { // the AI sending the secret itself
			b, _ := json.Marshal(proto.WriteReq{Path: "x.txt", Content: maskS1, IfMatch: "new"})
			r := httptest.NewRequest("POST", "/v1/write", bytes.NewReader(b))
			r.Header.Set("Authorization", "Bearer "+tok.Secret)
			w := httptest.NewRecorder()
			s.AgentHandler().ServeHTTP(w, r)
			noLeak(t, "secret write", w.Body.String(), nil)
			return w.Code, w.Body.String()
		},
	}
	for i, f := range refused {
		if code, body := f(); code != 403 || hasMaskWord(body) {
			t.Fatalf("edit %d not refused: %d %s", i, code, body)
		}
		if disk("config.env") != want || backups(s, ws) != 1 {
			t.Fatalf("edit %d touched the file: %q backups=%d", i, disk("config.env"), backups(s, ws))
		}
	}
	if _, err := os.Stat(filepath.Join(ws.Path, "x.txt")); err == nil {
		t.Fatal("refused write created a file")
	}
	// the panel's op list keeps the refusal, and remote admin sees it masked
	admin, _, _ := s.Store.AddAdminToken("ops")
	maskCall(t, s, tok, "/v1/exec", execBody("echo "+maskA1))
	r := httptest.NewRequest("GET", "/v1/admin/ops", nil)
	r.RemoteAddr = "203.0.113.9:1234"
	r.Header.Set("Authorization", "Bearer "+admin)
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	noLeak(t, "admin ops", w.Body.String(), nil)
	if !strings.Contains(w.Body.String(), "echo "+maskA1) || !strings.Contains(w.Body.String(), "脱敏规则 #1") {
		t.Fatalf("admin ops: %s", w.Body.String())
	}
}

// A container copy pulls aliases, edits, pushes back: the secret stays on disk,
// and a push that would drop it is refused with the file untouched
func TestMaskCopyRoundTrip(t *testing.T) {
	s, ws, tok := maskWS(t)
	_, body, notes := maskCall(t, s, tok, "/v1/ws/pull?origin="+testCopy, "")
	var pr wsync.PullReply
	json.Unmarshal([]byte(body), &pr)
	var got string
	for _, o := range pr.Ops {
		if o.Path == "bin.dat" {
			t.Fatal("binary with a secret was pulled")
		}
		noLeak(t, "pull "+o.Path, string(o.Data), nil)
		if o.Path == "config.env" {
			got = string(o.Data)
			if o.Hash != sha(got) {
				t.Fatalf("pulled hash is not of the pulled bytes")
			}
		}
	}
	if !strings.Contains(got, maskA1) || !strings.Contains(strings.Join(notes, "\n"), "bin.dat") {
		t.Fatalf("pull: %q %v", got, notes)
	}
	edited := strings.Replace(got, "B=2", "B=9", 1)
	code, body, _ := maskCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("config.env", sha(got), edited)))
	if r := pushed(t, body); code != 200 || len(r) != 1 || r[0].Status != wsync.Applied || r[0].Hash != sha(edited) {
		t.Fatalf("push: %d %s", code, body)
	}
	want := strings.Replace(maskConfig, "B=2", "B=9", 1)
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "config.env")); string(b) != want {
		t.Fatalf("disk after push: %q", b)
	}
	drop := strings.Replace(edited, "KEY="+maskA1+"\n", "", 1)
	_, body, _ = maskCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("config.env", sha(edited), drop)))
	if r := pushed(t, body); len(r) != 1 || r[0].Status != wsync.Refused {
		t.Fatalf("dropping push: %s", body)
	}
	_, body, _ = maskCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("config.env", sha("stale"), edited+"x")))
	if r := pushed(t, body); len(r) != 1 || r[0].Status != wsync.Conflict || r[0].Hash != sha(edited) {
		t.Fatalf("conflict hash must be the copy's view: %s", body)
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "config.env")); string(b) != want {
		t.Fatalf("refused push touched disk: %q", b)
	}
}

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

// hasMaskWord says text names masking (strictWords) or carries a rule number
func hasMaskWord(text string) bool {
	low := strings.ToLower(text)
	for _, wd := range strictWords {
		if strings.Contains(low, strings.ToLower(wd)) {
			return true
		}
	}
	return strings.Contains(text, "#1") || strings.Contains(text, "#2")
}

// opsNote says the owner's op list has an entry whose note holds want
func opsNote(s *Server, want string) bool {
	for _, e := range s.ops.list() {
		if strings.Contains(e.Note, want) {
			return true
		}
	}
	return false
}

// Every masking scenario on a connection that is not strict: no reply byte
// (body, headers, notices) names masking or a rule, refusals read like any
// permission problem, and the owner's op list keeps the real reason
func TestPlainNoTrace(t *testing.T) {
	s, ws, tok := maskWS(t)
	on := true
	if _, err := s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Exec: &on}); err != nil {
		t.Fatal(err)
	}
	// a natural alias, which used to earn a notice on free text
	os.WriteFile(filepath.Join(ws.Path, "notes.txt"), []byte("see "+maskA1+"\n"), 0o644)
	if _, err := s.Store.SetMask(s.Store.MaskRules()); err != nil {
		t.Fatal(err)
	}
	m, _ := s.Store.MaskSet()
	v := proto.Hash(m.Out([]byte(maskConfig)))
	patch, _ := json.Marshal(proto.PatchReq{Path: "config.env", IfMatch: v, Edits: []proto.Edit{{Op: "replace", Old: "KEY=" + maskA1 + "\n", New: ""}}})
	secretWrite, _ := json.Marshal(proto.WriteReq{Path: "x.txt", Content: maskS1, IfMatch: "new"})
	attach, _ := json.Marshal(proto.GHAttachReq{Repo: "o/r", Files: []proto.AttachFile{{Name: "a.png", Data: []byte("x" + maskS1)}}})
	attachBin, _ := json.Marshal(proto.GHAttachReq{Repo: "o/r", Files: []proto.AttachFile{{Path: "bin.dat"}}})
	cases := []struct {
		path, body string
		want       string // the plain refusal, "" when the call is not refused
	}{
		{"/v1/patch", string(patch), strictWriteOff},
		{"/v1/write", `{"path":"config.env","content":"gone\n","if_match":"*"}`, strictWriteOff},
		{"/v1/rm", `{"path":"config.env","if_match":"*"}`, strictWriteOff},
		{"/v1/write", string(secretWrite), strictWriteOff},
		{"/v1/mv", `{"from":"keys/` + maskS1 + `.txt","to":"k.txt"}`, strictWriteOff},
		{"/v1/exec", execBody("echo " + maskS1), plainExecDenied},
		{"/v1/grep", `{"pattern":"` + maskS1 + `","fixed":true}`, plainDenied},
		{"/v1/gh/attach", string(attach), plainAttachOff},
		{"/v1/gh/attach", string(attachBin), plainAttachOff},
		{"/v1/exec", execBody("cat notes.txt; echo " + maskA1), ""},
		{"/v1/grep", `{"pattern":"` + maskA1 + `","fixed":true}`, ""},
		{"/v1/read?path=config.env", "", ""},
		{"/v1/ls?path=keys", "", ""},
		{"/v1/hello", "", ""},
	}
	for i, c := range cases {
		code, body, h := strictCall(t, s, tok, false, c.path, c.body)
		noTrace(t, c.path, body, h)
		if c.want == "" {
			if code != 200 {
				t.Fatalf("case %d %s: %d %s", i, c.path, code, body)
			}
			continue
		}
		var e proto.Error
		json.Unmarshal([]byte(body), &e)
		if code != 403 || e.Code != proto.CodeDenied || e.Error != c.want {
			t.Fatalf("case %d %s: want %q, got %d %s", i, c.path, c.want, code, body)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "config.env")); string(b) != maskConfig {
		t.Fatalf("a refused write touched the file: %q", b)
	}
	// tar skips the binary; the next call only hears that it was skipped
	if code, _, h := strictCall(t, s, tok, false, "/v1/tar?path=", ""); code != 200 {
		t.Fatalf("tar: %d", code)
	} else {
		noTrace(t, "tar", "", h)
	}
	_, body, h := strictCall(t, s, tok, false, "/v1/hello", "")
	noTrace(t, "hello after tar", body, h)
	if !strings.Contains(decodedNotices(h), "bin.dat") {
		t.Fatalf("tar skip not mentioned: %v", h)
	}
	// container copy: pull skips plainly, a dropping push is refused plainly
	_, body, h = strictCall(t, s, tok, false, "/v1/ws/pull?origin="+testCopy, "")
	noTrace(t, "pull", body, h)
	var pr wsync.PullReply
	json.Unmarshal([]byte(body), &pr)
	got := ""
	for _, o := range pr.Ops {
		if o.Path == "config.env" {
			got = string(o.Data)
		}
	}
	drop := strings.Replace(got, "KEY="+maskA1+"\n", "", 1)
	_, body, h = strictCall(t, s, tok, false, "/v1/ws/push", pushBody(writeOp("config.env", sha(got), drop)))
	noTrace(t, "push", body, h)
	if r := pushed(t, body); len(r) != 1 || r[0].Status != wsync.Refused || r[0].Error != strictWriteOff {
		t.Fatalf("dropping push: %s", body)
	}
	if !opsNote(s, "脱敏规则 #1") || !opsNote(s, "二进制文件里有脱敏明文") {
		t.Fatal("the op list lost the real reason")
	}
}

func decodedNotices(h http.Header) string {
	var notes []string
	for _, v := range h.Values(proto.NoticeHeader) {
		var n []string
		raw, _ := base64.StdEncoding.DecodeString(v)
		json.Unmarshal(raw, &n)
		notes = append(notes, n...)
	}
	return strings.Join(notes, "\n")
}
