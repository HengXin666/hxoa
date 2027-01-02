package cloudagent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

func leanKnobs(t *testing.T) {
	oldC, oldA := CatchupDelay, ActivityStale
	CatchupDelay = 5 * time.Millisecond
	t.Cleanup(func() { CatchupDelay, ActivityStale = oldC, oldA })
}

// BotArk 1.13.35's desktop stream sends a Hark turn as progress pings with no
// project, text or end, and typing false when a message ends; the reply
// still arrives in full, and reconciling finds no desync.
func TestLeanStreamRepliesWithoutDesync(t *testing.T) {
	leanKnobs(t)
	svc, f, _ := setup(t)
	f.Hark, f.Lean = true, true
	autostep(t, f)
	ctx := context.Background()
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "hi", Wait: 5}, "A")
	want := "结论: hi\n\n报告: hi\n第二行\n第三行"
	if err != nil || out.Pending || out.Reply == nil || out.Reply.Text != want {
		t.Fatalf("%v %+v %+v", err, out, out.Reply)
	}
	h := svc.hubFor(svc.Store.Gateways()[0])
	svc.reconcile(ctx, h, out.Account+"/"+out.Session)
	if d := health(svc).Desync; d != nil {
		t.Fatalf("false desync: %+v", d)
	}
	if st := svc.Status(ctx, "A", ""); len(st.Items) != 1 || st.Items[0].State != "replied" {
		t.Fatalf("%+v", st.Items)
	}
	if n := health(svc).Cache.Upstream["catchup"]; n == 0 {
		t.Fatal("no catch-up read")
	}
}

// With every end signal lost, reconciling a lean stream takes upstream's
// reply quietly: no desync and no notice, and the item settles.
func TestLeanStreamReconcileAdoptsQuietly(t *testing.T) {
	leanKnobs(t)
	svc, f, _ := setup(t)
	f.Hark, f.Lean = true, true
	var mu sync.Mutex
	var notes []string
	svc.Notify = func(tok, msg string) {
		mu.Lock()
		notes = append(notes, msg)
		mu.Unlock()
	}
	ctx := context.Background()
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "hi"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	tg := targetOf(t, svc, out)
	svc.Reply(ctx, tg, out.MessageID) // fills the cache
	h := svc.hubFor(svc.Store.Gateways()[0])
	f.Step()
	f.Step()
	eventually(t, "lean stream seen", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.lean })
	f.Drop(1)
	f.Step()
	f.Drop(2)
	f.Step()
	time.Sleep(50 * time.Millisecond)
	if o, _ := svc.Reply(ctx, tg, out.MessageID); !o.Pending {
		t.Fatalf("settled before reconcile: %+v", o.Reply)
	}
	ActivityStale = time.Millisecond
	svc.reconcile(ctx, h, tg.key())
	if d := health(svc).Desync; d != nil {
		t.Fatalf("desync on a lean stream: %+v", d)
	}
	if n := health(svc).Cache.Upstream["adopt"]; n != 1 {
		t.Fatal("adopted", n)
	}
	eventually(t, "replied", func() bool {
		st := svc.Status(ctx, "A", "")
		return len(st.Items) == 1 && st.Items[0].State == "replied"
	})
	mu.Lock()
	defer mu.Unlock()
	if j := strings.Join(notes, "\n"); strings.Contains(j, "失步") {
		t.Fatal(j)
	}
}
