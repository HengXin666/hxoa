package cloudagent

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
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
	TurnQuiet, EmptyQuiet = 30*time.Millisecond, 60*time.Millisecond
	GetRetries = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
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

// A new session with a prompt opens with the prompt alone; the task follows
// as its own message (here once the prompt's turn ends) and is what the
// caller's id and reply stand for.
func TestNewSessionSendsPromptThenTask(t *testing.T) {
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
	if len(posts) != 2 || posts[0].Text != "INIT for Hark" || posts[1].Text != TaskLead+"\n\nhi" || posts[0].Account != "acc1" || posts[0].Session != out.Session || posts[1].Session != out.Session {
		t.Fatalf("%+v", posts)
	}
	if gotName != "Hark" || gotTitle != "T" || undone {
		t.Fatal(gotName, gotTitle, undone)
	}
	if out.Pending || out.Reply == nil || out.Reply.Text != "echo: hi" || out.TokenID != "t1" || strings.HasPrefix(out.MessageID, "task-") {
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

// ids lists a turn's message ids.
func ids(t turn) string {
	var out []string
	for _, e := range t.list {
		out = append(out, e.msg.ID)
	}
	return strings.Join(out, ",")
}

// Replies pair by order: an untracked user message in between does not block,
// and a reply an earlier tracked send claimed is not taken twice.
func TestMatchPairsByOrder(t *testing.T) {
	list := []entry{
		normalize(obj{"id": "a", "role": "user", "text": "1"}),
		normalize(obj{"id": "b", "role": "user", "text": "2"}),
		normalize(obj{"id": "c", "role": "bot", "text": "r"}),
	}
	if tr, ok, _ := match(list, "a", nil); !ok || ids(tr) != "c" {
		t.Fatal("untracked user message in between must not block", ids(tr), ok)
	}
	tracked := map[string]bool{"a": true, "b": true}
	if tr, ok, _ := match(list, "a", tracked); !ok || ids(tr) != "c" || !tr.closed {
		t.Fatal(ids(tr), ok)
	}
	if _, ok, after := match(list, "b", tracked); ok || !after {
		t.Fatal("c is a's; b waits with an unclaimed mark", ok, after)
	}
	if tr, ok, _ := match(list, "c", tracked); !ok || ids(tr) != "c" {
		t.Fatal("reply id itself")
	}
	list = append(list, normalize(obj{"id": "d", "role": "bot", "text": "r2"}))
	if tr, ok, _ := match(list, "b", tracked); !ok || ids(tr) != "d" {
		t.Fatal("b takes the next one", ids(tr), ok)
	}
}

// One send, several assistant messages: an empty placeholder first (Hark),
// then a short conclusion and a long report. The reply is all of them; the
// turn is done when a user message ends it, or when it has been quiet.
func TestTurnJoinsLaterMessages(t *testing.T) {
	tq, eq := TurnQuiet, EmptyQuiet
	TurnQuiet, EmptyQuiet = 20*time.Second, 2*time.Minute
	t.Cleanup(func() { TurnQuiet, EmptyQuiet = tq, eq })
	now := time.Now()
	at := func(e entry, ago time.Duration) entry { e.seen = now.Add(-ago); return e }
	list := []entry{
		at(normalize(obj{"id": "u", "role": "user", "text": "task"}), time.Minute),
		at(normalize(obj{"id": "r1", "role": "bot", "text": ""}), time.Minute),
	}
	st := turnState{now: now}
	if o := outcomeOf(list, "u", nil, st); !o.Pending {
		t.Fatalf("an empty placeholder alone is not a reply yet: %+v", o)
	}
	list = append(list, at(normalize(obj{"id": "r2", "role": "bot", "text": "结论: 修好了"}), time.Second))
	if o := outcomeOf(list, "u", nil, st); !o.Pending || o.Reply.Text != "结论: 修好了" {
		t.Fatalf("a reply seen a second ago may still grow: %+v", o.Reply)
	}
	list = append(list, at(normalize(obj{"id": "r3", "role": "bot", "text": "长报告"}), time.Second))
	list[3].seen = now.Add(-time.Minute)
	list[2].seen = now.Add(-time.Minute)
	if o := outcomeOf(list, "u", nil, turnState{now: now, busy: true}); !o.Pending {
		t.Fatal("BotArk says the agent is still at work")
	}
	o := outcomeOf(list, "u", nil, st)
	if o.Pending || o.Reply.Text != "结论: 修好了\n\n长报告" || o.Reply.ID != "r3" {
		t.Fatalf("quiet turn: %+v", o.Reply)
	}
	// Hark: the send's id is the placeholder's; a new user message closes the turn at once
	list = []entry{
		{msg: proto.CloudMessage{ID: "r1", Role: "user", Text: "task"}, local: true, seen: now},
		at(normalize(obj{"id": "r1", "role": "bot", "text": ""}), 0),
		at(normalize(obj{"id": "r2", "role": "bot", "text": "done"}), 0),
		at(normalize(obj{"id": "u2", "role": "user", "text": "next"}), 0),
	}
	if o := outcomeOf(list, "r1", map[string]bool{"r1": true}, st); o.Pending || o.Reply.Text != "done" {
		t.Fatalf("closed turn: %+v", o)
	}
}

// BotArk's Hark send answers with the reply's id and echoes the sent text as
// a user message under it; the reply keeps the stand-in before it.
func TestUpsertKeepsSendBeforeItsReply(t *testing.T) {
	var list []entry
	list = upsert(list, entry{msg: proto.CloudMessage{ID: "r1", Role: "user", Text: "task"}})
	list = upsert(list, entry{msg: proto.CloudMessage{ID: "r1", Role: "assistant"}, busy: true, delta: true})
	list = upsert(list, entry{msg: proto.CloudMessage{ID: "r1", Role: "user", Text: "task"}, local: true})
	list = upsert(list, entry{msg: proto.CloudMessage{ID: "r2", Role: "assistant", Text: "real"}})
	list = upsert(list, entry{msg: proto.CloudMessage{ID: "r1", Role: "user", Text: "task"}}) // a late echo
	if len(list) != 3 || list[0].msg.Role != "user" || !list[0].local || list[1].msg.Role != "assistant" || list[1].busy || list[2].msg.ID != "r2" {
		t.Fatalf("%+v", list)
	}
	if v := visible(list); len(v) != 3 || v[0].msg.ID != "" || v[0].msg.Role != "user" || v[1].msg.ID != "r1" {
		t.Fatalf("visible: %+v", v)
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
	if p := f.Sent(); len(p) != 2 || p[0].Text != "init" || p[1].Text != TaskLead+"\n\nhello" {
		t.Fatalf("new context must open a session with the init prompt, then the task: %+v", p)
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

// Cloudflare's plain "error code: 502" on creating a session: a clear error
// naming the account and the step, the POST never sent twice; a GET is
// tried again.
func TestGateway502(t *testing.T) {
	svc, f, _ := setup(t)
	f.Fail502 = map[string]bool{"acc1": true}
	_, err := svc.NewSession(context.Background(), proto.CloudNewReq{Agent: "hark1", Text: "hi"}, noInit, "A")
	if err == nil || err.Error() != "BotArk 给账号 acc1 建会话失败 (HTTP 502), 换个 Agent 或稍后再试" {
		t.Fatal(err)
	}
	if e, ok := err.(*Error); !ok || e.Status != 502 || e.Code != proto.CodeCloudAgent {
		t.Fatalf("%#v", err)
	}
	if n := f.Calls("POST projects"); n != 1 || len(f.Sent()) != 0 {
		t.Fatal("project creation retried or message sent", n)
	}
	// a GET through a flaky gateway: 502 twice, then the answer
	n := 0
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n++; n <= 2 {
			w.WriteHeader(502)
			w.Write([]byte("error code: 502"))
			return
		}
		f.ServeHTTP(w, r)
	}))
	defer flaky.Close()
	c := &Client{Base: flaky.URL, Token: tok}
	if _, err := c.Bots(context.Background()); err != nil || n != 3 {
		t.Fatal("GET retried twice", err, n)
	}
	n = -10
	if _, err := c.CreateProject(context.Background(), "acc1", ""); err == nil || n != -9 || !strings.Contains(err.Error(), "BotArk 前面的网关返回 HTTP 502 (error code: 502)") {
		t.Fatal("POST not retried", err, n)
	}
}

// BotArk's Hark: the send answers with the reply's id, an empty placeholder
// comes first (its last delta never does), then a conclusion and a report as
// their own messages. The reply is both texts; reconciling the new session
// against upstream finds no desync.
func TestHarkTurnFirstMessageOfNewSession(t *testing.T) {
	svc, f, _ := setup(t)
	f.Hark = true
	autostep(t, f)
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "修 bug", Wait: 5}, noInit, "A")
	if err != nil {
		t.Fatal(err)
	}
	want := "结论: 修 bug\n\n报告: 修 bug\n第二行\n第三行"
	if out.Pending || out.Reply == nil || out.Reply.Text != want {
		t.Fatalf("%+v %+v", out, out.Reply)
	}
	if p := f.Sent(); len(p) != 2 || p[0].Text != "init" || p[1].Text != TaskLead+"\n\n修 bug" {
		t.Fatalf("%+v", p)
	}
	g := svc.Store.Gateways()[0]
	h := svc.hubFor(g)
	k := out.Account + "/" + out.Session
	svc.reconcile(ctx, h, k)
	if d := health(svc).Desync; d != nil {
		t.Fatalf("false desync: %+v", d)
	}
	st := svc.Status(ctx, "A", "")
	if len(st.Items) != 1 || st.Items[0].State != "replied" || !strings.HasPrefix(st.Items[0].Reply, "结论: 修 bug") {
		t.Fatalf("%+v", st.Items)
	}
	// a second send in the same session matches its own turn, not the first one
	tg := Target{Gateway: g, Account: out.Account, Session: out.Session}
	out2, err := svc.Send(ctx, proto.CloudSendReq{Account: out.Account, Session: out.Session, Text: "再补测试", Wait: 5}, "A")
	if err != nil || out2.Pending || out2.Reply == nil || out2.Reply.Text != "结论: 再补测试\n\n报告: 再补测试\n第二行\n第三行" {
		t.Fatalf("%v %+v", err, out2.Reply)
	}
	if o, _ := svc.Reply(ctx, tg, out.MessageID); o.Pending || o.Reply.Text != want {
		t.Fatalf("first turn after the second: %+v", o.Reply)
	}
	svc.reconcile(ctx, h, k)
	if d := health(svc).Desync; d != nil {
		t.Fatalf("false desync after two turns: %+v", d)
	}
	msgs, _ := svc.Messages(ctx, tg, 50)
	var roles []string
	for _, m := range msgs {
		roles = append(roles, m.Role)
	}
	if strings.Join(roles, ",") != "user,assistant,assistant,assistant,user,assistant,assistant,assistant,user,assistant,assistant,assistant" {
		t.Fatalf("log: %v", roles)
	}
}

// Nothing ends a turn but quiet: a conclusion alone is not settled while more may come.
func TestReplyWaitsForLaterMessages(t *testing.T) {
	svc, f, _ := setup(t)
	f.Hark = true
	ctx := context.Background()
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "x"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	tg, _ := svc.Session(ctx, "", out.Account, out.Session)
	for i := 0; i < 3; i++ { // placeholder, its silent end, the conclusion
		f.Step()
	}
	eventually(t, "conclusion", func() bool {
		o, _ := svc.Reply(ctx, tg, out.MessageID)
		return o.Reply != nil && o.Reply.Text == "结论: x"
	})
	if o, _ := svc.Reply(ctx, tg, out.MessageID); !o.Pending {
		t.Fatal("settled on the conclusion while BotArk reports the agent busy")
	}
	f.Step()
	eventually(t, "report", func() bool {
		o, _ := svc.Reply(ctx, tg, out.MessageID)
		return !o.Pending && o.Reply.Text == "结论: x\n\n报告: x\n第二行\n第三行"
	})
}
