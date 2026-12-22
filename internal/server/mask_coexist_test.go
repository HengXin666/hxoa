package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// Issue #85: an alias may already stand in the workspace as plain text. It is
// accepted, and a write back restores the secret and the natural alias by position

// coexistFile holds the secret on line 2 and the same alias as plain text on line 3
const coexistFile = "A=1\nKEY=" + maskS1 + "\nDOC=" + maskA1 + "\nB=2\n"

func coexistWS(t *testing.T) (*Server, *Workspace, *Token) {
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
	put("c.env", coexistFile)
	put(maskS1+"/a.txt", "in the secret dir\n")
	put("docs/"+maskA1+".md", "natural name\n")
	prep, err := s.Store.SetMask([]MaskRule{{Secret: maskS1, Alias: maskA1}})
	if err != nil {
		t.Fatal(err)
	}
	if prep.Partial || len(prep.Found) == 0 {
		t.Fatalf("found: %+v", prep)
	}
	return s, ws, tok
}

func readFile(t *testing.T, ws *Workspace, rel string) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(ws.Path, rel))
	return string(b)
}

func TestMaskCoexistRuleSaves(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "notes.md"), []byte("first\nuse "+maskA1+" here\n"), 0o644)
	prep, err := PrepareMask([]maskRoot{{"proj", root}}, []MaskRule{{Secret: maskS1, Alias: maskA1}})
	if err != nil {
		t.Fatal(err)
	}
	want := MaskFound{Rule: 1, Workspace: "proj", Path: "notes.md", Line: 2}
	if len(prep.Found) != 1 || prep.Found[0] != want || prep.Partial || !prep.natural[0] {
		t.Fatalf("found: %+v", prep)
	}
	// icase: any casing counts, the panel never sees the secret
	prep, err = PrepareMask([]maskRoot{{"proj", root}}, []MaskRule{{Secret: "sk-LIVE-1234567890", Alias: strings.ToLower(maskA1), ICase: true}})
	if err != nil || len(prep.Found) != 1 || prep.Found[0].Line != 2 {
		t.Fatalf("icase found: %v %+v", err, prep)
	}
}

// A drawn alias needs only to differ from the other rules: with every 3-byte
// candidate already in the workspace it is still drawn, fast
func TestMaskAutoAliasCrowdedWorkspace(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	for _, x := range aliasChars {
		for _, y := range aliasChars {
			for _, z := range aliasChars {
				b.WriteString(string([]rune{x, y, z}) + " ")
			}
		}
	}
	os.WriteFile(filepath.Join(root, "all.txt"), []byte(b.String()), 0o644)
	start := time.Now()
	prep, err := PrepareMask(pathRoots(root), []MaskRule{{Secret: "k9!"}})
	if err != nil || len(prep.Rules[0].Alias) != 3 || prep.Rules[0].Alias == "k9!" {
		t.Fatalf("auto alias: %v %+v", err, prep)
	}
	if !prep.natural[0] || len(prep.Found) == 0 {
		t.Fatalf("the drawn alias is in the workspace and should be listed: %+v", prep)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("auto alias took %v", d)
	}
}

// The scan stops at its budget and says so
func TestMaskScanBudget(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 200; i++ {
		os.WriteFile(filepath.Join(root, "f"+itoa(i)), []byte("x"), 0o644)
	}
	sc := scanAliases(pathRoots(root), []needle{{"nothere", false}}, []bool{true}, time.Now().Add(-time.Second))
	if sc.complete {
		t.Fatal("an expired budget must leave the scan partial")
	}
	if sc = scanAliases(pathRoots(root), []needle{{"nothere", false}}, []bool{true}, time.Time{}); !sc.complete || sc.hit[0] {
		t.Fatalf("full scan: %+v", sc)
	}
}

func TestMaskCoexistAgent(t *testing.T) {
	s, ws, tok := coexistWS(t)
	m, _ := s.Store.MaskSet()
	view := m.OutS(coexistFile)
	reset := func() { os.WriteFile(filepath.Join(ws.Path, "c.env"), []byte(coexistFile), 0o644) }
	disk := func() string { return readFile(t, ws, "c.env") }
	_, body, _ := maskCall(t, s, tok, "/v1/read?path=c.env", "")
	var rr proto.ReadReply
	json.Unmarshal([]byte(body), &rr)
	if rr.Content != view || strings.Count(rr.Content, maskA1) != 2 {
		t.Fatalf("read: %s", body)
	}
	write := func(content string) (int, string) {
		b, _ := json.Marshal(proto.WriteReq{Path: "c.env", Content: content, IfMatch: proto.Hash([]byte(view))})
		code, body, _ := maskCall(t, s, tok, "/v1/write", string(b))
		return code, body
	}
	// an unrelated line edited: secret and natural alias come back byte-exact
	if code, body := write(strings.Replace(view, "B=2", "B=3", 1)); code != 200 || disk() != strings.Replace(coexistFile, "B=2", "B=3", 1) {
		t.Fatalf("unrelated edit: %d %s %q", code, body, disk())
	}
	reset()
	// the natural alias line deleted: allowed, the secret kept
	if code, body := write(strings.Replace(view, "DOC="+maskA1+"\n", "", 1)); code != 200 || disk() != "A=1\nKEY="+maskS1+"\nB=2\n" {
		t.Fatalf("delete natural: %d %s %q", code, body, disk())
	}
	reset()
	// the secret line deleted: refused, file untouched
	if code, body := write(strings.Replace(view, "KEY="+maskA1+"\n", "", 1)); code != 403 || !strings.Contains(body, "脱敏规则 #1") || disk() != coexistFile {
		t.Fatalf("delete secret: %d %s %q", code, body, disk())
	}
	// a new line with the alias lands literal
	if code, body := write(view + "NEW=" + maskA1 + "\n"); code != 200 || disk() != coexistFile+"NEW="+maskA1+"\n" {
		t.Fatalf("insert alias: %d %s %q", code, body, disk())
	}
	reset()
	// patch replace whose old holds the alias at the secret's position
	b, _ := json.Marshal(proto.PatchReq{Path: "c.env", IfMatch: proto.Hash([]byte(view)),
		Edits: []proto.Edit{{Op: "replace", Old: "KEY=" + maskA1 + "\nDOC", New: "KEY=" + maskA1 + "\nDOC2"}}})
	if code, body, _ := maskCall(t, s, tok, "/v1/patch", string(b)); code != 200 || disk() != strings.Replace(coexistFile, "DOC=", "DOC2=", 1) {
		t.Fatalf("patch replace: %d %s %q", code, body, disk())
	}
	reset()
	// patch lines rewriting the natural line keeps the secret line above it
	b, _ = json.Marshal(proto.PatchReq{Path: "c.env", IfMatch: proto.Hash([]byte(view)),
		Edits: []proto.Edit{{Op: "lines", Start: 2, End: 3, Lines: []string{"KEY=" + maskA1, "DOC=none"}}}})
	if code, body, _ := maskCall(t, s, tok, "/v1/patch", string(b)); code != 200 || disk() != strings.Replace(coexistFile, "DOC="+maskA1, "DOC=none", 1) {
		t.Fatalf("patch lines: %d %s %q", code, body, disk())
	}
	reset()
	// a replace that rewrites the alias at the secret's position as the secret is refused
	b, _ = json.Marshal(proto.PatchReq{Path: "c.env", IfMatch: proto.Hash([]byte(view)),
		Edits: []proto.Edit{{Op: "replace", Old: "KEY=" + maskA1, New: "KEY=" + maskA1[:3] + "x" + maskA1[4:]}}})
	if code, _, _ := maskCall(t, s, tok, "/v1/patch", string(b)); code != 403 || disk() != coexistFile {
		t.Fatalf("partial alias edit: %d %q", code, disk())
	}
}

func TestMaskCoexistICase(t *testing.T) {
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	const file = "k=Acme\nn=zorb\nx\n"
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte(file), 0o644)
	if _, err := s.Store.SetMask([]MaskRule{{Secret: "Acme", Alias: "Zorb", ICase: true}}); err != nil {
		t.Fatal(err)
	}
	disk := func() string { return readFile(t, ws, "a.txt") }
	view := "k=Zorb\nn=zorb\nx\n"
	write := func(content string) (int, string) {
		b, _ := json.Marshal(proto.WriteReq{Path: "a.txt", Content: content, IfMatch: proto.Hash([]byte(view))})
		code, body, _ := icaseCall(t, s, tok, "/v1/write", string(b))
		return code, body
	}
	if code, body := write("k=Zorb\nn=zorb\ny\n"); code != 200 || disk() != "k=Acme\nn=zorb\ny\n" {
		t.Fatalf("unrelated edit: %d %s %q", code, body, disk())
	}
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte(file), 0o644)
	// recasing the secret's alias lands the secret in that casing; the natural one stays alias
	if code, body := write("k=ZORB\nn=ZORB\nx\n"); code != 200 || disk() != "k=ACME\nn=ZORB\nx\n" {
		t.Fatalf("recase: %d %s %q", code, body, disk())
	}
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte(file), 0o644)
	if code, _ := write("n=zorb\nx\n"); code != 403 || disk() != file {
		t.Fatalf("drop secret: %d %q", code, disk())
	}
}

func TestMaskCoexistCopyRoundTrip(t *testing.T) {
	s, ws, tok := coexistWS(t)
	_, body, _ := maskCall(t, s, tok, "/v1/ws/pull?origin="+testCopy, "")
	var pr wsync.PullReply
	json.Unmarshal([]byte(body), &pr)
	var got string
	for _, o := range pr.Ops {
		if o.Path == "c.env" {
			got = string(o.Data)
		}
	}
	if strings.Count(got, maskA1) != 2 {
		t.Fatalf("pull: %q", got)
	}
	edited := strings.Replace(got, "A=1", "A=7", 1) + "NEW=" + maskA1 + "\n"
	code, body, _ := maskCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("c.env", sha(got), edited)))
	if r := pushed(t, body); code != 200 || len(r) != 1 || r[0].Status != wsync.Applied || r[0].Hash != sha(edited) {
		t.Fatalf("push: %d %s", code, body)
	}
	want := strings.Replace(coexistFile, "A=1", "A=7", 1) + "NEW=" + maskA1 + "\n"
	if d := readFile(t, ws, "c.env"); d != want {
		t.Fatalf("disk after push: %q", d)
	}
}

// Paths resolve against the disk: as written if it exists, else alias -> secret
// if that exists, else (a new name) literal
func TestMaskCoexistPaths(t *testing.T) {
	s, ws, tok := coexistWS(t)
	read := func(p string) (int, string) {
		code, body, _ := maskCall(t, s, tok, "/v1/read?path="+p, "")
		var rr proto.ReadReply
		json.Unmarshal([]byte(body), &rr)
		return code, rr.Content
	}
	if code, c := read(maskA1 + "/a.txt"); code != 200 || c != "in the secret dir\n" {
		t.Fatalf("secret dir by alias: %d %q", code, c)
	}
	if code, c := read("docs/" + maskA1 + ".md"); code != 200 || c != "natural name\n" {
		t.Fatalf("natural name: %d %q", code, c)
	}
	// both exist: the literal one wins
	os.MkdirAll(filepath.Join(ws.Path, "both"), 0o755)
	os.WriteFile(filepath.Join(ws.Path, "both", maskA1), []byte("literal\n"), 0o644)
	os.WriteFile(filepath.Join(ws.Path, "both", maskS1), []byte("secret\n"), 0o644)
	if _, c := read("both/" + maskA1); c != "literal\n" {
		t.Fatalf("both: %q", c)
	}
	// a new file in the secret dir lands there; a new name stays literal
	maskCall(t, s, tok, "/v1/write", `{"path":"`+maskA1+`/b.txt","content":"b\n","if_match":"new"}`)
	if readFile(t, ws, maskS1+"/b.txt") != "b\n" {
		t.Fatal("new file in the secret dir")
	}
	maskCall(t, s, tok, "/v1/write", `{"path":"new-`+maskA1+`.txt","content":"n\n","if_match":"new"}`)
	if readFile(t, ws, "new-"+maskA1+".txt") != "n\n" {
		t.Fatal("new name not literal")
	}
	// mv: from resolves to the secret dir's file, to stays literal
	if code, body, _ := maskCall(t, s, tok, "/v1/mv", `{"from":"`+maskA1+`/b.txt","to":"moved-`+maskA1+`.txt","if_match":"*"}`); code != 200 || readFile(t, ws, "moved-"+maskA1+".txt") != "b\n" {
		t.Fatalf("mv: %d %s", code, body)
	}
}

// Free text keeps a natural alias literal, with a notice once per token; a
// non-natural rule still maps
func TestMaskCoexistFreeText(t *testing.T) {
	s, _, tok := coexistWS(t)
	_, body, notes := maskCall(t, s, tok, "/v1/exec", execBody("cat docs/"+maskA1+".md"))
	var er proto.ExecReply
	json.Unmarshal([]byte(body), &er)
	if er.Stdout != "natural name\n" || !strings.Contains(strings.Join(notes, "\n"), "脱敏规则 #1 的别名在工作区里本来就有") {
		t.Fatalf("exec natural: %s %v", body, notes)
	}
	_, _, notes = maskCall(t, s, tok, "/v1/exec", execBody("echo "+maskA1))
	if strings.Contains(strings.Join(notes, "\n"), "本来就有") {
		t.Fatalf("notice repeated: %v", notes)
	}
	m, _ := s.Store.MaskSet()
	if !m.isNatural(0) {
		t.Fatal("rule should be natural")
	}
	// a rule that is not natural maps as before
	m2 := mustMask(t, MaskRule{Secret: maskS1, Alias: maskA1})
	if got, err := m2.freeText("x "+maskA1, nil); err != nil || got != "x "+maskS1 {
		t.Fatalf("non-natural: %q %v", got, err)
	}
	// a write landing the alias literally makes a rule natural
	m2.markWritten([]byte(maskA1))
	if got, _ := m2.freeText("x "+maskA1, nil); got != "x "+maskA1 {
		t.Fatalf("after write: %q", got)
	}
}

// The restore stays fast on a large file, and an edit of every line keeps
// every secret (lines pair up one to one when the diff gives up)
func TestMaskRestoreLargeFile(t *testing.T) {
	m := mustMask(t, MaskRule{Secret: maskS1, Alias: maskA1})
	var b strings.Builder
	for i := 0; i < 40000; i++ {
		b.WriteString("line " + itoa(i) + " " + maskS1 + " " + maskA1 + " text\n")
	}
	R := []byte(b.String())
	A := m.Out(R)
	start := time.Now()
	for _, N := range []string{strings.Replace(string(A), "line 20000 ", "LINE 20000 ", 1), strings.ReplaceAll(string(A), "text", "txet")} {
		out, err := m.restore(R, []byte(N))
		if err != nil || m.counts(out)[0] != 40000 || strings.Count(string(out), maskA1) != 40000 {
			t.Fatalf("restore: %v", err)
		}
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("restore took %v", d)
	}
}
