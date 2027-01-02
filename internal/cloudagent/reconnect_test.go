package cloudagent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent/botarkfake"
	"github.com/HengXin666/hxoa/internal/proto"
)

// fakeTokens stands in for hxoad's token store: valid tokens reprompt as
// themselves, a gone one gets a new id with the scope it was asked for.
type fakeTokens struct {
	mu     sync.Mutex
	valid  map[string]bool
	minted []LinkScope
	n      int
}

func (ft *fakeTokens) reprompt(id string, sc LinkScope) (InitPrompt, error) {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	if !ft.valid[id] {
		ft.n++
		id = id + "-new" + string(rune('0'+ft.n))
		ft.valid[id] = true
		ft.minted = append(ft.minted, sc)
	}
	return InitPrompt{Text: "CONNECT " + id, TokenID: id, Scope: sc}, nil
}

var testScope = LinkScope{WS: "w1", Paths: []string{"docs"}, RO: true, Agent: "Hark"}

// reconSetup opens a session on hark1 whose task went out and is not answered yet.
func reconSetup(t *testing.T, tokID string) (*Service, *botarkfake.Fake, *fakeTokens, proto.CloudSent, string) {
	t.Helper()
	svc, f, _ := setup(t)
	ft := &fakeTokens{valid: map[string]bool{tokID: true}}
	svc.Reprompt = ft.reprompt
	mk := func(name, title string) (InitPrompt, error) {
		return InitPrompt{Text: "CONNECT " + tokID, TokenID: tokID, Scope: testScope}, nil
	}
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "fix the login page\nand more"}, mk, "A")
	if err != nil {
		t.Fatal(err)
	}
	svc.Connected(tokID)
	eventually(t, "task", func() bool { return len(f.Sent()) == 2 })
	var mid string
	eventually(t, "followed", func() bool {
		it := svc.Status(ctx, "A", "").Items[0]
		mid = it.MessageID
		return it.Connecting == 0 && !strings.HasPrefix(mid, "task-")
	})
	return svc, f, ft, out, mid
}

func targetOf(t *testing.T, svc *Service, out proto.CloudSent) Target {
	tg, err := svc.Session(context.Background(), "", out.Account, out.Session)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

// The token still exists: the same prompt goes out again, and once the
// token connects the resume names the pending message.
func TestReconnectSameToken(t *testing.T) {
	svc, f, _, out, mid := reconSetup(t, "tokR")
	ctx := context.Background()
	r, err := svc.Reconnect(ctx, targetOf(t, svc, out), "A", false)
	if err != nil {
		t.Fatal(err)
	}
	p := postsOf(f)
	if len(p) != 3 || p[2] != "CONNECT tokR" || r.Reissued || r.TokenID != "tokR" || r.ResumeOf != mid || r.ResumeTitle != "fix the login page" || !strings.HasPrefix(r.TaskID, "task-") {
		t.Fatalf("%+v %q", r, p)
	}
	again, err := svc.Reconnect(ctx, targetOf(t, svc, out), "A", false)
	if err != nil || !again.Waiting || again.TaskID != r.TaskID || len(f.Sent()) != 3 {
		t.Fatalf("a waiting reconnect is not posted twice: %+v %v", again, err)
	}
	svc.Connected("tokR")
	eventually(t, "resume", func() bool { return len(f.Sent()) == 4 })
	want := TaskLead + Joiner + ResumeLead + mid + " 「fix the login page」"
	if got := postsOf(f)[3]; got != want {
		t.Fatalf("%q\nwant %q", got, want)
	}
	st := svc.Status(ctx, "A", "")
	var states []string
	for _, it := range st.Items {
		states = append(states, it.MessageID+"="+it.State)
	}
	if len(st.Items) != 2 || st.Items[0].State != "pending" || st.Items[1].State != "expired" {
		t.Fatalf("the resume takes over the pending reply: %v", states)
	}
	f.Step()
	f.Step()
	eventually(t, "resume answered", func() bool { return svc.Status(ctx, "A", "").Items[0].State == "replied" })
	if rep := svc.Status(ctx, "A", "").Items[0].Reply; !strings.Contains(rep, ResumeLead) {
		t.Fatal("the resume's reply is the resume's own:", rep)
	}
}

// The token is gone: a new one with the same scope, the link moves to it.
func TestReconnectReissues(t *testing.T) {
	svc, f, ft, out, _ := reconSetup(t, "tokS")
	ft.valid["tokS"] = false
	r, err := svc.Reconnect(context.Background(), targetOf(t, svc, out), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Reissued || r.TokenID != "tokS-new1" || postsOf(f)[2] != "CONNECT tokS-new1" {
		t.Fatalf("%+v %q", r, postsOf(f))
	}
	if len(ft.minted) != 1 || ft.minted[0].WS != "w1" || !ft.minted[0].RO || len(ft.minted[0].Paths) != 1 || ft.minted[0].Paths[0] != "docs" || ft.minted[0].Agent != "Hark" {
		t.Fatalf("%+v", ft.minted)
	}
	if svc.Linked("tokS") || !svc.Linked("tokS-new1") {
		t.Fatal("the link moves to the new token")
	}
	for _, it := range svc.Status(context.Background(), "A", "").Items {
		if it.TokenID != "tokS-new1" {
			t.Fatalf("%+v", it)
		}
	}
	svc.Connected("tokS")
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 3 {
		t.Fatal("the old token sends nothing")
	}
	svc.Connected("tokS-new1")
	eventually(t, "resume", func() bool { return len(f.Sent()) == 4 })
}

// Nothing pending: only the prompt goes out.
func TestReconnectNothingPending(t *testing.T) {
	svc, f, _, out, _ := reconSetup(t, "tokN")
	ctx := context.Background()
	f.Step()
	f.Step()
	eventually(t, "answered", func() bool { return svc.Status(ctx, "A", "").Items[0].State == "replied" })
	r, err := svc.Reconnect(ctx, targetOf(t, svc, out), "A", false)
	if err != nil || r.TaskID != "" || r.MessageID == "" || !strings.Contains(r.Line(), "只重发了连接提示") {
		t.Fatalf("%+v %v", r, err)
	}
	if p := postsOf(f); len(p) != 3 || p[2] != "CONNECT tokN" {
		t.Fatalf("%q", p)
	}
	if len(svc.pend.pendingOn("", "")) != 0 {
		t.Fatal("nothing to follow")
	}
	_, err = svc.Reconnect(ctx, Target{Gateway: targetOf(t, svc, out).Gateway, Account: out.Account, Session: "other"}, "A", false)
	if e, ok := err.(*Error); !ok || e.Code != proto.CodeNotFound || e.Msg != NoLink {
		t.Fatal(err)
	}
}

// Automatic: after ReconnectAfter of quiet with the turn over, not while
// the token makes calls, and once per cooldown.
func TestAutoReconnect(t *testing.T) {
	svc, f, _, _, _ := reconSetup(t, "tokA")
	var notes []string
	var mu sync.Mutex
	svc.Notify = func(tok, msg string) { mu.Lock(); notes = append(notes, tok+": "+msg); mu.Unlock() }
	base := time.Now()
	defer func() { Now = time.Now }()
	at := func(d time.Duration) time.Time { Now = func() time.Time { return base.Add(d) }; return Now() }

	svc.NoteOp("tokA", "ls", "src", "")
	svc.autoReconnect(at(ReconnectAfter - time.Minute))
	at(10 * time.Minute)
	svc.NoteOp("tokA", "cat", "a.go", "") // a recent call: the agent is still there
	svc.autoReconnect(at(ReconnectAfter + time.Minute))
	if len(f.Sent()) != 2 {
		t.Fatal("reconnected while the token was in use")
	}
	svc.autoReconnect(at(10*time.Minute + ReconnectAfter + time.Second))
	if p := postsOf(f); len(p) != 3 || p[2] != "CONNECT tokA" {
		t.Fatalf("%q", p)
	}
	mu.Lock()
	var recon []string // the background tick may add a stall notice under the moved clock
	for _, n := range notes {
		if strings.Contains(n, "已自动重接") {
			recon = append(recon, n)
		}
	}
	if len(recon) != 1 || !strings.HasPrefix(recon[0], "A: 云 Agent Hark (") {
		t.Fatalf("%q", notes)
	}
	mu.Unlock()
	svc.Connected("tokA")
	eventually(t, "resume", func() bool { return len(f.Sent()) == 4 })
	eventually(t, "resume followed", func() bool {
		it := svc.Status(context.Background(), "A", "").Items[0]
		return it.Connecting == 0 && it.State == "pending"
	})
	svc.autoReconnect(at(10*time.Minute + 2*ReconnectAfter + 10*time.Minute))
	time.Sleep(50 * time.Millisecond)
	if len(f.Sent()) != 4 {
		t.Fatal("reconnected again within the cooldown")
	}
	st := svc.Status(context.Background(), "A", "")
	if pr := st.Items[0].Progress; pr == nil || pr.AutoReconnects != 1 || !strings.Contains(pr.Line(time.Now()), "已自动重接 1 次") {
		t.Fatalf("%+v", pr)
	}
	svc.autoReconnect(at(10*time.Minute + ReconnectAfter + ReconnectCooldown + time.Minute))
	if len(f.Sent()) != 5 {
		t.Fatal("no reconnect after the cooldown")
	}
}

// Off in the config: nothing automatic.
func TestAutoReconnectOff(t *testing.T) {
	svc, f, _, _, _ := reconSetup(t, "tokO")
	zero := 0
	if err := svc.Store.SetReconnect(ReconnectConfig{AfterMin: &zero}); err != nil {
		t.Fatal(err)
	}
	defer func() { Now = time.Now }()
	Now = func() time.Time { return time.Now().Add(3 * time.Hour) }
	svc.autoReconnect(Now())
	if len(f.Sent()) != 2 {
		t.Fatal("auto reconnect while off")
	}
}
