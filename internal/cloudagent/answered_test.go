package cloudagent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent/botarkfake"
	"github.com/HengXin666/hxoa/internal/proto"
)

type fobj = map[string]any

// lostReplySetup opens a linked session whose connection prompt got its
// reply and whose task was answered upstream while the event stream lost
// the reply: the cache still shows the task pending.
func lostReplySetup(t *testing.T, tokID string) (*Service, *botarkfake.Fake, proto.CloudSent, string) {
	t.Helper()
	svc, f, _ := setup(t)
	svc.Reprompt = (&fakeTokens{valid: map[string]bool{tokID: true}}).reprompt
	f.Reply = func(text string) []fobj { return []fobj{{"role": "assistant", "text": "ok: " + oneLine(text)}} }
	mk := func(name, title string) (InitPrompt, error) {
		return InitPrompt{Text: "CONNECT " + tokID, TokenID: tokID, Scope: testScope}, nil
	}
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "fix the login page"}, mk, "A")
	if err != nil {
		t.Fatal(err)
	}
	f.Step() // the prompt's reply, heard; its turn ending sends the task
	svc.Connected(tokID)
	eventually(t, "task", func() bool { return len(f.Sent()) == 2 })
	var mid string
	eventually(t, "followed", func() bool {
		it := svc.Status(ctx, "A", "").Items[0]
		mid = it.MessageID
		return it.Connecting == 0 && !strings.HasPrefix(mid, "task-") && it.State == "pending"
	})
	time.Sleep(150 * time.Millisecond) // the first reconcile of the task is over
	f.Drop(2)                          // the task reply's delta and message events
	f.Step()
	time.Sleep(50 * time.Millisecond)
	if it := svc.Status(ctx, "A", "").Items[0]; it.State != "pending" {
		t.Fatalf("the cache should still miss the reply: %+v", it)
	}
	return svc, f, out, mid
}

// (a) Automatic: upstream already answered the pending task, so it settles
// answered and nothing is posted.
func TestAutoReconnectSettlesAnswered(t *testing.T) {
	svc, f, _, mid := lostReplySetup(t, "tokU")
	svc.autoReconnect(time.Now().Add(ReconnectAfter + time.Minute))
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 2 {
		t.Fatalf("reconnected an answered session: %q", postsOf(f))
	}
	it := svc.Status(context.Background(), "A", "").Items[0]
	if it.MessageID != mid || it.State != "replied" || it.SettledBy != proto.SettledAnswered || !strings.Contains(it.Reply, "ok: ") {
		t.Fatalf("%+v", it)
	}
	if it.SettledLine() != "已结清: 上游已回复" {
		t.Fatal(it.SettledLine())
	}
}

// (e) Manual: the prompt goes out again, but no resume of an answered task.
func TestReconnectAnsweredNoResume(t *testing.T) {
	svc, f, out, mid := lostReplySetup(t, "tokM")
	r, err := svc.Reconnect(context.Background(), targetOf(t, svc, out), "A", false)
	if err != nil {
		t.Fatal(err)
	}
	if p := postsOf(f); len(p) != 3 || p[2] != "CONNECT tokM" {
		t.Fatalf("%q", p)
	}
	if r.TaskID != "" || len(r.Answered) != 1 || r.Answered[0] != mid || !strings.Contains(r.Line(), "已回复, 不接着做") {
		t.Fatalf("%+v %s", r, r.Line())
	}
	svc.Connected("tokM")
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 3 {
		t.Fatalf("a resume went out: %q", postsOf(f))
	}
	if it := svc.Status(context.Background(), "A", "").Items[0]; it.SettledBy != proto.SettledAnswered {
		t.Fatalf("%+v", it)
	}
}

// (c) A later send answered covers an earlier one still pending.
func TestLaterReplyCoversEarlier(t *testing.T) {
	svc, f, _ := setup(t)
	f.Hark = true
	f.Reply = func(text string) []fobj {
		if text == "one" {
			return nil // never answered on its own
		}
		return []fobj{{"_m": 0, "_done": true, "role": "assistant", "text": "both done"}}
	}
	ctx := context.Background()
	one, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "one"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	two, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "two"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	f.Step()
	eventually(t, "covered", func() bool {
		for _, it := range svc.Status(ctx, "A", "").Items {
			if it.MessageID == one.MessageID {
				return it.State == "replied" && it.SettledBy == proto.SettledCovered && it.CoveredBy == two.MessageID
			}
		}
		return false
	})
	by := map[string]proto.CloudItem{}
	for _, it := range svc.Status(ctx, "A", "").Items {
		by[it.MessageID] = it
	}
	if it := by[two.MessageID]; it.State != "replied" || it.SettledBy != "" || it.Reply != "both done" {
		t.Fatalf("%+v", it)
	}
	if l := by[one.MessageID].SettledLine(); l != "已覆盖: 被 "+two.MessageID+" 的回复覆盖" {
		t.Fatal(l)
	}
}

// (d) forget settles the caller's own item, by stand-in id too; another caller cannot.
func TestForget(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "task"}, tokInit("tokF"), "A")
	if err != nil || !strings.HasPrefix(out.MessageID, "task-") {
		t.Fatal(out, err)
	}
	if _, err := svc.Forget("B", out.MessageID); err == nil || err.(*Error).Code != proto.CodeNotFound || !strings.Contains(err.Error(), "不是本令牌发出的") {
		t.Fatal("another caller forgot it:", err)
	}
	if _, err := svc.Forget("A", "nope"); err == nil {
		t.Fatal("forgot an unknown id")
	}
	it, err := svc.Forget("A", out.MessageID)
	if err != nil || it.State != "expired" || it.SettledBy != proto.SettledForgotten || it.SettledLine() != "手动 forget" {
		t.Fatalf("%+v %v", it, err)
	}
	svc.Connected("tokF")
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 1 {
		t.Fatalf("a forgotten task still went out: %q", postsOf(f))
	}
	again, err := svc.Forget("A", out.MessageID)
	if err != nil || again.SettledBy != proto.SettledForgotten {
		t.Fatalf("%+v %v", again, err)
	}
}
