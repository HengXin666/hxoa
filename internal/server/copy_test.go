package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

const testCopy = "copy-0123456789ab"

func sha(s string) string {
	b := sha256.Sum256([]byte(s))
	return hex.EncodeToString(b[:])
}

func pushBody(ops ...wsync.WireOp) string {
	b, _ := json.Marshal(wsync.CopyPushReq{Origin: testCopy, Ops: ops})
	return string(b)
}

func writeOp(path, base, content string) wsync.WireOp {
	return wsync.WireOp{Op: wsync.Op{Kind: wsync.KindWrite, Path: path, Hash: sha(content), Size: int64(len(content))}, Base: base, Data: []byte(content)}
}

func pushed(t *testing.T, body string) []wsync.Pushed {
	t.Helper()
	var r wsync.CopyPushReply
	if err := json.Unmarshal([]byte(body), &r); err != nil || !r.OK {
		t.Fatalf("push reply: %s", body)
	}
	return r.Results
}

// quiesce holds the test's cleanup until AgentHandler's sync loop has
// written its first settings, so removing the data dir does not race it.
func quiesce(t *testing.T, s *Server) {
	t.Cleanup(func() {
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(wsync.SettingsPath(s.Store.DataDir())); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

func lane(t *testing.T, s *Server) AgentActivity {
	t.Helper()
	snap := s.activity.snapshot(time.Now())
	if len(snap.Agents) != 1 {
		t.Fatalf("lanes: %+v", snap.Agents)
	}
	return snap.Agents[0]
}

// The acceptance path of issue #67 on the host side: a copy pulls, its push
// is a write under the pstack gate, lands in the work tree and in the lane
// as a container write, and a file the host changed meanwhile comes back as
// a conflict instead of being overwritten.
func TestCopyPullPushUnderGate(t *testing.T) {
	s, ws, tok := pstackWS(t, true)
	quiesce(t, s)
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte("one"), 0o644)
	code, body, _ := agentCall(t, s, tok, "/v1/ws/pull?origin="+testCopy, "")
	var pr wsync.PullReply
	if json.Unmarshal([]byte(body), &pr); code != 200 || len(pr.Ops) != 1 || string(pr.Ops[0].Data) != "one" {
		t.Fatalf("pull before mode is a read and must pass: %d %s", code, body)
	}
	edit := pushBody(writeOp("a.txt", sha("one"), "two"))
	if code, body, _ := agentCall(t, s, tok, "/v1/ws/push", edit); code != 403 || !strings.Contains(body, "hxoa ckpt mode") {
		t.Fatalf("push before mode: %d %s", code, body)
	}
	agentCall(t, s, tok, "/v1/ckpt", `{"phase":"mode","decision":"feature"}`)
	agentCall(t, s, tok, "/v1/ckpt", `{"phase":"plan","decision":"计划","plan":{"issue":"#1","arch":"x","items":[{"id":"a","title":"写出 a 文件","how":"w","files":["a.txt"],"check":"cat"}]}}`)
	if code, body, _ := agentCall(t, s, tok, "/v1/ws/push", edit); code != 403 || !strings.Contains(body, "hxoa step") {
		t.Fatalf("push with no item started: %d %s", code, body)
	}
	agentCall(t, s, tok, "/v1/ckpt", `{"phase":"step","decision":"start","item":"a","status":"start"}`)
	code, body, _ = agentCall(t, s, tok, "/v1/ws/push", edit)
	if r := pushed(t, body); code != 200 || len(r) != 1 || r[0].Status != wsync.Applied {
		t.Fatalf("push in an item: %d %s", code, body)
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "a.txt")); string(b) != "two" {
		t.Fatalf("host file: %q", b)
	}
	x := lane(t, s)
	if r := x.Recent[0]; r.Op != "write" || r.Act != copyAct || r.Target != "a.txt" {
		t.Fatalf("lane should show the container write: %+v", x.Recent)
	}
	if len(x.Steps) != 1 || x.Steps[0].Stats == nil || x.Steps[0].Stats.N["write"] != 1 || x.Steps[0].Stats.Top["write"][0].V != "a.txt" {
		t.Fatalf("the write counts in the current step, inside its files: %+v", x.Steps)
	}
	code, body, _ = agentCall(t, s, tok, "/v1/ws/pull?origin="+testCopy+"&after="+strconv.FormatUint(pr.Next, 10), "")
	if json.Unmarshal([]byte(body), &pr); len(pr.Ops) != 0 {
		t.Fatalf("the copy's own push must not come back: %s", body)
	}
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte("host edit"), 0o644)
	_, body, _ = agentCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("a.txt", sha("two"), "three")))
	if r := pushed(t, body); r[0].Status != wsync.Conflict || r[0].Hash != sha("host edit") {
		t.Fatalf("stale base must conflict: %s", body)
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "a.txt")); string(b) != "host edit" {
		t.Fatalf("conflict overwrote the host: %q", b)
	}
}

func TestCopyPushScope(t *testing.T) {
	s, ws := scopeWS(t)
	quiesce(t, s)
	ro := scopedToken(t, s, ws, "ro", nil, true)
	if code, body, _ := agentCall(t, s, ro, "/v1/ws/push", pushBody(writeOp("x.txt", "", "x"))); code != 403 {
		t.Fatalf("read-only push: %d %s", code, body)
	}
	part := scopedToken(t, s, ws, "part", []string{"docs"}, false)
	_, body, _ := agentCall(t, s, part, "/v1/ws/push", pushBody(writeOp("docs/new.md", "", "a"), writeOp("src/b.go", "", "b"), writeOp("docs/link.txt", sha("needle secret\n"), "b")))
	got := map[string]wsync.Outcome{}
	for _, r := range pushed(t, body) {
		got[r.Path] = r.Status
	}
	if got["docs/new.md"] != wsync.Applied || got["src/b.go"] != wsync.Refused || got["docs/link.txt"] != wsync.Refused {
		t.Fatalf("paths scope per op: %v", got)
	}
	if _, err := os.Stat(filepath.Join(ws.Path, "src/b.go")); err == nil {
		t.Fatal("out-of-scope file written")
	}
}

func TestCopyRunReport(t *testing.T) {
	s, _, tok := pstackWS(t, false)
	quiesce(t, s)
	b, _ := json.Marshal(proto.CopyRunReq{Origin: testCopy, Cmd: "go test ./...", Code: 1, MS: 4200, Tail: "FAIL x"})
	if code, body, _ := agentCall(t, s, tok, "/v1/ws/run", string(b)); code != 200 {
		t.Fatalf("run: %d %s", code, body)
	}
	x := lane(t, s)
	r := x.Recent[0]
	if r.Op != "exec" || r.Act != copyAct || r.Target != "go test ./..." || r.Dur == nil || *r.Dur != 4200 || r.OK == nil || *r.OK {
		t.Fatalf("lane exec: %+v", r)
	}
	if len(x.Attention) != 1 || x.Attention[0].Kind != attnExecFailed {
		t.Fatalf("a failing container test is a failed command: %+v", x.Attention)
	}
	e := copyRunEvent(Event{TS: t0}, &proto.CopyRunReq{Cmd: "go test ./...", Code: 0, MS: 1000, Tail: "ok"})
	if e.Op != "run" || e.Act != "verify" || e.Via != copyAct || *e.Code != 0 || e.MS != 1000 || e.Tail != "ok" || !e.TS.Equal(t0.Add(-time.Second)) {
		t.Fatalf("event: %+v", e)
	}
}

// chanAlert hands each alert to the test; a full channel blocks, like a slow hook.
type chanAlert chan CopyAlert

func (c chanAlert) Alert(a CopyAlert) error { c <- a; return nil }

func recvAlert(t *testing.T, c chan CopyAlert) CopyAlert {
	t.Helper()
	select {
	case a := <-c:
		return a
	case <-time.After(2 * time.Second):
		t.Fatal("no alert")
	}
	return CopyAlert{}
}

func noAlert(t *testing.T, c chan CopyAlert) {
	t.Helper()
	select {
	case a := <-c:
		t.Fatalf("unexpected alert: %+v", a)
	case <-time.After(50 * time.Millisecond):
	}
}

func beatCopy(t *testing.T, s *Server, tok *Token, id, dir string, pending int) {
	t.Helper()
	b, _ := json.Marshal(proto.CopyBeat{Origin: id, Dir: dir, Pending: pending})
	if code, body, _ := agentCall(t, s, tok, "/v1/ws/beat", string(b)); code != 200 {
		t.Fatalf("beat: %d %s", code, body)
	}
}

func TestCopyWatchAlertsOncePerOutage(t *testing.T) {
	s, _, tok := pstackWS(t, false)
	quiesce(t, s)
	got := make(chan CopyAlert, 8)
	s.Alert = chanAlert(got)
	agentCall(t, s, tok, "/v1/hello", "")
	beatCopy(t, s, tok, testCopy, "/c/proj", 2)
	now := time.Now()
	s.copyTick(now.Add(20 * time.Second))
	noAlert(t, got)
	s.copyTick(now.Add(31 * time.Second))
	s.copyTick(now.Add(60 * time.Second))
	if a := recvAlert(t, got); a.Pending != 2 || a.Copy != testCopy || a.Label != "hark" {
		t.Fatalf("alert: %+v", a)
	}
	noAlert(t, got)
	if a := lane(t, s).Attention; len(a) != 1 || a[0].Kind != attnCopyOff {
		t.Fatalf("lane marked red: %+v", a)
	}
	_, _, notes := agentCall(t, s, tok, "/v1/hello", "")
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, "\n"), "2 个改动没推回") {
		t.Fatalf("next call's stderr: %v", notes)
	}
	beatCopy(t, s, tok, testCopy, "/c/proj", 0)
	if a := lane(t, s).Attention; len(a) != 0 {
		t.Fatalf("recovery clears the mark: %+v", a)
	}
	s.copyTick(time.Now().Add(time.Hour))
	noAlert(t, got)
	s.Alert = nil
	beatCopy(t, s, tok, testCopy, "/c/proj", 3)
	s.copyTick(time.Now().Add(time.Minute)) // no alerter configured: still marks, sends nothing
	if a := lane(t, s).Attention; len(a) != 1 {
		t.Fatalf("mark without an alerter: %+v", a)
	}
}

// Two copies on one lane are marked and cleared each on its own; a hook
// that hangs does not hold up the check; copies gone a day are forgotten.
func TestCopyWatchPerCopy(t *testing.T) {
	s, _, tok := pstackWS(t, false)
	quiesce(t, s)
	const other = "copy-abcdefabcdef"
	s.Alert = chanAlert(make(chan CopyAlert)) // nobody reads: every Alert hangs
	agentCall(t, s, tok, "/v1/hello", "")
	beatCopy(t, s, tok, testCopy, "/c/a", 1)
	beatCopy(t, s, tok, other, "/c/b", 1)
	done := make(chan struct{})
	go func() { s.copyTick(time.Now().Add(31 * time.Second)); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a hanging alert hook blocked the check")
	}
	a := lane(t, s).Attention
	if len(a) != 1 || !strings.Contains(a[0].Text, "/c/a") || !strings.Contains(a[0].Text, "/c/b") {
		t.Fatalf("both copies on the lane's mark: %+v", a)
	}
	beatCopy(t, s, tok, testCopy, "/c/a", 0)
	a = lane(t, s).Attention
	if len(a) != 1 || strings.Contains(a[0].Text, "/c/a") || !strings.Contains(a[0].Text, "/c/b") {
		t.Fatalf("one copy back keeps the other red: %+v", a)
	}
	s.copyTick(time.Now().Add(copyForget + time.Minute))
	if n := len(s.copyWatch.m); n != 0 {
		t.Fatalf("copies silent past copyForget stay in the table: %d", n)
	}
}

func renameOp(from, to, content string) wsync.WireOp {
	w := writeOp(to, sha(content), content)
	w.Kind, w.From = wsync.KindRename, from
	return w
}

// A directory symlink inside the token's paths must not carry a push out of
// them: the same check as hxoa write, on the name and on where it lands.
func TestCopyPushScopeDirLink(t *testing.T) {
	s, ws := scopeWS(t)
	quiesce(t, s)
	os.Symlink("../src", filepath.Join(ws.Path, "docs", "out"))
	part := scopedToken(t, s, ws, "part", []string{"docs"}, false)
	_, body, _ := agentCall(t, s, part, "/v1/ws/push", pushBody(
		writeOp("docs/out/pwn.go", "", "pwn"),
		writeOp("docs/out/x.go", sha("needle src\n"), "over"),
		renameOp("docs/out/x.go", "docs/stolen.go", "needle src\n"),
	))
	for _, r := range pushed(t, body) {
		if r.Status != wsync.Refused {
			t.Fatalf("push through docs/out must be refused: %s", body)
		}
	}
	if _, err := os.Stat(filepath.Join(ws.Path, "src/pwn.go")); err == nil {
		t.Fatal("wrote src/pwn.go through the link")
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "src/x.go")); string(b) != "needle src\n" {
		t.Fatalf("src/x.go changed through the link: %q", b)
	}
}

// A rename across the token's paths reaches a scoped copy as the half it may
// see: a delete of the old name, or the new file with its content.
func TestCopyPullScopeRename(t *testing.T) {
	s, ws := scopeWS(t)
	quiesce(t, s)
	part := scopedToken(t, s, ws, "part", []string{"docs"}, false)
	pullOps := func(after uint64) wsync.PullReply {
		_, body, _ := agentCall(t, s, part, "/v1/ws/pull?origin="+testCopy+"&after="+strconv.FormatUint(after, 10), "")
		var pr wsync.PullReply
		if err := json.Unmarshal([]byte(body), &pr); err != nil {
			t.Fatalf("pull: %s", body)
		}
		return pr
	}
	first := pullOps(0)
	os.Rename(filepath.Join(ws.Path, "docs/a.md"), filepath.Join(ws.Path, "src/a.md"))
	os.Rename(filepath.Join(ws.Path, "src/x.go"), filepath.Join(ws.Path, "docs/x.go"))
	got := map[string]wsync.WireOp{}
	for _, o := range pullOps(first.Next).Ops {
		if strings.HasPrefix(o.Path, "src/") || strings.HasPrefix(o.From, "src/") {
			t.Fatalf("a path outside the scope reached the copy: %+v", o.Op)
		}
		got[o.Path] = o
	}
	if o := got["docs/a.md"]; o.Kind != wsync.KindDelete {
		t.Fatalf("moved out of scope: the copy deletes it: %+v", got)
	}
	if o := got["docs/x.go"]; o.Kind != wsync.KindWrite || o.From != "" || string(o.Data) != "needle src\n" {
		t.Fatalf("moved into scope: the copy gets the file: %+v", got)
	}
}

// Copies of one workspace share a scan: a pull right after another copy's
// reuses its listing, and a copy that pulls again gets a fresh one.
func TestCopyPullSharesScan(t *testing.T) {
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	const other = "copy-abcdefabcdef"
	pull := func(origin string) []string {
		_, body, _ := agentCall(t, s, tok, "/v1/ws/pull?origin="+origin, "")
		var pr wsync.PullReply
		json.Unmarshal([]byte(body), &pr)
		var out []string
		for _, o := range pr.Ops {
			out = append(out, o.Path)
		}
		return out
	}
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte("a"), 0o644)
	pull(testCopy)
	os.WriteFile(filepath.Join(ws.Path, "b.txt"), []byte("b"), 0o644)
	if got := pull(other); strings.Contains(strings.Join(got, ","), "b.txt") {
		t.Fatalf("a second copy within the window reuses the first scan: %v", got)
	}
	if got := pull(testCopy); !strings.Contains(strings.Join(got, ","), "b.txt") {
		t.Fatalf("the same copy pulling again rescans: %v", got)
	}
}
