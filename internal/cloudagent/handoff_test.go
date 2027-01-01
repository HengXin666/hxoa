package cloudagent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent/botarkfake"
	"github.com/HengXin666/hxoa/internal/proto"
)

func tokInit(id string) InitFunc {
	return func(name, title string) (InitPrompt, error) {
		return InitPrompt{Text: "CONNECT " + id, TokenID: id}, nil
	}
}

func postsOf(f *botarkfake.Fake) []string {
	var out []string
	for _, p := range f.Sent() {
		out = append(out, p.Text)
	}
	return out
}

// The first call with the minted token sends the task, once, however many
// calls race; the stand-in id then names the task and its reply.
func TestTaskGoesOutOnConnectOnce(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "fix it"}, tokInit("tokC"), "A")
	if err != nil {
		t.Fatal(err)
	}
	if !out.Pending || out.Connecting == 0 || !strings.HasPrefix(out.MessageID, "task-") {
		t.Fatalf("%+v", out)
	}
	if p := postsOf(f); len(p) != 1 || p[0] != "CONNECT tokC" {
		t.Fatalf("the prompt goes alone: %q", p)
	}
	st := svc.Status(ctx, "A", "")
	if len(st.Items) != 1 || st.Items[0].MessageID != out.MessageID || st.Items[0].Connecting == 0 || st.Items[0].State != "pending" {
		t.Fatalf("%+v", st.Items)
	}
	tg, _ := svc.Session(ctx, "", out.Account, out.Session)
	if o, _ := svc.Reply(ctx, tg, out.MessageID); !o.Pending || o.Connecting == 0 || o.Reply != nil {
		t.Fatalf("%+v", o)
	}
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 1 {
		t.Fatal("task sent before the agent connected")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); svc.Connected("tokC") }()
	}
	wg.Wait()
	eventually(t, "task", func() bool { return len(f.Sent()) == 2 })
	if p := postsOf(f); p[1] != TaskLead+"\n\nfix it" {
		t.Fatalf("%q", p)
	}
	eventually(t, "item follows the task", func() bool { return svc.Status(ctx, "A", "").Items[0].Connecting == 0 })
	svc.Connected("tokC")
	time.Sleep(100 * time.Millisecond)
	if n := len(f.Sent()); n != 2 {
		t.Fatal("task sent twice:", n)
	}
	done := make(chan proto.CloudWaited)
	go func() { w, _ := svc.WaitItems(ctx, "A", []string{out.MessageID}, 3*time.Second); done <- w }()
	f.Step()
	f.Step()
	w := <-done
	if !w.Done || len(w.Items) != 1 || w.Items[0].Reply != "echo: fix it" || strings.HasPrefix(w.Items[0].MessageID, "task-") {
		t.Fatalf("%+v", w)
	}
	o, _ := svc.Reply(ctx, tg, out.MessageID)
	if o.Pending || o.Reply.Text != "echo: fix it" || o.MessageID != w.Items[0].MessageID {
		t.Fatalf("%+v", o)
	}
	if err := svc.CheckReply(ctx, "A", tg, out.MessageID); err != nil {
		t.Fatal(err)
	}
	if len(svc.Status(ctx, "A", out.MessageID).Items) != 1 {
		t.Fatal("status by stand-in")
	}
}

// The prompt's turn ends and the token was never used: the task goes out
// right after, and the reply returned is the task's, not the prompt's.
func TestTaskGoesOutWhenPromptTurnEnds(t *testing.T) {
	svc, f, _ := setup(t)
	autostep(t, f)
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "do X", Wait: 5}, tokInit("tokD"), "A")
	if err != nil {
		t.Fatal(err)
	}
	if p := postsOf(f); len(p) != 2 || p[1] != TaskLead+"\n\ndo X" {
		t.Fatalf("%q", p)
	}
	if out.Pending || out.Reply == nil || out.Reply.Text != "echo: do X" || strings.HasPrefix(out.MessageID, "task-") {
		t.Fatalf("%+v %+v", out, out.Reply)
	}
	svc.pend.mu.Lock()
	why := svc.pend.items[0].Due
	svc.pend.mu.Unlock()
	if why != "init-done" {
		t.Fatal(why)
	}
	tg, _ := svc.Session(ctx, "", out.Account, out.Session)
	msgs, _ := svc.Messages(ctx, tg, 50)
	if len(msgs) != 4 || msgs[1].Text != "echo: CONNECT tokD" {
		t.Fatalf("the prompt's reply stays in the log: %+v", msgs)
	}
}

// Neither a connect nor the end of the prompt's turn: the task goes out after HandoffAfter.
func TestTaskGoesOutAfterTimeout(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "late"}, tokInit("tokE"), "A")
	if err != nil {
		t.Fatal(err)
	}
	f.Step() // the prompt's turn runs a tool and never ends
	base := time.Now()
	defer func() { Now = time.Now }()
	Now = func() time.Time { return base.Add(HandoffAfter - time.Minute) }
	svc.tick(Now())
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 1 {
		t.Fatal("task sent before the timeout")
	}
	Now = func() time.Time { return base.Add(HandoffAfter + time.Second) }
	svc.tick(Now())
	eventually(t, "task", func() bool { return len(f.Sent()) == 2 })
	svc.tick(Now())
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 2 {
		t.Fatal("sent twice")
	}
	st := svc.Status(ctx, "A", out.MessageID)
	if len(st.Items) != 1 || st.Items[0].Connecting != 0 {
		t.Fatalf("%+v", st.Items)
	}
}

// editPend rewrites the first item of the pending file.
func editPend(t *testing.T, dir string, fn func(map[string]any)) {
	t.Helper()
	p := filepath.Join(dir, PendingFile)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	json.Unmarshal(b, &f)
	fn(f["items"].([]any)[0].(map[string]any))
	b, _ = json.Marshal(f)
	os.WriteFile(p, b, 0o600)
}

// A restart keeps a waiting task and its token's link; a post cut short by
// one is checked upstream, so the task is neither lost nor sent twice.
func TestHandoffSurvivesRestart(t *testing.T) {
	svc, f, dir := setup(t)
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "keep"}, tokInit("tokF"), "A")
	if err != nil {
		t.Fatal(err)
	}
	svc.Close()
	// cut short before the post: due and sending, nothing upstream
	editPend(t, dir, func(it map[string]any) { it["due"], it["sending"] = "connected", true })
	svc2, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "task after restart", func() bool { return len(f.Sent()) == 2 })
	eventually(t, "followed", func() bool { return svc2.Status(ctx, "A", out.MessageID).Items[0].Connecting == 0 })
	real := svc2.Status(ctx, "A", out.MessageID).Items[0].MessageID
	svc2.Close()
	// cut short after the post: the task is upstream, the file still says sending
	editPend(t, dir, func(it map[string]any) {
		it["message_id"], it["alias"], it["connecting"], it["sending"] = out.MessageID, "", float64(time.Now().UnixMilli()), true
	})
	svc3, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc3.Close()
	eventually(t, "adopted", func() bool {
		st := svc3.Status(ctx, "A", out.MessageID)
		return len(st.Items) == 1 && st.Items[0].Connecting == 0 && st.Items[0].MessageID == real
	})
	svc3.Connected("tokF")
	time.Sleep(100 * time.Millisecond)
	if n := len(f.Sent()); n != 2 {
		t.Fatal("task sent again after a restart:", n)
	}
	// the link survives too: a fresh session's connect after a restart still counts
	out2, _ := svc3.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "two"}, tokInit("tokG"), "A")
	svc3.Close()
	svc4, _ := New(dir)
	defer svc4.Close()
	svc4.Connected("tokG")
	eventually(t, "connect after restart", func() bool { return len(f.Sent()) == 4 })
	if p := postsOf(f); p[3] != TaskLead+"\n\ntwo" {
		t.Fatalf("%q", p)
	}
	_ = out2
}

// An A2A task of a new context stands for the task message: it completes
// with the task's reply, not the prompt's.
func TestA2ATaskIsTheTaskMessage(t *testing.T) {
	svc, f, _ := setup(t)
	a := &A2A{Svc: svc}
	res := rpc(t, a, "message/send", map[string]any{"message": msg("build it", "")})["result"].(map[string]any)
	if res["status"].(map[string]any)["state"] != "working" || len(f.Sent()) != 1 {
		t.Fatalf("%v %+v", res, f.Sent())
	}
	autostep(t, f)
	eventually(t, "task", func() bool { return len(f.Sent()) == 2 })
	eventually(t, "completed", func() bool {
		got := rpc(t, a, "tasks/get", map[string]any{"id": res["id"]})["result"].(map[string]any)
		arts, _ := got["artifacts"].([]any)
		return got["status"].(map[string]any)["state"] == "completed" && len(arts) == 1 &&
			arts[0].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"] == "echo: build it"
	})
}
