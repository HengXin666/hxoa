package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func notices(w *httptest.ResponseRecorder) []string {
	h := w.Header().Get("X-Hxoa-Notice")
	if h == "" {
		return nil
	}
	raw, _ := base64.StdEncoding.DecodeString(h)
	var list []string
	json.Unmarshal(raw, &list)
	return list
}

func TestParseDiffU0(t *testing.T) {
	out := `diff --git a/a.go b/a.go
index 1..2 100644
--- a/a.go
+++ b/a.go
@@ -3,0 +4,2 @@ func x
+one
+two
@@ -10 +12 @@
-old
+new
diff --git a/gone.go b/gone.go
deleted file mode 100644
--- a/gone.go
+++ /dev/null
@@ -1,3 +0,0 @@
-x
`
	got := parseDiffU0(out)
	want := []fileHunks{{Path: "a.go", Ranges: [][2]int{{4, 5}, {12, 12}}}, {Path: "gone.go", Ranges: [][2]int{{0, -1}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if s := rangesText(got[0].Ranges); s != "4-5, 12" {
		t.Fatal(s)
	}
}

// Direct mode: B read a file, A writes it, B hears about it once on its next
// call; A and a connection that never read it hear nothing.
func TestDirectChangeNotice(t *testing.T) {
	s, root := remoteServer(t)
	os.WriteFile(filepath.Join(root, "x.go"), []byte("package x\n"), 0o644)
	ws, err := s.Store.AddWorkspace("w", root, false, false)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Store.AddToken(ws.ID, "a")
	b, _ := s.Store.AddToken(ws.ID, "b")
	c, _ := s.Store.AddToken(ws.ID, "c")

	adminDo(s, "GET", "/v1/read?path=x.go", b.Secret, "")
	_, out := adminDo(s, "GET", "/v1/read?path=x.go", a.Secret, "")
	v := out["version"].(string)
	if w, _ := adminDo(s, "POST", "/v1/write", a.Secret, `{"path":"x.go","content":"package y\n","if_match":"`+v+`"}`); w.Code != 200 {
		t.Fatal("write", w.Code, w.Body.String())
	}
	w, _ := adminDo(s, "GET", "/v1/hello", b.Secret, "")
	if n := notices(w); len(n) != 1 || !strings.Contains(n[0], "x.go") || !strings.Contains(n[0], "a") {
		t.Fatalf("b notices: %v", n)
	}
	if w, _ := adminDo(s, "GET", "/v1/hello", b.Secret, ""); notices(w) != nil {
		t.Fatal("told twice")
	}
	for _, tok := range []string{a.Secret, c.Secret} {
		if w, _ := adminDo(s, "GET", "/v1/hello", tok, ""); notices(w) != nil {
			t.Fatalf("unexpected notice: %v", notices(w))
		}
	}
}

// Worker mode: a commit landing on the user's branch is reported to a
// connection that read the file, not to the one whose branch already has it.
func TestLandedNotice(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, root := remoteServer(t)
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run(root, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(root, "x.go"), []byte("a\nb\nc\n"), 0o644)
	run(root, "add", "-A")
	run(root, "commit", "-qm", "init")
	ws, err := s.Store.AddWorkspace("w", root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Store.AddToken(ws.ID, "a")
	b, _ := s.Store.AddToken(ws.ID, "b")
	adminDo(s, "GET", "/v1/read?path=x.go", a.Secret, "")
	adminDo(s, "GET", "/v1/read?path=x.go", b.Secret, "")

	wsCopy := s.Store.Workspace(ws.ID)
	wt := &watcher{last: map[string]string{}, told: map[string]bool{}}
	s.scanMainline(wsCopy, wt) // first look only records the refs

	// a commits in its worktree and merges into main
	aTok, _ := s.Store.TokenByID(a.ID)
	adir := workerDir(wsCopy, aTok)
	os.WriteFile(filepath.Join(adir, "x.go"), []byte("a\nB\nc\n"), 0o644)
	run(adir, "commit", "-qam", "change b")
	run(root, "merge", "-q", "--ff-only", workerBranch(aTok))
	s.scanMainline(wsCopy, wt)

	wb, _ := adminDo(s, "GET", "/v1/hello", b.Secret, "")
	if n := notices(wb); len(n) != 1 || !strings.Contains(n[0], "x.go (新版第 2 行)") || !strings.Contains(n[0], "main") {
		t.Fatalf("b notices: %v", n)
	}
	if wa, _ := adminDo(s, "GET", "/v1/hello", a.Secret, ""); notices(wa) != nil {
		t.Fatalf("author told: %v", notices(wa))
	}
	s.scanMainline(wsCopy, wt)
	if wb, _ := adminDo(s, "GET", "/v1/hello", b.Secret, ""); notices(wb) != nil {
		t.Fatal("told twice")
	}
}

// Direct mode: a change that bypasses the file API (here a plain os write,
// as exec or the user's editor would do) reaches the connection that read the
// file, once; a new file in a listed directory is reported as a directory
// change; a connection's own hxoa write is not reported back to it.
func TestOutOfBandChangeNotice(t *testing.T) {
	old := rescanGap
	rescanGap = 0
	defer func() { rescanGap = old }()

	s, root := remoteServer(t)
	os.MkdirAll(filepath.Join(root, "docs"), 0o755)
	os.WriteFile(filepath.Join(root, "docs", "adr.md"), []byte("v1\n"), 0o644)
	ws, err := s.Store.AddWorkspace("w", root, false, false)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Store.AddToken(ws.ID, "a")
	b, _ := s.Store.AddToken(ws.ID, "b")

	adminDo(s, "GET", "/v1/read?path=docs/adr.md", b.Secret, "")
	adminDo(s, "GET", "/v1/ls?path=docs", b.Secret, "")
	if w, _ := adminDo(s, "GET", "/v1/hello", b.Secret, ""); notices(w) != nil {
		t.Fatalf("nothing changed yet: %v", notices(w))
	}

	// out-of-band edit, with a different size so coarse mtimes still differ
	os.WriteFile(filepath.Join(root, "docs", "adr.md"), []byte("v2 longer\n"), 0o644)
	w, _ := adminDo(s, "GET", "/v1/hello", b.Secret, "")
	if n := notices(w); len(n) != 1 || !strings.Contains(n[0], "docs/adr.md") || !strings.Contains(n[0], "不是经 hxoa") {
		t.Fatalf("b notices: %v", n)
	}
	if w, _ := adminDo(s, "GET", "/v1/hello", b.Secret, ""); notices(w) != nil {
		t.Fatalf("told twice: %v", notices(w))
	}

	// a new file appears in the listed directory
	os.WriteFile(filepath.Join(root, "docs", "adr-2.md"), []byte("x\n"), 0o644)
	bumpDir(t, filepath.Join(root, "docs"))
	w, _ = adminDo(s, "GET", "/v1/hello", b.Secret, "")
	if n := notices(w); len(n) != 1 || !strings.Contains(n[0], "目录 docs") {
		t.Fatalf("dir notice: %v", n)
	}

	// a lists docs and creates a file there itself: no notice back to a
	adminDo(s, "GET", "/v1/ls?path=docs", a.Secret, "")
	if w, _ := adminDo(s, "POST", "/v1/write", a.Secret, `{"path":"docs/adr-3.md","content":"y\n","if_match":"new"}`); w.Code != 200 {
		t.Fatal("write", w.Code, w.Body.String())
	}
	if w, _ := adminDo(s, "GET", "/v1/hello", a.Secret, ""); notices(w) != nil {
		t.Fatalf("own write told back: %v", notices(w))
	}
}

// bumpDir moves a directory's mtime forward, for filesystems whose
// timestamps are too coarse to tell two writes in a test apart.
func bumpDir(t *testing.T, dir string) {
	t.Helper()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	later := fi.ModTime().Add(time.Second)
	os.Chtimes(dir, later, later)
}
