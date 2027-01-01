package cloudagent

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent/botarkfake"
	"github.com/HengXin666/hxoa/internal/proto"
)

func TestMain(m *testing.M) {
	PollEvery = 5 * time.Millisecond
	ConnectWait = 2 * time.Second
	StreamDead = time.Second
	BackoffMin, BackoffMax = 10*time.Millisecond, 50*time.Millisecond
	TickEvery = 20 * time.Millisecond
	ReconcileEvery, ExpectQuiet = time.Hour, time.Hour
	DesyncGrace, PollDown = 30*time.Millisecond, 50*time.Millisecond
	PushRetry = 10 * time.Millisecond
	os.Exit(m.Run())
}

// autostep moves the fake's replies along until the test ends.
func autostep(t *testing.T, f *botarkfake.Fake) {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
				f.Step()
			}
		}
	}()
}

// eventually polls cond for up to 3s.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("timed out waiting for", what)
}

const tok = "bak_good"

func setup(t *testing.T) (*Service, *botarkfake.Fake, string) {
	t.Helper()
	f := botarkfake.New(tok)
	f.PingEvery = 100 * time.Millisecond
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	svc, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddGateway(context.Background(), "botark", srv.URL+"/", tok); err != nil {
		t.Fatal(err)
	}
	svc.Store.SetEnabled(true)
	t.Cleanup(svc.Close)
	return svc, f, dir
}

func TestGatewayAddProbesAndHidesToken(t *testing.T) {
	svc, _, dir := setup(t)
	g := svc.Store.Gateways()[0]
	if _, err := svc.AddGateway(context.Background(), "x", g.Base, tok); err == nil || err.(*Error).Status != 409 || !strings.Contains(err.Error(), g.ID) {
		t.Fatalf("second gateway to the same BotArk: %v", err)
	}
	other := httptest.NewServer(botarkfake.New(tok))
	defer other.Close()
	if _, err := svc.AddGateway(context.Background(), "x", other.URL, "bak_bad"); err == nil || !strings.Contains(err.Error(), "API 密钥") {
		t.Fatalf("bad token accepted: %v", err)
	}
	if _, err := svc.AddGateway(context.Background(), "x", "ftp://h", tok); err == nil {
		t.Fatal("ftp base accepted")
	}
	for _, b := range []string{"http://u:p@h", "http://h/?a=1", "http://h/#x"} {
		if _, err := NormBase(b); err == nil {
			t.Fatal("accepted", b)
		}
	}
	if b, _ := NormBase("https://h:8/pre/"); b != "https://h:8/pre" {
		t.Fatal(b)
	}
	views, _ := json.Marshal(svc.PanelStatus(context.Background(), true))
	if strings.Contains(string(views), tok) || !strings.Contains(string(views), `"version":"9.9.9"`) {
		t.Fatal(string(views))
	}
	st, _ := os.Stat(filepath.Join(dir, ConfigFile))
	if st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	if len(svc.Store.Gateways()) != 1 {
		t.Fatal("failed probe saved a gateway")
	}
}

func TestLookupErrorsSayWhatToDo(t *testing.T) {
	svc, _, _ := setup(t)
	g := svc.Store.Gateways()[0]
	svc.Store.Add(Gateway{Name: "b2", Base: g.Base, Token: tok})
	if _, err := svc.Send(context.Background(), proto.CloudSendReq{Agent: "hark1", Text: "x"}, ""); err == nil || !strings.Contains(err.Error(), "-g") {
		t.Fatal("hark1 is on both gateways", err)
	}
	_, err := svc.NewSession(context.Background(), proto.CloudNewReq{Gateway: g.ID, Agent: "nope"}, nil, "")
	if err == nil || !strings.Contains(err.Error(), "hark1") {
		t.Fatal(err)
	}
}

func TestNewSessionSendsInitJoinedWithText(t *testing.T) {
	svc, f, _ := setup(t)
	autostep(t, f)
	var gotName, gotTitle string
	undone := false
	mk := func(name, title string) (InitPrompt, error) {
		gotName, gotTitle = name, title
		return InitPrompt{Text: "INIT for " + name, TokenID: "t1", Undo: func() { undone = true }}, nil
	}
	out, err := svc.NewSession(context.Background(), proto.CloudNewReq{Agent: "hark1", Title: "T", Text: "hi", Wait: 5}, mk, "A")
	if err != nil {
		t.Fatal(err)
	}
	posts := f.Sent()
	if len(posts) != 1 || posts[0].Text != "INIT for Hark\n\n---\n\nhi" || posts[0].Account != "acc1" || posts[0].Session != out.Session {
		t.Fatalf("%+v", posts)
	}
	if gotName != "Hark" || gotTitle != "T" || undone {
		t.Fatal(gotName, gotTitle, undone)
	}
	if out.Pending || out.Reply == nil || out.Reply.Text != "echo: hi" || out.TokenID != "t1" {
		t.Fatalf("%+v", out)
	}
	no := false
	if _, err := svc.NewSession(context.Background(), proto.CloudNewReq{Agent: "hark1", Init: &no, Workspace: "."}, mk, ""); err == nil {
		t.Fatal("workspace without init accepted")
	}
}

func TestSendWaitMatchesByMessageID(t *testing.T) {
	svc, f, _ := setup(t)
	autostep(t, f)
	// an older turn whose reply is still running must not count
	f.Seed("acc1", "s0",
		map[string]any{"id": "old", "role": "user", "text": "earlier"},
		map[string]any{"id": "oldr", "role": "bot", "text": "half", "jobStatus": "running"})
	out, err := svc.Send(context.Background(), proto.CloudSendReq{Agent: "hark1", Text: "ping", Wait: 5}, "")
	if err != nil {
		t.Fatal(err)
	}
	if out.Account != "acc1" || out.Session != "s0" || out.MessageID == "" {
		t.Fatalf("%+v", out)
	}
	if out.Pending || out.Reply == nil || out.Reply.Text != "echo: ping" || out.Reply.ID == "oldr" || out.Reply.Role != "assistant" {
		t.Fatalf("%+v", out.Reply)
	}
	tg, _ := svc.Session(context.Background(), "", "acc1", "s0")
	o, _ := svc.Reply(context.Background(), tg, "old")
	if !o.Pending || o.Reply == nil || o.Reply.ID != "oldr" {
		t.Fatalf("old turn: %+v", o)
	}
}

func TestPendingWhileToolsRun(t *testing.T) {
	svc, f, _ := setup(t)
	out, err := svc.Send(context.Background(), proto.CloudSendReq{Account: "acc1", Session: "s9", Text: "x"}, "")
	if err != nil || !out.Pending || out.Reply != nil {
		t.Fatalf("%+v %v", out, err)
	}
	tg, _ := svc.Session(context.Background(), "", "acc1", "s9")
	o, _ := svc.Reply(context.Background(), tg, out.MessageID)
	if !o.Pending || o.Reply != nil {
		t.Fatalf("%+v", o)
	}
	f.Step()
	eventually(t, "running tool", func() bool {
		o, _ = svc.Reply(context.Background(), tg, out.MessageID)
		return o.Reply != nil && len(o.Reply.Tools) == 1 && o.Reply.Tools[0].Status == "running" && o.Pending
	})
	f.Step()
	eventually(t, "done", func() bool {
		o, _ = svc.Reply(context.Background(), tg, out.MessageID)
		return !o.Pending && o.Reply.Tools[0].Status == "done" && o.Reply.Tools[0].Summary == "1 hit" && o.Reply.Text == "echo: x"
	})
}

// Replies pair by order: an untracked user message in between does not block,
// and a reply an earlier tracked send claimed is not taken twice.
func TestMatchPairsByOrder(t *testing.T) {
	list := []entry{
		normalize(obj{"id": "a", "role": "user", "text": "1"}),
		normalize(obj{"id": "b", "role": "user", "text": "2"}),
		normalize(obj{"id": "c", "role": "bot", "text": "r"}),
	}
	if e, ok, _ := match(list, "a", nil); !ok || e.msg.ID != "c" {
		t.Fatal("untracked user message in between must not block", e, ok)
	}
	tracked := map[string]bool{"a": true, "b": true}
	if e, ok, _ := match(list, "a", tracked); !ok || e.msg.ID != "c" {
		t.Fatal(e, ok)
	}
	if _, ok, after := match(list, "b", tracked); ok || !after {
		t.Fatal("c is a's; b waits with an unclaimed mark", ok, after)
	}
	if e, ok, _ := match(list, "c", tracked); !ok || e.msg.ID != "c" {
		t.Fatal("reply id itself")
	}
	list = append(list, normalize(obj{"id": "d", "role": "bot", "text": "r2"}))
	if e, ok, _ := match(list, "b", tracked); !ok || e.msg.ID != "d" {
		t.Fatal("b takes the next one", e, ok)
	}
}

func rpc(t *testing.T, a *A2A, method string, params any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	w := httptest.NewRecorder()
	a.Serve(w, httptest.NewRequest("POST", "/a2a/g/hark1", strings.NewReader(string(b))), Call{Agent: "hark1", Init: anyInit})
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(w.Body.String())
	}
	return out
}

func noInit(name, title string) (InitPrompt, error) { return InitPrompt{Text: "init"}, nil }

func anyInit(proto.WorkspaceSel) InitFunc { return noInit }

func msg(text, ctx string) map[string]any {
	m := map[string]any{"kind": "message", "role": "user", "messageId": "u1", "parts": []any{map[string]any{"kind": "text", "text": text}}}
	if ctx != "" {
		m["contextId"] = ctx
	}
	return m
}

func errCodeOf(out map[string]any) float64 {
	e, _ := out["error"].(map[string]any)
	c, _ := e["code"].(float64)
	return c
}

func TestA2ASendBlocking(t *testing.T) {
	svc, f, _ := setup(t)
	autostep(t, f)
	a := &A2A{Svc: svc}
	out := rpc(t, a, "message/send", map[string]any{"message": msg("hello", ""), "configuration": map[string]any{"blocking": true}})
	res, _ := out["result"].(map[string]any)
	st, _ := res["status"].(map[string]any)
	arts, _ := res["artifacts"].([]any)
	if res["kind"] != "task" || st["state"] != "completed" || len(arts) != 1 {
		t.Fatalf("%v", out)
	}
	parts := arts[0].(map[string]any)["parts"].([]any)
	if parts[0].(map[string]any)["text"] != "echo: hello" {
		t.Fatal(parts)
	}
	if p := f.Sent(); len(p) != 1 || p[0].Text != "init\n\n---\n\nhello" {
		t.Fatalf("new context must open a session with the init prompt: %+v", p)
	}
	ctxID := res["contextId"].(string)
	out = rpc(t, a, "message/send", map[string]any{"message": msg("again", ctxID)})
	res = out["result"].(map[string]any)
	if res["contextId"] != ctxID || res["status"].(map[string]any)["state"] != "working" {
		t.Fatalf("%v", out)
	}
	got := rpc(t, a, "tasks/get", map[string]any{"id": res["id"]})
	if got["result"] == nil {
		t.Fatal(got)
	}
	if c := errCodeOf(rpc(t, a, "tasks/get", map[string]any{"id": "nope"})); c != -32001 {
		t.Fatal(c)
	}
	if c := errCodeOf(rpc(t, a, "tasks/cancel", map[string]any{"id": res["id"]})); c != -32002 {
		t.Fatal("cancel without stop", c)
	}
	if c := errCodeOf(rpc(t, a, "nope/nope", nil)); c != -32601 {
		t.Fatal(c)
	}
	if c := errCodeOf(rpc(t, a, "message/send", map[string]any{"message": msg("", "")})); c != -32602 {
		t.Fatal(c)
	}
}

func TestA2ACancelWithStop(t *testing.T) {
	svc, f, _ := setup(t)
	f.HasStop = true
	a := &A2A{Svc: svc}
	res := rpc(t, a, "message/send", map[string]any{"message": msg("x", "s0")})["result"].(map[string]any)
	out := rpc(t, a, "tasks/cancel", map[string]any{"id": res["id"]})
	if out["result"].(map[string]any)["status"].(map[string]any)["state"] != "canceled" || len(f.Stops) != 1 {
		t.Fatal(out)
	}
}

func TestA2AStream(t *testing.T) {
	svc, f, _ := setup(t)
	autostep(t, f)
	a := &A2A{Svc: svc}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "message/stream", "params": map[string]any{"message": msg("yo", "s0")}})
	w := httptest.NewRecorder()
	a.Serve(w, httptest.NewRequest("POST", "/a2a/g/hark1", strings.NewReader(string(b))), Call{Agent: "hark1", Init: anyInit})
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatal(ct)
	}
	var kinds []string
	var last map[string]any
	sc := bufio.NewScanner(strings.NewReader(w.Body.String()))
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev map[string]any
		json.Unmarshal([]byte(line), &ev)
		last = ev["result"].(map[string]any)
		kinds = append(kinds, last["kind"].(string))
	}
	if len(kinds) < 3 || kinds[0] != "task" || kinds[len(kinds)-2] != "artifact-update" || kinds[len(kinds)-1] != "status-update" {
		t.Fatal(kinds, w.Body.String())
	}
	if last["final"] != true || last["status"].(map[string]any)["state"] != "completed" {
		t.Fatal(last)
	}
}
