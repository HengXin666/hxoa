package cloudagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// fakeAioa is HX-AIOA's side of the ledger report: every push as it came,
// and per id the state with the latest at, as AIOA keeps it.
type fakeAioa struct {
	mu      sync.Mutex
	down    bool
	target  string
	pushes  [][]proto.AioaDispatch
	rows    map[string]proto.AioaDispatch
	reviews []proto.AioaReview // handed back once, on the next push
}

func (f *fakeAioa) transport() AioaTransport {
	return AioaTransport{
		Target: func() string { f.mu.Lock(); defer f.mu.Unlock(); return f.target },
		Post: func(msgs []proto.AioaDispatch) ([]proto.AioaReview, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.down {
				return nil, errors.New("推送对方返回 503 Service Unavailable")
			}
			f.pushes = append(f.pushes, slices.Clone(msgs))
			if f.rows == nil {
				f.rows = map[string]proto.AioaDispatch{}
			}
			for _, m := range msgs {
				if m.At >= f.rows[m.ID].At {
					f.rows[m.ID] = m
				}
			}
			rv := f.reviews
			f.reviews = nil
			return rv, nil
		},
	}
}

func (f *fakeAioa) setDown(on bool) {
	f.mu.Lock()
	f.down = on
	f.mu.Unlock()
}

// states is every state reported for id, in the order it arrived.
func (f *fakeAioa) states(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.pushes {
		for _, m := range p {
			if m.ID == id {
				out = append(out, m.State)
			}
		}
	}
	return out
}

func (f *fakeAioa) row(id string) proto.AioaDispatch {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[id]
}

func (f *fakeAioa) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pushes)
}

// inOrder reports want appearing in ev in this order.
func inOrder(ev, want []string) bool {
	i := 0
	for _, e := range ev {
		if i < len(want) && e == want[i] {
			i++
		}
	}
	return i == len(want)
}

func shortAioa(t *testing.T) {
	oldD, oldMin, oldMax := AioaDebounce, AioaBackoffMin, AioaBackoffMax
	AioaDebounce, AioaBackoffMin, AioaBackoffMax = 20*time.Millisecond, 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { AioaDebounce, AioaBackoffMin, AioaBackoffMax = oldD, oldMin, oldMax })
}

func aioaSetup(t *testing.T) (*Service, *fakeAioa, string, func()) {
	t.Helper()
	shortAioa(t)
	svc, f, dir := setup(t)
	fa := &fakeAioa{target: "https://aioa/api/v1/hxoa/c1/push"}
	svc.Aioa.SetTransport(fa.transport())
	return svc, fa, dir, func() { autostep(t, f) }
}

// Every change of a dispatched message reaches AIOA by itself, in order; the
// owner's verdict comes back to the dispatcher and the agent; a restart of
// hxoad sends nothing again.
func TestAioaReportsEveryChangeInOrder(t *testing.T) {
	svc, fa, dir, step := aioaSetup(t)
	var n notes
	svc.Notify = n.push
	ctx := context.Background()
	out, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Title: "修登录页", Text: "fix it, then https://github.com/o/r/pull/7"}, tokInit("tokS"), "A")
	if err != nil {
		t.Fatal(err)
	}
	id := out.MessageID
	eventually(t, "sent", func() bool { return inOrder(fa.states(id), []string{"sent"}) })
	svc.Connected("tokS")
	eventually(t, "connected", func() bool { return inOrder(fa.states(id), []string{"sent", "connected"}) })
	svc.NotePlan("tokS", []proto.CloudStep{{ID: "p1", Title: "读代码"}, {ID: "p2", Title: "改"}})
	svc.NoteStep("tokS", "p1", "start", "")
	eventually(t, "progress", func() bool { return fa.row(id).Step != nil && fa.row(id).Step.Title == "读代码" })
	svc.NoteStep("tokS", "p1", "done", "读完")
	eventually(t, "step done", func() bool { s := fa.row(id).Step; return s != nil && s.Done == 1 && s.Total == 2 && s.Title == "改" })
	step()
	eventually(t, "pr and replied", func() bool { return inOrder(fa.states(id), []string{"sent", "connected", "progress", "pr", "replied"}) })
	row := fa.row(id)
	if row.Type != "dispatch" || row.State != "replied" || row.Title != "修登录页" || row.Text != "fix it, then https://github.com/o/r/pull/7" ||
		row.Repo != "o/r" || row.PR != 7 || row.Agent == "" || row.Session != out.Account+"/"+out.Session || row.Server == "" {
		t.Fatalf("%+v", row)
	}
	eventually(t, "outbox empty", func() bool { v := svc.Aioa.View(); return v.Queued == 0 && v.Error == "" && v.LastOK != 0 && v.Enabled })
	fa.mu.Lock()
	fa.reviews = []proto.AioaReview{{ID: id, Verdict: "reject", Note: "没有截图"}}
	fa.mu.Unlock()
	svc.NoteStep("tokS", "p2", "start", "")
	eventually(t, "verdict told", func() bool { return n.count("打回了 "+id) == 2 && n.has("没有截图") })
	eventually(t, "outbox empty again", func() bool { return svc.Aioa.View().Queued == 0 })
	if st, err := os.Stat(filepath.Join(dir, AioaOutbox)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(err)
	}
	c := fa.count()
	svc.Close()
	again, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	again.Aioa.SetTransport(fa.transport())
	time.Sleep(150 * time.Millisecond)
	if fa.count() != c {
		fa.mu.Lock()
		t.Fatalf("a restart pushed again: %+v", fa.pushes[c:])
	}
}

// While AIOA is away the reports queue (on disk, through a restart) and go
// out in one push once it is back; so do those made before it registered.
func TestAioaQueuesWhileAwayAndCatchesUp(t *testing.T) {
	svc, fa, dir, step := aioaSetup(t)
	fa.setDown(true)
	ctx := context.Background()
	sent, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "hello"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "queued with an error", func() bool { v := svc.Aioa.View(); return v.Queued == 1 && strings.Contains(v.Error, "503") })
	step()
	eventually(t, "reply queued", func() bool { return svc.Aioa.View().Queued == 2 })
	svc.Close()
	again, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	fa.mu.Lock()
	fa.target = "" // AIOA has not registered with the new hxoad yet
	fa.mu.Unlock()
	fa.setDown(false)
	again.Aioa.SetTransport(fa.transport())
	eventually(t, "waits for a target", func() bool { return strings.Contains(again.Aioa.View().Error, "还没登记") })
	if again.Aioa.View().Queued != 2 || fa.count() != 0 {
		t.Fatal("the queue did not survive the restart, or went out with no target")
	}
	fa.mu.Lock()
	fa.target = "https://aioa/api/v1/hxoa/c1/push"
	fa.mu.Unlock()
	again.Aioa.poke()
	eventually(t, "caught up", func() bool { return again.Aioa.View().Queued == 0 })
	if got := fa.states(sent.MessageID); !slices.Equal(got, []string{"sent", "replied"}) || fa.row(sent.MessageID).Text != "hello" {
		t.Fatalf("%v %+v", got, fa.row(sent.MessageID))
	}
}

// Switching the sync on reports what hxoad already follows; what it
// reported before goes again as its state now.
func TestAioaBackfillOnSwitchOn(t *testing.T) {
	svc, fa, _, _ := aioaSetup(t)
	off := false
	svc.Aioa.Set(proto.AioaSyncSet{Enabled: &off})
	ctx := context.Background()
	a, _ := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "one"}, "A")
	b, _ := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "two"}, "B")
	time.Sleep(100 * time.Millisecond)
	if fa.count() != 0 {
		t.Fatal("pushed while off")
	}
	on := true
	if v := svc.Aioa.Set(proto.AioaSyncSet{Enabled: &on}); !v.Enabled || v.Target == "" {
		t.Fatalf("%+v", v)
	}
	for _, id := range []string{a.MessageID, b.MessageID} {
		eventually(t, "backfill "+id, func() bool { return fa.row(id).State == "sent" && fa.row(id).Text != "" })
	}
}

// A reconnect goes on under the task's own id: AIOA sees one row that
// reconnected, not a second task.
func TestAioaReportsReconnect(t *testing.T) {
	shortAioa(t)
	svc, _, _, out, mid := reconSetup(t, "tokR")
	fa := &fakeAioa{target: "https://aioa/api/v1/hxoa/c1/push"}
	svc.Aioa.SetTransport(fa.transport())
	id := out.MessageID // the stand-in the task was reported under
	eventually(t, "reported", func() bool { return fa.row(id).ID != "" })
	r, err := svc.Reconnect(context.Background(), targetOf(t, svc, out), "A", false)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "reconnected", func() bool { return fa.row(id).State == "reconnected" })
	if fa.row(r.TaskID).ID != "" || fa.row(mid).ID != "" {
		t.Fatal("the resume became a row of its own")
	}
	if fa.row(id).Text != "fix the login page\nand more" {
		t.Fatalf("%+v", fa.row(id))
	}
}

func TestPRLinks(t *testing.T) {
	got := prLinks("PR: https://github.com/HengXin666/hxoa/pull/237 (和 https://github.com/HengXin666/hxoa/pull/237), [x](https://github.com/a/b/pull/9)")
	if !slices.Equal(got, []string{"https://github.com/HengXin666/hxoa/pull/237", "https://github.com/a/b/pull/9"}) {
		t.Fatal(got)
	}
	if r, n := repoPR(got[0]); r != "HengXin666/hxoa" || n != 237 {
		t.Fatal(r, n)
	}
}
