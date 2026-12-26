package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// strictWords are what no strict reply may carry: they would tell the AI
// that masking exists
var strictWords = []string{"脱敏", "规则", "明文", "别名", "mask", "alias", "secret"}

// strictCall is agentCall that also returns every header, with -H when home is set
func strictCall(t *testing.T, s *Server, tok *Token, home bool, path, body string) (int, string, http.Header) {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.9:1234"
	r.Header.Set("Authorization", "Bearer "+tok.Secret)
	r.Header.Set(proto.ClientHeader, proto.ClientVersion)
	if home {
		r.Header.Set(proto.HomeHeader, "1")
	}
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	return w.Code, w.Body.String(), w.Header()
}

// noTrace fails when any reply byte (body, header names and values, the
// decoded notices) names masking, or leaks a secret
func noTrace(t *testing.T, what string, body string, h http.Header) {
	t.Helper()
	all := body
	for k, vs := range h {
		all += "\n" + k + ": " + strings.Join(vs, " ")
		if k == proto.NoticeHeader {
			for _, v := range vs {
				raw, _ := base64.StdEncoding.DecodeString(v)
				all += "\n" + string(raw)
			}
		}
	}
	low := strings.ToLower(all)
	for _, wd := range strictWords {
		if strings.Contains(low, strings.ToLower(wd)) {
			t.Fatalf("%s names masking (%q): %s", what, wd, all)
		}
	}
	noLeak(t, what, all, nil)
}

func strictWS(t *testing.T) (*Server, *Workspace, *Token) {
	t.Helper()
	s, ws, tok := maskWS(t)
	on := true
	ws.Exec = true
	if _, err := s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Strict: &on, Exec: &on}); err != nil {
		t.Fatal(err)
	}
	return s, s.Store.Workspace(ws.ID), tok
}

// Every masking scenario of the e2e tests, on a strict connection: the
// refusals carry ordinary wording and nothing in any reply names masking
func TestStrictNoTrace(t *testing.T) {
	s, ws, tok := strictWS(t)
	// a natural alias, so free text gets the once-per-token notice
	os.WriteFile(filepath.Join(ws.Path, "notes.txt"), []byte("see "+maskA1+"\n"), 0o644)
	rules := s.Store.MaskRules()
	if _, err := s.Store.SetMask(rules); err != nil {
		t.Fatal(err)
	}
	m, _ := s.Store.MaskSet()
	v := proto.Hash(m.Out([]byte(maskConfig)))
	patch := func(old, new string) string {
		b, _ := json.Marshal(proto.PatchReq{Path: "config.env", IfMatch: v, Edits: []proto.Edit{{Op: "replace", Old: old, New: new}}})
		return string(b)
	}
	lines, _ := json.Marshal(proto.PatchReq{Path: "config.env", IfMatch: v, Edits: []proto.Edit{{Op: "lines", Start: 2, End: 2}}})
	secretWrite, _ := json.Marshal(proto.WriteReq{Path: "x.txt", Content: maskS1, IfMatch: "new"})
	refusedWrites := []struct{ path, body string }{
		{"/v1/patch", patch("KEY="+maskA1+"\n", "")},
		{"/v1/patch", patch(maskA2, "nothing")},
		{"/v1/patch", string(lines)},
		{"/v1/write", `{"path":"config.env","content":"gone\n","if_match":"*"}`},
		{"/v1/rm", `{"path":"config.env","if_match":"*"}`},
		{"/v1/write", string(secretWrite)},
		{"/v1/mv", `{"from":"keys/` + maskS1 + `.txt","to":"k.txt"}`},
	}
	for i, c := range refusedWrites {
		code, body, h := strictCall(t, s, tok, false, c.path, c.body)
		noTrace(t, c.path, body, h)
		var e proto.Error
		json.Unmarshal([]byte(body), &e)
		if code != 403 || e.Code != proto.CodeDenied || e.Error != strictWriteOff {
			t.Fatalf("write %d: want the plain refusal, got %d %s", i, code, body)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "config.env")); string(b) != maskConfig {
		t.Fatalf("a refused write touched the file: %q", b)
	}
	// free text with a natural alias, the secret itself in free text, gh attach
	attach, _ := json.Marshal(proto.GHAttachReq{Repo: "o/r", Files: []proto.AttachFile{{Name: maskS1 + ".png", Data: []byte("x")}}})
	// allowed: on the allow-list (git, gh, echo ...), so it runs where bwrap can sandbox it
	others := []struct {
		path, body string
		allowed    bool
	}{
		{"/v1/grep", `{"pattern":"` + maskA1 + `","fixed":true}`, false},
		{"/v1/grep", `{"pattern":"` + maskS1 + `","fixed":true}`, false},
		{"/v1/exec", execBody("echo " + maskS1), true},
		{"/v1/exec", execBody("cat config.env"), false},
		{"/v1/exec", execBody("git status"), true},
		{"/v1/gh/attach", string(attach), false},
		{"/v1/read?path=config.env", "", false},
		{"/v1/ls?path=keys", "", false},
		{"/v1/hello", "", false},
	}
	for _, c := range others {
		code, body, h := strictCall(t, s, tok, false, c.path, c.body)
		noTrace(t, c.path, body, h)
		sandboxed := code == 200 && c.allowed && strictOS() && bwrapPath() != ""
		if strings.HasPrefix(c.path, "/v1/exec") && !sandboxed && (code != 403 || !strings.Contains(body, strictExecOff)) {
			t.Fatalf("exec refused or unsandboxable must look disabled: %d %s", code, body)
		}
		if c.path == "/v1/gh/attach" && !strings.Contains(body, strictAttachOff) {
			t.Fatalf("gh attach: %d %s", code, body)
		}
	}
	// tar leaves the binary out without a word, now or on the next call
	if code, _, h := strictCall(t, s, tok, false, "/v1/tar?path=", ""); code != 200 {
		t.Fatalf("tar: %d", code)
	} else {
		noTrace(t, "tar", "", h)
	}
	_, body, h := strictCall(t, s, tok, false, "/v1/hello", "")
	noTrace(t, "hello after tar", body, h)
	// the container copy: pull skips the binary silently, a dropping push is refused plainly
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
	// the owner still sees why in the panel's op list
	found := false
	for _, e := range s.ops.list() {
		if strings.Contains(e.Note, "脱敏规则 #") {
			found = true
		}
	}
	if !found {
		t.Fatal("the op list lost the real reason")
	}
}

// Stored rules that no longer validate refuse everything; a strict
// connection is not told why
func TestStrictInvalidRules(t *testing.T) {
	s, _, tok := strictWS(t)
	s.Store.mu.Lock()
	s.Store.maskErr = maskErrf(proto.CodeDenied, "脱敏规则无效 (x), 已拒绝所有请求; 让机主在面板修正")
	s.Store.mu.Unlock()
	for _, p := range []string{"/v1/hello", "/v1/read?path=config.env"} {
		code, body, h := strictCall(t, s, tok, false, p, "")
		noTrace(t, p, body, h)
		if code == 200 {
			t.Fatalf("%s served with invalid rules", p)
		}
	}
}

// A non-strict workspace gets the plain refusal too; the reason stays in the op list
func TestStrictOffPlainWording(t *testing.T) {
	s, _, tok := maskWS(t)
	code, body, h := strictCall(t, s, tok, false, "/v1/rm", `{"path":"config.env","if_match":"*"}`)
	noTrace(t, "rm", body, h)
	if code != 403 || !strings.Contains(body, strictWriteOff) {
		t.Fatalf("non-strict refusal: %d %s", code, body)
	}
	if !opsNote(s, "脱敏规则 #1") {
		t.Fatal("the op list lost the real reason")
	}
}

// -H follows the login workspace: strict project, plain home library
func TestStrictHomeFollowsLogin(t *testing.T) {
	s, ws, tok := strictWS(t)
	home := s.Store.Workspace(ws.Home)
	os.WriteFile(filepath.Join(home.Path, "h.env"), []byte("K="+maskS1+"\n"), 0o644)
	code, body, h := strictCall(t, s, tok, true, "/v1/rm", `{"path":"h.env","if_match":"*"}`)
	noTrace(t, "home rm", body, h)
	if code != 403 || !strings.Contains(body, strictWriteOff) {
		t.Fatalf("-H on a strict login: %d %s", code, body)
	}
	off := false
	s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Strict: &off})
	code, body, h = strictCall(t, s, tok, true, "/v1/exec", execBody("echo "+maskS1))
	noTrace(t, "home exec", body, h)
	if code != 403 || !strings.Contains(body, plainExecDenied) {
		t.Fatalf("-H on a plain login: %d %s", code, body)
	}
}

func TestStrictGlobalSwitchExpiry(t *testing.T) {
	s, ws, _ := maskWS(t)
	now := time.Now()
	if s.Store.strictAt(ws, now) {
		t.Fatal("strict without a switch")
	}
	until := s.Store.SetStrictFor(2*time.Hour, now)
	if !s.Store.strictAt(ws, now.Add(time.Hour)) || s.Store.strictAt(ws, now.Add(3*time.Hour)) || !until.Equal(now.Add(2*time.Hour)) {
		t.Fatal("global switch window wrong")
	}
	// kept across a restart
	st2, err := OpenStore(s.Store.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if u := st2.StrictUntil(); !u.Equal(until.Round(0)) && u.Sub(until).Abs() > time.Millisecond {
		t.Fatalf("switch lost on restart: %v vs %v", u, until)
	}
	// expired: off, and not written any more
	s.Store.SetStrictFor(time.Millisecond, now.Add(-time.Hour))
	if s.Store.StrictOn(ws) || !s.Store.StrictUntil().IsZero() {
		t.Fatal("expired switch still on")
	}
	raw, _ := os.ReadFile(filepath.Join(s.Store.DataDir(), "state.json"))
	if bytes.Contains(raw, []byte("strict_until")) {
		t.Fatal("expired switch still saved")
	}
	// the panel route
	mux := http.NewServeMux()
	s.strictRoutes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/mask/strict", strings.NewReader(`{"hours":3}`)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"global":true`) || !s.Store.StrictOn(ws) {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/mask/strict", strings.NewReader(`{"hours":0}`)))
	if s.Store.StrictOn(ws) {
		t.Fatal("off did not turn it off")
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/mask/strict", strings.NewReader(`{"hours":1000}`)))
	if w.Code != 400 {
		t.Fatalf("over the cap: %d", w.Code)
	}
}

// Remote admin cannot turn strict mode off (or on)
func TestStrictPanelOnly(t *testing.T) {
	s, ws, _ := strictWS(t)
	admin, _, _ := s.Store.AddAdminToken("ops")
	r := httptest.NewRequest("PATCH", "/v1/admin/workspaces/"+ws.ID, strings.NewReader(`{"strict":false}`))
	r.RemoteAddr = "203.0.113.9:1234"
	r.Header.Set("Authorization", "Bearer "+admin)
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	if w.Code == 200 || !s.Store.Workspace(ws.ID).Strict {
		t.Fatalf("remote admin changed strict: %d %s", w.Code, w.Body.String())
	}
}

// Without bwrap (or off Linux) every strict exec is refused, allowed or not,
// with the exec-disabled wording; non-strict exec runs as before
func TestStrictExecFailsClosed(t *testing.T) {
	s, ws, tok := strictWS(t)
	old := bwrapPath
	bwrapPath = func() string { return "" }
	defer func() { bwrapPath = old }()
	for _, cmd := range []string{"git status", "cat config.env"} {
		code, body, h := strictCall(t, s, tok, false, "/v1/exec", execBody(cmd))
		noTrace(t, cmd, body, h)
		if code != 403 || !strings.Contains(body, strictExecOff) {
			t.Fatalf("%s: %d %s", cmd, code, body)
		}
	}
	if _, body, _ := strictCall(t, s, tok, false, "/v1/hello", ""); strings.Contains(body, `"exec":true`) {
		t.Fatalf("hello offers exec that cannot run: %s", body)
	}
	off := false
	s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Strict: &off})
	if _, body, _ := strictCall(t, s, tok, false, "/v1/hello", ""); !strings.Contains(body, `"exec":true`) {
		t.Fatalf("plain hello: %s", body)
	}
	if code, body, _ := strictCall(t, s, tok, false, "/v1/exec", execBody("echo hi")); code != 200 || !strings.Contains(body, "hi") {
		t.Fatalf("plain exec: %d %s", code, body)
	}
}

// A command outside the allow-list is refused even with bwrap present
func TestStrictExecAllowList(t *testing.T) {
	s, _, tok := strictWS(t)
	old := bwrapPath
	bwrapPath = func() string { return "/nonexistent/bwrap" }
	defer func() { bwrapPath = old }()
	if !strictOS() {
		t.Skip("strict exec is Linux only")
	}
	code, body, h := strictCall(t, s, tok, false, "/v1/exec", execBody("cat config.env"))
	noTrace(t, "cat", body, h)
	if code != 403 || !strings.Contains(body, strictExecOff) {
		t.Fatalf("cat: %d %s", code, body)
	}
}
