package cloudagent

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/cloudagent/botarkfake"
	"github.com/HengXin666/hxoa/internal/proto"
)

func rpcAs(t *testing.T, a *A2A, c Call, method string, params any) (map[string]any, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	w := httptest.NewRecorder()
	c.Init = anyInit
	a.Serve(w, httptest.NewRequest("POST", "/a2a/g/x", strings.NewReader(string(b))), c)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return out, w.Body.String()
}

// Tasks answer only the token that made them, at the endpoint they were made on.
func TestA2ATasksBelongToTokenAndEndpoint(t *testing.T) {
	svc, f, _ := setup(t)
	f.TwoGroups()
	a := &A2A{Svc: svc}
	mine := Call{Agent: "hark1", Tok: "A"}
	out, _ := rpcAs(t, a, mine, "message/send", map[string]any{"message": msg("x", "s0")})
	id := out["result"].(map[string]any)["id"]
	if o, _ := rpcAs(t, a, mine, "tasks/get", map[string]any{"id": id}); o["result"] == nil {
		t.Fatal(o)
	}
	other := Call{Agent: "hark1", Tok: "B"}
	wrongAgent := Call{Agent: "dot1", Tok: "A"}
	for _, c := range []Call{other, wrongAgent} {
		for _, m := range []string{"tasks/get", "tasks/cancel", "tasks/pushNotificationConfig/get"} {
			if o, _ := rpcAs(t, a, c, m, map[string]any{"id": id}); errCodeOf(o) != -32001 {
				t.Fatal(c, m, o)
			}
		}
		if o, _ := rpcAs(t, a, c, "tasks/pushNotificationConfig/set", map[string]any{"taskId": id, "pushNotificationConfig": map[string]any{"url": "http://127.0.0.1:1/x"}}); errCodeOf(o) != -32001 {
			t.Fatal(c, o)
		}
		if _, body := rpcAs(t, a, c, "tasks/resubscribe", map[string]any{"id": id}); !strings.Contains(body, "-32001") {
			t.Fatal(c, body)
		}
	}
}

// A working task says what its tools are doing.
func TestA2AWorkingCarriesProgress(t *testing.T) {
	tk := task{id: "m1", state: TaskWorking, reply: &proto.CloudMessage{ID: "r1", Tools: []proto.CloudTool{{Name: "search", Status: "running"}}}, note: "▶p1 读代码"}
	m := tk.status().Message
	if m == nil || !strings.Contains(m.Parts[0].Text, "进度: 工具 search 进行中; ▶p1 读代码") {
		t.Fatal(m)
	}
	tk.state = TaskCompleted
	if m := tk.status().Message; m != nil && strings.Contains(m.Parts[0].Text, "进度") {
		t.Fatal(m)
	}
}

// reply reads are scoped to the sender and to the session the message is in.
func TestCheckReplyScope(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	f.Seed("acc1", "s0", obj{"id": "old", "role": "user", "text": "hi"})
	out, err := svc.Send(ctx, proto.CloudSendReq{Account: "acc1", Session: "s0", Text: "x"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	right, _ := svc.Session(ctx, "", "acc1", "s0")
	wrong, _ := svc.Session(ctx, "", "acc1", "s9")
	if err := svc.CheckReply(ctx, "A", right, out.MessageID); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckReply(ctx, "B", right, out.MessageID); err == nil || err.(*Error).Status != 404 {
		t.Fatal("another token's message", err)
	}
	if err := svc.CheckReply(ctx, "A", wrong, out.MessageID); err == nil || !strings.Contains(err.Error(), "acc1/s0") {
		t.Fatal(err)
	}
	eventually(t, "fresh cache", func() bool { _, fresh := svc.hubFor(right.Gateway).cached(right.key()); return fresh })
	if err := svc.CheckReply(ctx, "B", right, "nope"); err == nil || !strings.Contains(err.Error(), "里没有") {
		t.Fatal(err)
	}
	if err := svc.CheckReply(ctx, "B", right, "old"); err != nil {
		t.Fatal("untracked messages stay readable", err)
	}
}

func TestRedact(t *testing.T) {
	in := "hxoa --base https://h --login hx_0123456789abcdef0123456789abcdef\nsecret hx_deadbeefdeadbeef ok hx_ short"
	got := Redact(in)
	if strings.Contains(got, "0123456789") || strings.Contains(got, "deadbeef") || !strings.Contains(got, "--login ***") || !strings.Contains(got, "hx_ short") {
		t.Fatal(got)
	}
	e := normalize(obj{"id": "a", "role": "user", "text": in})
	if strings.Contains(e.msg.Text, "deadbeef") {
		t.Fatal(e.msg.Text)
	}
}

// Without -g an agent is found on whichever gateway has it, by name in any case.
func TestAgentsAcrossGateways(t *testing.T) {
	svc, _, _ := setup(t)
	f2 := botarkfake.New(tok)
	f2.Bots = []obj{{"id": "dot9", "name": "Dot", "platformId": "dot", "activeAccountId": "acc9", "activeSessionId": "d0"}}
	f2.Accounts = map[string]obj{"acc9": {"id": "acc9", "status": "online"}}
	srv := httptest.NewServer(f2)
	defer srv.Close()
	ctx := context.Background()
	if _, err := svc.AddGateway(ctx, "b2", srv.URL, tok); err != nil {
		t.Fatal(err)
	}
	list, err := svc.Agents(ctx, "")
	if err != nil || len(list) != 2 || list[0].GatewayName != "botark" || list[1].GatewayName != "b2" {
		t.Fatal(list, err)
	}
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "dot", Text: "hi"}, "A")
	if err != nil || out.Account != "acc9" || len(f2.Sent()) != 1 {
		t.Fatal(out, err)
	}
	if s, err := svc.Sessions(ctx, "", "Dot"); err != nil || len(s) == 0 {
		t.Fatal("sessions by agent name", s, err)
	}
	_, err = svc.Send(ctx, proto.CloudSendReq{Gateway: "b2", Agent: "nope", Text: "hi"}, "A")
	if err == nil || !strings.Contains(err.Error(), TargetHint) || strings.Contains(err.Error(), "Bot 不存在") {
		t.Fatal(err)
	}
	if _, err := svc.Send(ctx, proto.CloudSendReq{Agent: "nope", Text: "hi"}, "A"); err == nil || !strings.Contains(err.Error(), TargetHint) {
		t.Fatal(err)
	}
}

// A session new made shows as the agent's current one until BotArk reports another.
func TestNewSessionShowsInAgents(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Title: "t"}, noInit, "A")
	if err != nil {
		t.Fatal(err)
	}
	list, _ := svc.Agents(ctx, "")
	if list[0].Session != out.Session || !list[0].SessionNew || list[0].SessionTitle != "t" {
		t.Fatal(list[0])
	}
	f.Bots[0]["activeSessionId"] = "s77"
	f.TwoGroups() // announces the snapshot
	eventually(t, "BotArk's own view", func() bool {
		list, _ = svc.Agents(ctx, "")
		return list[0].Session == "s77" && !list[0].SessionNew
	})
}

// Two sends, one reply: the first takes it, the second shows an unclaimed mark.
func TestUnmatchedStatus(t *testing.T) {
	svc, f, _ := setup(t)
	f.Reply = func(text string) []obj {
		if text == "second" {
			return nil
		}
		return []obj{{"role": "assistant", "text": "r"}}
	}
	ctx := context.Background()
	a, _ := svc.Send(ctx, proto.CloudSendReq{Account: "acc1", Session: "s0", Text: "first"}, "A")
	b, _ := svc.Send(ctx, proto.CloudSendReq{Account: "acc1", Session: "s0", Text: "second"}, "A")
	f.Step()
	eventually(t, "first replied", func() bool {
		st := svc.Status(context.Background(), "A", a.MessageID)
		return len(st.Items) == 1 && st.Items[0].State == "replied"
	})
	st := svc.Status(context.Background(), "A", b.MessageID)
	if len(st.Items) != 1 || st.Items[0].State != "pending" || !st.Items[0].Unmatched {
		t.Fatal(st.Items)
	}
}
