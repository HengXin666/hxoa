package cloudagent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// health is the first gateway's whole health, every account listed.
func health(svc *Service) proto.CloudHealth {
	g := svc.Store.Gateways()[0]
	svc.mu.Lock()
	h := svc.hubs[g.ID]
	svc.mu.Unlock()
	if h == nil {
		return proto.CloudHealth{ID: g.ID, Name: g.Name, Stream: streamIdle}
	}
	return h.health()
}

// A loop of reads costs one upstream call; the reply then arrives by events.
func TestLoopedReadsHitCache(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "loop"}, "")
	if err != nil {
		t.Fatal(err)
	}
	tg, _ := svc.Session(context.Background(), "", out.Account, out.Session)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				svc.Reply(ctx, tg, out.MessageID)
			} else {
				svc.Messages(ctx, tg, 20)
			}
		}(i)
	}
	wg.Wait()
	f.Step()
	f.Step()
	eventually(t, "reply by events", func() bool {
		o, _ := svc.Reply(ctx, tg, out.MessageID)
		return !o.Pending && o.Reply != nil && o.Reply.Text == "echo: loop"
	})
	if n := f.Calls("GET messages"); n != 1 {
		t.Fatalf("upstream messages calls = %d, want 1", n)
	}
	if c := health(svc).Cache; c.Hits+c.Shared < 99 || c.Upstream["messages"] != 1 {
		t.Fatalf("%+v", c)
	}
}

// A reconnect makes every cached session stale: BotArk may have lost the replay.
func TestReconnectInvalidates(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	tg, _ := svc.Session(context.Background(), "", "acc1", "s0")
	if _, err := svc.Messages(ctx, tg, 10); err != nil {
		t.Fatal(err)
	}
	f.KillStreams()
	f.LoseHistory()
	f.Seed("acc1", "s0", map[string]any{"id": "lost", "role": "bot", "text": "said while we were away"})
	eventually(t, "reconnect", func() bool { h := health(svc); return h.Cache.Reconnects >= 1 && h.Stream == "up" })
	list, _ := svc.Messages(ctx, tg, 10)
	if len(list) != 1 || list[0].ID != "lost" {
		t.Fatalf("stale cache served: %+v", list)
	}
	if n := f.Calls("GET messages"); n != 2 {
		t.Fatal("calls", n)
	}
}

// With the stream down, reads share one upstream call per MinInterval.
func TestStreamDownBoundsCalls(t *testing.T) {
	old := MinInterval
	MinInterval = 300 * time.Millisecond
	defer func() { MinInterval = old }()
	svc, f, _ := setup(t)
	f.EventsDown(true)
	ctx := context.Background()
	tg, _ := svc.Session(context.Background(), "", "acc1", "s0")
	svc.Agents(ctx, "")
	eventually(t, "down", func() bool { return health(svc).Stream == "down" })
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); svc.Messages(ctx, tg, 5) }()
	}
	wg.Wait()
	if n := f.Calls("GET messages"); n != 1 {
		t.Fatal("calls while down", n)
	}
	time.Sleep(MinInterval)
	svc.Messages(ctx, tg, 5)
	if n := f.Calls("GET messages"); n != 2 {
		t.Fatal("calls after interval", n)
	}
}

// A dropped event is found by reconciliation: desync in status, a notice, then the reply.
func TestDroppedEventIsDesync(t *testing.T) {
	old := ReconcileEvery
	ReconcileEvery = 80 * time.Millisecond
	defer func() { ReconcileEvery = old }()
	svc, f, _ := setup(t)
	var mu sync.Mutex
	var notes []string
	svc.Notify = func(tok, msg string) {
		mu.Lock()
		notes = append(notes, tok+": "+msg)
		mu.Unlock()
	}
	ctx := context.Background()
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "hi"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	tg, _ := svc.Session(context.Background(), "", out.Account, out.Session)
	svc.Reply(ctx, tg, out.MessageID)
	f.Step()
	eventually(t, "running", func() bool { o, _ := svc.Reply(ctx, tg, out.MessageID); return o.Reply != nil })
	f.Drop(2)
	f.Step()
	eventually(t, "desync notice and reply", func() bool {
		mu.Lock()
		defer mu.Unlock()
		j := strings.Join(notes, "\n")
		return strings.Contains(j, "A: 云 Agent 网关 botark 失步") && strings.Contains(j, "A: 云 Agent Hark 回复了 "+out.MessageID+" (acc1/s0): echo: hi")
	})
	if d := health(svc).Desync; d == nil || !strings.Contains(d.Detail, "acc1/s0") {
		t.Fatalf("%+v", d)
	}
	if st := svc.Status(context.Background(), "A", ""); len(st.Items) != 1 || st.Items[0].State != "replied" {
		t.Fatalf("%+v", st.Items)
	}
}

// A locked account is refused before anything is sent.
func TestLockedAccountRefusedBeforeSend(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	svc.Agents(ctx, "")
	f.Lock("acc1")
	eventually(t, "lock seen", func() bool {
		a := health(svc).Accounts
		return len(a) == 1 && a[0].Locked
	})
	_, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "x"}, "A")
	if err == nil || !strings.Contains(err.Error(), "锁定为仅本地使用") || !strings.Contains(err.Error(), "acc1") {
		t.Fatal(err)
	}
	if len(f.Sent()) != 0 {
		t.Fatal("sent to a locked account")
	}
	list, _ := svc.Agents(ctx, "")
	if list[0].Status != "locked" {
		t.Fatalf("%+v", list)
	}
}

func TestLockedSetFollowsGroupsAndHandles(t *testing.T) {
	snap := obj{
		"accounts":   obj{"a": obj{"handle": "A@x"}, "b": obj{"handle": "b@x"}, "c": obj{"handle": "c@x"}},
		"groups":     []any{obj{"id": "g1", "localLocked": true}, obj{"id": "g2", "parentId": "g1"}},
		"bots":       []any{obj{"activeAccountId": "b", "groupId": "g2"}},
		"localLocks": []any{"a@x"},
	}
	got := lockedAccounts(snap)
	if !got["a"] || !got["b"] || got["c"] {
		t.Fatal(got)
	}
}

// BotArk's event ids carry hark_, its reads do not.
func TestCanonIDs(t *testing.T) {
	list := upsert(nil, normalize(obj{"id": "r1", "role": "bot", "text": "done"}))
	list = upsert(list, deltaEntry(obj{"messageId": "hark_r1", "text": "do", "done": false}))
	if len(list) != 1 || list[0].msg.Text != "done" {
		t.Fatalf("a stale delta reopened the reply: %+v", list)
	}
}
