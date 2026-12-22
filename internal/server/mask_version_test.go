package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// realHashes are every content hash of the real file a reply could leak:
// the whole file and every span of its lines
func realHashes(content string) []string {
	out := []string{proto.Hash([]byte(content))}
	lines, _ := splitLines([]byte(content))
	for i := range lines {
		for j := i; j <= len(lines); j++ {
			out = append(out, proto.RangeHash(lines[i:j]))
		}
	}
	return out
}

// noRealHash fails when a reply to a masked connection carries a hash of real content
func noRealHash(t *testing.T, what, body string, notes []string, real []string) {
	t.Helper()
	all := body + strings.Join(notes, "\n")
	for _, h := range real {
		if strings.Contains(all, h) {
			t.Fatalf("%s leaks a real-content hash %s: %s", what, h, all)
		}
	}
}

// A masked connection sees and sends versions over the aliased content only;
// they still guard writes exactly, and none of them is a hash of the real file
func TestMaskVersionsAreAliased(t *testing.T) {
	s, ws, tok := maskWS(t)
	m, _ := s.Store.MaskSet()
	disk := func() string {
		b, _ := os.ReadFile(filepath.Join(ws.Path, "config.env"))
		return string(b)
	}
	var real []string
	call := func(path, body string) (int, string) {
		t.Helper()
		code, out, notes := maskCall(t, s, tok, path, body)
		real = append(real, realHashes(disk())...)
		noRealHash(t, path, out, notes, real)
		return code, out
	}
	real = realHashes(maskConfig)

	// (a) full and ranged reads
	_, body := call("/v1/read?path=config.env", "")
	var rr proto.ReadReply
	json.Unmarshal([]byte(body), &rr)
	if rr.Version != proto.Hash(m.Out([]byte(maskConfig))) || rr.Version == proto.Hash([]byte(maskConfig)) {
		t.Fatalf("read version: %s", body)
	}
	_, body = call("/v1/read?path=config.env&start=2&end=3", "")
	var rg proto.ReadReply
	json.Unmarshal([]byte(body), &rg)
	aliasLines := splitLinesN(m.OutS(maskConfig))
	if rg.Version != rr.Version || rg.RangeVersion != proto.RangeHash(aliasLines[1:3]) {
		t.Fatalf("ranged read: %s", body)
	}

	// (b) patch by range_match (lines) lands the secret on disk
	b, _ := json.Marshal(proto.PatchReq{Path: "config.env", RangeMatch: rg.RangeVersion,
		Edits: []proto.Edit{{Op: "lines", Start: 2, End: 3, Lines: []string{"KEY=" + maskA1, "PW=" + maskA2, "C=1"}}}})
	code, body := call("/v1/patch", string(b))
	want := strings.Replace(maskConfig, "\nB=2", "\nC=1\nB=2", 1)
	var wr proto.WriteReply
	json.Unmarshal([]byte(body), &wr)
	if code != 200 || disk() != want || wr.Version != proto.Hash(m.Out([]byte(want))) {
		t.Fatalf("range patch: %d %s %q", code, body, disk())
	}
	// patch (replace) by if_match
	b, _ = json.Marshal(proto.PatchReq{Path: "config.env", IfMatch: wr.Version,
		Edits: []proto.Edit{{Op: "replace", Old: "C=1", New: "C=2"}}})
	code, body = call("/v1/patch", string(b))
	want = strings.Replace(want, "C=1", "C=2", 1)
	json.Unmarshal([]byte(body), &wr)
	if code != 200 || disk() != want || wr.Version != proto.Hash(m.Out([]byte(want))) {
		t.Fatalf("replace patch: %d %s %q", code, body, disk())
	}
	// write by if_match
	next := m.OutS(want) + "D=4\n"
	b, _ = json.Marshal(proto.WriteReq{Path: "config.env", Content: next, IfMatch: wr.Version})
	code, body = call("/v1/write", string(b))
	want += "D=4\n"
	json.Unmarshal([]byte(body), &wr)
	if code != 200 || disk() != want || !strings.Contains(disk(), maskS1) || wr.Version != proto.Hash(m.Out([]byte(want))) {
		t.Fatalf("write: %d %s %q", code, body, disk())
	}

	// (c) a stale aliased version conflicts, current_version in the aliased domain
	cur := proto.Hash(m.Out([]byte(want)))
	stale := rr.Version
	for _, req := range []struct{ path, body string }{
		{"/v1/write", `{"path":"config.env","content":"x\n","if_match":"` + stale + `"}`},
		{"/v1/patch", `{"path":"config.env","if_match":"` + stale + `","edits":[{"op":"replace","old":"D=4","new":"D=5"}]}`},
		{"/v1/patch", `{"path":"config.env","range_match":"` + rg.RangeVersion + `","edits":[{"op":"lines","start":3,"end":4,"lines":["x"]}]}`},
		{"/v1/rm", `{"path":"config.env","if_match":"` + stale + `"}`},
		{"/v1/mv", `{"from":"config.env","to":"moved.env","if_match":"` + stale + `"}`},
		// the real-content hash is not a valid version for a masked connection
		{"/v1/write", `{"path":"config.env","content":"x\n","if_match":"` + proto.Hash([]byte(want)) + `"}`},
	} {
		code, body := call(req.path, req.body)
		var e proto.Error
		json.Unmarshal([]byte(body), &e)
		if code != 409 || e.Code != proto.CodeConflict || e.Current != cur {
			t.Fatalf("%s stale: %d %s (want current %s)", req.path, code, body, cur)
		}
		if disk() != want {
			t.Fatalf("%s stale touched disk: %q", req.path, disk())
		}
	}
	// exists error of if_match "new" carries the aliased version too
	code, body = call("/v1/write", `{"path":"config.env","content":"x\n","if_match":"new"}`)
	if code == 200 || !strings.Contains(body, cur) {
		t.Fatalf("new on existing: %d %s", code, body)
	}

	// mv with the aliased version works; rm of a plain file with its aliased version works
	code, body = call("/v1/mv", `{"from":"config.env","to":"moved.env","if_match":"`+cur+`"}`)
	if code != 200 {
		t.Fatalf("mv: %d %s", code, body)
	}
	os.WriteFile(filepath.Join(ws.Path, "plain.txt"), []byte("no secret\n"), 0o644)
	code, body = call("/v1/rm", `{"path":"plain.txt","if_match":"`+proto.Hash([]byte("no secret\n"))+`"}`)
	if code != 200 {
		t.Fatalf("rm plain: %d %s", code, body)
	}
	// "*" still skips the version check
	code, body = call("/v1/write", `{"path":"star.txt","content":"t=`+maskA1+`\n","if_match":"*"}`)
	if code != 200 {
		t.Fatalf("write *: %d %s", code, body)
	}
}

// Without rules the versions are the real-content hashes, as before
func TestUnmaskedVersionsUnchanged(t *testing.T) {
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	os.WriteFile(filepath.Join(ws.Path, "config.env"), []byte(maskConfig), 0o644)
	_, body, _ := agentCall(t, s, tok, "/v1/read?path=config.env&start=2&end=3", "")
	var rr proto.ReadReply
	json.Unmarshal([]byte(body), &rr)
	if rr.Version != proto.Hash([]byte(maskConfig)) || rr.RangeVersion != proto.RangeHash(splitLinesN(maskConfig)[1:3]) {
		t.Fatalf("unmasked read: %s", body)
	}
	code, body, _ := agentCall(t, s, tok, "/v1/write", `{"path":"config.env","content":"x\n","if_match":"bad"}`)
	if code != 409 || !strings.Contains(body, proto.Hash([]byte(maskConfig))) {
		t.Fatalf("unmasked conflict: %d %s", code, body)
	}
}

// The rules are global: a second project workspace and the home library (-H)
// are masked by the same set
func TestMaskIsGlobal(t *testing.T) {
	s, ws, _ := maskWS(t)
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "o.txt"), []byte("K="+maskS1+"\n"), 0o644)
	ow, err := s.Store.AddWorkspace("other", other, false, false)
	if err != nil {
		t.Fatal(err)
	}
	otok, _ := s.Store.AddToken(ow.ID, "other")
	code, body, _ := maskCall(t, s, otok, "/v1/read?path=o.txt", "")
	if code != 200 || !strings.Contains(body, maskA1) {
		t.Fatalf("other workspace: %d %s", code, body)
	}
	home := s.Store.Workspace(ws.Home)
	os.WriteFile(filepath.Join(home.Path, "h.txt"), []byte("H="+maskS2+"\n"), 0o644)
	tok, _ := s.Store.AddToken(ws.ID, "h")
	r := httptest.NewRequest("GET", "/v1/read?path=h.txt", nil)
	r.RemoteAddr = "203.0.113.9:1234"
	r.Header.Set("Authorization", "Bearer "+tok.Secret)
	r.Header.Set(proto.HomeHeader, "1")
	r.Header.Set(proto.ClientHeader, proto.ClientVersion)
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	noLeak(t, "home read", w.Body.String(), nil)
	var rr proto.ReadReply
	json.Unmarshal(w.Body.Bytes(), &rr)
	if w.Code != 200 || rr.Content != "H="+maskA2+"\n" {
		t.Fatalf("home read: %d %s", w.Code, w.Body.String())
	}
}

// Per-workspace rules of an older state file fold into one global list,
// de-duplicated, and the file is rewritten in the new shape
func TestMaskMigratesToGlobal(t *testing.T) {
	dir := t.TempDir()
	st := map[string]any{
		"workspaces": []map[string]any{
			{"id": "w1", "name": "a", "path": t.TempDir(), "created": "2026-01-01T00:00:00Z"},
			{"id": "w2", "name": "b", "path": t.TempDir(), "created": "2026-02-01T00:00:00Z"},
		},
		"masks": map[string][]MaskRule{
			"w2": {{Secret: maskS1, Alias: maskA1}, {Secret: "other-secret", Alias: "OTHER-ALIAS!"}},
			"w1": {{Secret: maskS1, Alias: maskA1}, {Secret: maskS2, Alias: maskA2}},
		},
	}
	raw, _ := json.Marshal(st)
	os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := s.MaskRules()
	want := []MaskRule{{Secret: maskS1, Alias: maskA1}, {Secret: maskS2, Alias: maskA2}, {Secret: "other-secret", Alias: "OTHER-ALIAS!"}}
	if len(got) != len(want) {
		t.Fatalf("merged: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("merged %d: %v", i, got)
		}
	}
	if m, err := s.MaskSet(); err != nil || m == nil {
		t.Fatalf("set: %v %v", m, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	var f stateFile
	json.Unmarshal(b, &f)
	if len(f.Masks) != 0 || len(f.Mask) != 3 {
		t.Fatalf("saved shape: masks=%v mask=%v", f.Masks, f.Mask)
	}
	// two workspaces with the same alias for different secrets fail closed
	dir2 := t.TempDir()
	st["masks"] = map[string][]MaskRule{"w1": {{Secret: maskS1, Alias: maskA1}}, "w2": {{Secret: "another-secret-x1", Alias: maskA1[:17]}}}
	raw, _ = json.Marshal(st)
	os.WriteFile(filepath.Join(dir2, "state.json"), raw, 0o600)
	s2, err := OpenStore(dir2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.MaskSet(); err == nil {
		t.Fatal("conflicting migrated rules must fail closed")
	}
}

// gh attach publishes in alias form: the body and names are not reverse-mapped,
// a workspace path is, and real secrets in the text or inline data are refused
func TestMaskGHAttachStaysAliased(t *testing.T) {
	s, ws, _ := maskWS(t)
	m, _ := s.Store.MaskSet()
	c := &reqCtx{mask: m, root: ws.Path, tok: &Token{ID: "t"}}
	body := `{"repo":"o/r","body":"key is ` + maskA1 + ` {{a.png}}","files":[{"name":"` + maskA1 + `.png","path":"keys/` + maskA1 + `.txt"},{"name":"b.png","data":"aGVsbG8="}]}`
	r := httptest.NewRequest("POST", "/v1/gh/attach", strings.NewReader(body))
	if err := maskRequest(c, r, "gh-attach"); err != nil {
		t.Fatal(err)
	}
	var req proto.GHAttachReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(req.Body, maskS1) || !strings.Contains(req.Body, maskA1) || req.Files[0].Name != maskA1+".png" {
		t.Fatalf("text was reverse-mapped: %+v", req)
	}
	if req.Files[0].Path != "keys/"+maskS1+".txt" || string(req.Files[1].Data) != "hello" {
		t.Fatalf("path/data: %+v", req.Files)
	}
	files, err := attachFiles(ws.Path, nil, req.Files, m)
	if err != nil || len(files) != 2 || files[0].Name != maskA1+".png" {
		t.Fatalf("attach files: %v %+v", err, files)
	}
	// the AI sending a real secret in the body is refused
	r = httptest.NewRequest("POST", "/v1/gh/attach", strings.NewReader(`{"repo":"o/r","body":"`+maskS1+`","files":[{"name":"b.png","data":"aGVsbG8="}]}`))
	if err := maskRequest(c, r, "gh-attach"); err == nil || strings.Contains(err.Error(), maskS1) {
		t.Fatalf("secret in body: %v", err)
	}
	// inline data holding a secret is refused
	if _, err := attachFiles(ws.Path, nil, []proto.AttachFile{{Name: "x.png", Data: []byte("k=" + maskS1)}}, m); err == nil {
		t.Fatal("inline data with a secret was accepted")
	}
	// a workspace file goes up aliased; a binary holding a secret is refused
	files, err = attachFiles(ws.Path, nil, []proto.AttachFile{{Name: "c.txt", Path: "config.env"}}, m)
	if err != nil || strings.Contains(string(files[0].Data), maskS1) || !strings.Contains(string(files[0].Data), maskA1) {
		t.Fatalf("workspace file: %v", err)
	}
	if _, err := attachFiles(ws.Path, nil, []proto.AttachFile{{Path: "bin.dat"}}, m); err == nil {
		t.Fatal("binary with a secret was uploaded")
	}
}
