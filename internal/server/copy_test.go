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

type fakeAlert struct{ got []CopyAlert }

func (f *fakeAlert) Alert(a CopyAlert) error { f.got = append(f.got, a); return nil }

func TestCopyWatchAlertsOncePerOutage(t *testing.T) {
	s, _, tok := pstackWS(t, false)
	quiesce(t, s)
	f := &fakeAlert{}
	s.Alert = f
	agentCall(t, s, tok, "/v1/hello", "")
	beat := func(pending int, watch bool) {
		b, _ := json.Marshal(proto.CopyBeat{Origin: testCopy, Dir: "/c/proj", Pending: pending, Watch: watch})
		if code, body, _ := agentCall(t, s, tok, "/v1/ws/beat", string(b)); code != 200 {
			t.Fatalf("beat: %d %s", code, body)
		}
	}
	beat(0, false)
	if len(s.copyWatch.m) != 0 {
		t.Fatal("a beat outside watch must not put the copy under watch")
	}
	beat(2, true)
	now := time.Now()
	s.copyTick(now.Add(20 * time.Second))
	if len(f.got) != 0 {
		t.Fatal("alerted before the timeout")
	}
	s.copyTick(now.Add(31 * time.Second))
	s.copyTick(now.Add(60 * time.Second))
	if len(f.got) != 1 || f.got[0].Pending != 2 || f.got[0].Copy != testCopy || f.got[0].Label != "hark" {
		t.Fatalf("one alert per outage: %+v", f.got)
	}
	if a := lane(t, s).Attention; len(a) != 1 || a[0].Kind != attnCopyOff {
		t.Fatalf("lane marked red: %+v", a)
	}
	_, _, notes := agentCall(t, s, tok, "/v1/hello", "")
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, "\n"), "2 个改动没推回") {
		t.Fatalf("next call's stderr: %v", notes)
	}
	beat(0, true)
	if a := lane(t, s).Attention; len(a) != 0 {
		t.Fatalf("recovery clears the mark: %+v", a)
	}
	s.copyTick(time.Now().Add(time.Hour))
	if len(f.got) != 1 {
		t.Fatalf("recovery and a quiet copy with nothing unpushed send nothing: %+v", f.got)
	}
	s.Alert = nil
	beat(3, true)
	s.copyTick(time.Now().Add(time.Minute)) // no alerter configured: still marks, sends nothing
	if a := lane(t, s).Attention; len(a) != 1 {
		t.Fatalf("mark without an alerter: %+v", a)
	}
}
