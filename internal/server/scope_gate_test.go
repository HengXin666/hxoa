package server

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// scopeWS is a workspace with exec on and files inside and outside docs/.
func scopeWS(t *testing.T) (*Server, *Workspace) {
	t.Helper()
	s, root := remoteServer(t)
	p := filepath.Join(root, "proj")
	for f, c := range map[string]string{"docs/a.md": "needle docs\n", "docs/sub/b.md": "needle sub\n", "secret.txt": "needle secret\n", "src/x.go": "needle src\n"} {
		os.MkdirAll(filepath.Dir(filepath.Join(p, f)), 0o755)
		os.WriteFile(filepath.Join(p, f), []byte(c), 0o644)
	}
	os.Symlink("../secret.txt", filepath.Join(p, "docs", "link.txt"))
	w, err := s.Store.AddWorkspace("proj", p, false, true)
	if err != nil {
		t.Fatal(err)
	}
	return s, w
}

func scopedToken(t *testing.T, s *Server, ws *Workspace, label string, paths []string, ro bool) *Token {
	t.Helper()
	tok, err := s.Store.AddToken(ws.ID, label)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetTokenScope(tok.ID, &paths, &ro); err != nil {
		t.Fatal(err)
	}
	tok, _ = s.Store.TokenByID(tok.ID)
	return tok
}

func TestScopeReadOnly(t *testing.T) {
	s, ws := scopeWS(t)
	tok := scopedToken(t, s, ws, "ro", nil, true)
	for _, c := range []struct{ path, body string }{
		{"/v1/write", `{"path":"n.txt","content":"x","if_match":"new"}`},
		{"/v1/patch", `{"path":"secret.txt","edits":[{"op":"replace","old":"a","new":"b"}]}`},
		{"/v1/rm", `{"path":"secret.txt"}`},
		{"/v1/mv", `{"from":"secret.txt","to":"s2.txt"}`},
		{"/v1/mkdir", `{"path":"d"}`},
		{"/v1/exec", execBody("echo hi")},
		{"/v1/merge", `{}`},
	} {
		if code, body, _ := agentCall(t, s, tok, c.path, c.body); code != 403 || !strings.Contains(body, `"denied"`) {
			t.Fatalf("%s on a read-only token: %d %s", c.path, code, body)
		}
	}
	if _, err := os.Stat(filepath.Join(ws.Path, "n.txt")); err == nil {
		t.Fatal("read-only write landed")
	}
	if code, body, _ := agentCall(t, s, tok, "/v1/read?path=secret.txt", ""); code != 200 || !strings.Contains(body, "needle secret") {
		t.Fatalf("read-only read: %d %s", code, body)
	}
	if code, _, _ := agentCall(t, s, tok, "/v1/grep", `{"pattern":"needle"}`); code != 200 {
		t.Fatal("read-only grep", code)
	}
	refused := false
	for _, e := range s.ops.list() {
		refused = refused || (e.Who == "ro" && e.Op == "write" && !e.OK && strings.Contains(e.Note, "只读"))
	}
	if !refused {
		t.Fatal("refusal not in the op log")
	}
	var h proto.Hello
	_, body, _ := agentCall(t, s, tok, "/v1/hello", "")
	json.Unmarshal([]byte(body), &h)
	if !h.RO || h.Paths != nil {
		t.Fatalf("hello: %s", body)
	}
	if p := s.Prompt(ws, tok); !strings.Contains(p, "只读") {
		t.Fatalf("prompt does not say read-only:\n%s", p)
	}
}

func TestScopePaths(t *testing.T) {
	s, ws := scopeWS(t)
	tok := scopedToken(t, s, ws, "docs", []string{"docs"}, false)
	ok := func(path, body string) string {
		t.Helper()
		code, out, _ := agentCall(t, s, tok, path, body)
		if code != 200 {
			t.Fatalf("%s %s: %d %s", path, body, code, out)
		}
		return out
	}
	no := func(path, body string) {
		t.Helper()
		if code, out, _ := agentCall(t, s, tok, path, body); code != 403 {
			t.Fatalf("%s %s let through: %d %s", path, body, code, out)
		}
	}
	ok("/v1/read?path=docs/a.md", "")
	ok("/v1/write", `{"path":"docs/new.md","content":"x","if_match":"new"}`)
	no("/v1/read?path=secret.txt", "")
	no("/v1/read?path=/src/x.go", "")
	no("/v1/read?path=docs/../secret.txt", "")
	no("/v1/read?path=docs/link.txt", "") // symlink out of docs
	no("/v1/write", `{"path":"src/y.go","content":"x","if_match":"new"}`)
	no("/v1/mv", `{"from":"docs/a.md","to":"a.md"}`)
	no("/v1/ls?path=src", "")
	no("/v1/grep", `{"pattern":"needle","path":"src"}`)
	no("/v1/exec", execBody("cat secret.txt"))
	no("/v1/gh/attach", `{"repo":"o/r","files":[{"path":"secret.txt"}]}`) // gh attach is on, but only for files in docs

	var h proto.Hello
	json.Unmarshal([]byte(ok("/v1/hello", "")), &h)
	if h.RO || strings.Join(h.Paths, ",") != "docs" || !strings.Contains(s.Prompt(ws, tok), "只开放了 docs") {
		t.Fatalf("hello / prompt: %+v", h)
	}

	var ls proto.LsReply
	json.Unmarshal([]byte(ok("/v1/ls?depth=3", "")), &ls)
	var got []string
	for _, e := range ls.Entries {
		got = append(got, e.Path)
	}
	if strings.Join(got, ",") != "docs,docs/a.md,docs/link.txt,docs/new.md,docs/sub,docs/sub/b.md" {
		t.Fatalf("root ls: %v", got)
	}
	var g proto.TextReply
	json.Unmarshal([]byte(ok("/v1/grep", `{"pattern":"needle"}`)), &g)
	if strings.Contains(g.Text, "secret") || strings.Contains(g.Text, "src") || !strings.Contains(g.Text, "docs/a.md") || !strings.Contains(g.Text, "docs/sub/b.md") {
		t.Fatalf("root grep: %q", g.Text)
	}

	r := httptest.NewRequest("GET", "/v1/tar", nil)
	r.Header.Set("Authorization", "Bearer "+tok.Secret)
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	tr := tar.NewReader(zr)
	var names []string
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, strings.TrimSuffix(h.Name, "/"))
	}
	sort.Strings(names)
	if j := strings.Join(names, ","); strings.Contains(j, "secret") || strings.Contains(j, "src") || !strings.Contains(j, "docs/sub/b.md") {
		t.Fatalf("root tar: %v", names)
	}
}

func TestNormPaths(t *testing.T) {
	got, err := normPaths([]string{"b/", "/a", "a/c", "b", ""})
	if err != nil || strings.Join(got, ",") != "a,b" {
		t.Fatal(got, err)
	}
	if got, _ := normPaths([]string{"docs", "."}); got != nil {
		t.Fatal("root should open everything", got)
	}
	if _, err := normPaths([]string{"a/../b"}); err == nil {
		t.Fatal(".. accepted")
	}
}

// gh attach is on for every connection, read-only ones included; only the owner turns it off.
func TestAttachOwnerOptOut(t *testing.T) {
	s, ws := scopeWS(t)
	tok := scopedToken(t, s, ws, "ro", nil, true)
	var h proto.Hello
	_, body, _ := agentCall(t, s, tok, "/v1/hello", "")
	json.Unmarshal([]byte(body), &h)
	if !h.Attach {
		t.Fatalf("attach must be on by default: %s", body)
	}
	off := false
	if _, err := s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Attach: &off}); err != nil {
		t.Fatal(err)
	}
	code, body, _ := agentCall(t, s, tok, "/v1/gh/attach", `{"repo":"o/r","files":[{"path":"docs/a.md"}]}`)
	if code != 403 || !strings.Contains(body, "关掉") {
		t.Fatalf("opted out: %d %s", code, body)
	}
	_, body, _ = agentCall(t, s, tok, "/v1/hello", "")
	if json.Unmarshal([]byte(body), &h); h.Attach {
		t.Fatalf("hello after opt-out: %s", body)
	}
}
