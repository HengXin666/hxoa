package cloudagent

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// A settled turn on acc1 makes only acc1 read again; reads without an event reuse the reading.
func TestQuotaFreshAfterReply(t *testing.T) {
	svc, f, _ := setup(t)
	f.Bots = append(f.Bots, map[string]any{"id": "grok1", "name": "Grok", "platformId": "grok", "activeAccountId": "acc2", "activeSessionId": "s5"})
	f.Accounts["acc2"] = map[string]any{"id": "acc2", "platformId": "grok", "status": "online"}
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 100.0, "dailyLimit": 2000.0}, "acc2": map[string]any{"used": 1.0, "limit": 9.0}}
	f.QuotaPerReply = 40
	ctx := context.Background()
	g := svc.Store.Gateways()[0]
	used := func() float64 {
		v, err := svc.PanelWorkspace(ctx, g.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range v.Ungrouped.Accounts {
			if a.ID == "acc1" {
				return a.Quota[0].Used
			}
		}
		t.Fatal("no acc1", v)
		return 0
	}
	if u := used(); u != 100 {
		t.Fatal(u)
	}
	used()
	if f.Calls("GET quota") != 1 || f.Calls("GET quota/acc1") != 0 {
		t.Fatal("no refetch within QuotaMaxAge without an event", f.Calls("GET quota"), f.Calls("GET quota/acc1"))
	}
	autostep(t, f)
	if _, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "ping", Wait: 5}, ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "acc1 stale", func() bool { return !svc.quotas(g).fresh("acc1") })
	time.Sleep(50 * time.Millisecond) // the delta's done and the final message both mark it
	if u := used(); u != 140 {
		t.Fatal("quota after the reply", u)
	}
	if f.Calls("GET quota") != 1 || f.Calls("GET quota/acc1") != 1 || f.Calls("GET quota/acc2") != 0 {
		t.Fatal("only acc1 read again", f.Calls("GET quota"), f.Calls("GET quota/acc1"), f.Calls("GET quota/acc2"))
	}
	f.SetStatus("acc2", "limited")
	eventually(t, "acc2 stale", func() bool { return !svc.quotas(g).fresh("acc2") })
	used()
	if f.Calls("GET quota/acc2") != 1 || f.Calls("GET quota/acc1") != 1 {
		t.Fatal("status event reads acc2", f.Calls("GET quota/acc2"), f.Calls("GET quota/acc1"))
	}
}

// Concurrent reads of a stale account share one call; past QuotaMaxAge it reads again.
func TestQuotaSharedAndMaxAge(t *testing.T) {
	svc, f, _ := setup(t)
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 1.0, "dailyLimit": 2.0}}
	ctx := context.Background()
	g := svc.Store.Gateways()[0]
	b := svc.quotas(g)
	c := g.client(svc.HTTP)
	b.read(ctx, c, []string{"acc1"}, false)
	svc.quotaStale(g.ID, "acc1")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v := b.read(ctx, c, []string{"acc1"}, false); len(v.rows["acc1"].meters) != 1 {
				t.Error(v)
			}
		}()
	}
	wg.Wait()
	if n := f.Calls("GET quota/acc1"); n != 1 {
		t.Fatal("shared call", n)
	}
	old := QuotaMaxAge
	QuotaMaxAge = 20 * time.Millisecond
	defer func() { QuotaMaxAge = old }()
	time.Sleep(30 * time.Millisecond)
	b.read(ctx, c, []string{"acc1"}, false)
	if n := f.Calls("GET quota/acc1"); n != 2 {
		t.Fatal("max age", n)
	}
	b.read(ctx, c, []string{"acc1"}, true)
	if n := f.Calls("GET quota"); n != 2 {
		t.Fatal("refresh reads all", n)
	}
}

// Changed returns on the first read, then only when reply or progress moves, and once done.
func TestChangedLongPoll(t *testing.T) {
	svc, f, _ := setup(t)
	ctx := context.Background()
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "ping"}, "A")
	if err != nil {
		t.Fatal(err)
	}
	tg, _ := svc.Session(ctx, "", out.Account, out.Session)
	r, err := svc.Changed(ctx, "A", tg, out.MessageID, "", 2*time.Second)
	if err != nil || !r.Pending || r.FP == "" {
		t.Fatal(err, r)
	}
	start := time.Now()
	if same, _ := svc.Changed(ctx, "A", tg, out.MessageID, r.FP, 100*time.Millisecond); same.FP != r.FP || time.Since(start) < 90*time.Millisecond {
		t.Fatal("no change waits the whole wait", same)
	}
	autostep(t, f)
	fp := r.FP
	for r.Pending {
		if r, err = svc.Changed(ctx, "A", tg, out.MessageID, fp, 2*time.Second); err != nil || r.FP == fp && r.Pending {
			t.Fatal(err, r)
		}
		fp = r.FP
	}
	if r.Reply == nil || r.Reply.Text != "echo: ping" {
		t.Fatal(r)
	}
}

// With hundreds of accounts, status lists the ones this token used, counts the
// rest, reads quota only for those listed and never the whole /quota.
func TestStatusListsUsedAccountsFast(t *testing.T) {
	svc, f, _ := setup(t)
	f.ManyAccounts(758) // 759 with acc1
	f.Quota["acc1"] = map[string]any{"dailyUsed": 5.0, "dailyLimit": 10.0}
	f.QuotaAllDelay = 3 * time.Second // what asking all 759 upstream costs
	autostep(t, f)
	ctx := context.Background()
	if _, err := svc.Send(ctx, proto.CloudSendReq{Agent: "Bulk7", Text: "hi", Wait: 5}, "A"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	st := svc.Status(ctx, "A", "")
	took := time.Since(start)
	g := st.Gateways[0]
	if took > 2*time.Second || len(g.Accounts) != 1 || g.Accounts[0].ID != "bulk7" || g.OtherAccounts != 758 {
		t.Fatalf("%v %+v other=%d", took, g.Accounts, g.OtherAccounts)
	}
	if len(g.Accounts[0].Quota) == 0 || g.Accounts[0].Quota[0].Used != 7 {
		t.Fatalf("quota %+v", g.Accounts[0])
	}
	if f.Calls("GET quota") != 0 || f.Calls("GET quota/bulk7") != 1 || f.Calls("GET quota/acc1") != 0 {
		t.Fatal("quota reads", f.Calls("GET quota"), f.Calls("GET quota/bulk7"))
	}
	if st := svc.Status(ctx, "B", ""); len(st.Gateways[0].Accounts) != 0 || st.Gateways[0].OtherAccounts != 759 {
		t.Fatalf("another token used none: %+v", st.Gateways[0].Accounts)
	}
	t.Logf("status with 759 accounts: %v", took)
}

// quotaRead is acc as a status read with budget d finds it, and how long that took.
func quotaRead(t *testing.T, svc *Service, d time.Duration, acc string) (proto.CloudAccount, time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	list := []proto.CloudAccount{{ID: acc}}
	start := time.Now()
	svc.withQuota(ctx, svc.Store.Gateways()[0], list)
	return list[0], time.Since(start)
}

func used0(a proto.CloudAccount) float64 {
	if len(a.Quota) == 0 {
		return -1
	}
	return a.Quota[0].Used
}

// waitFor polls cond for up to 8s (a slow fake read takes 3s).
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("timed out waiting for", what)
}

// A slow BotArk: a stale reading answers at once, the background read
// brings the new one for the next call.
func TestQuotaStaleAnswersAtOnce(t *testing.T) {
	svc, f, _ := setup(t)
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 1.0, "dailyLimit": 10.0}}
	a, _ := quotaRead(t, svc, 2*time.Second, "acc1")
	if used0(a) != 1 || a.QuotaError != "" || a.QuotaAt == 0 {
		t.Fatalf("first read %+v", a)
	}
	first := a.QuotaAt
	f.Quota["acc1"] = map[string]any{"dailyUsed": 2.0, "dailyLimit": 10.0}
	f.QuotaDelay = 3 * time.Second
	g := svc.Store.Gateways()[0]
	svc.quotaStale(g.ID, "acc1")
	a, took := quotaRead(t, svc, StatusQuotaBudget, "acc1")
	if took > 300*time.Millisecond || used0(a) != 1 || a.QuotaError != "" || a.QuotaAt != first {
		t.Fatalf("stale read took %v: %+v", took, a)
	}
	for i := 0; i < 5; i++ { // repeated reads share the one background read
		quotaRead(t, svc, StatusQuotaBudget, "acc1")
	}
	waitFor(t, "background read", func() bool { return svc.quotas(g).fresh("acc1") })
	a, took = quotaRead(t, svc, StatusQuotaBudget, "acc1")
	if took > 300*time.Millisecond || used0(a) != 2 {
		t.Fatalf("after the background read, %v: %+v", took, a)
	}
	if n := f.Calls("GET quota/acc1"); n != 2 {
		t.Fatal("one background read", n)
	}
}

// An account never read waits the budget, then says its reading is on the way.
func TestQuotaNeverReadPending(t *testing.T) {
	svc, f, _ := setup(t)
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 3.0, "dailyLimit": 10.0}}
	f.QuotaDelay = 3 * time.Second
	a, took := quotaRead(t, svc, 300*time.Millisecond, "acc1")
	if a.QuotaError != QuotaPending || len(a.Quota) != 0 || took > time.Second {
		t.Fatalf("%v %+v", took, a)
	}
	waitFor(t, "first reading", func() bool {
		a, _ := quotaRead(t, svc, 100*time.Millisecond, "acc1")
		return used0(a) == 3 && a.QuotaError == ""
	})
	if n := f.Calls("GET quota/acc1"); n != 1 {
		t.Fatal("reads while pending share one", n)
	}
}

// A failed read keeps the good reading and its time, and is not retried at once.
func TestQuotaFailureKeepsGoodReading(t *testing.T) {
	svc, f, _ := setup(t)
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 4.0, "dailyLimit": 10.0}}
	g := svc.Store.Gateways()[0]
	a, _ := quotaRead(t, svc, 2*time.Second, "acc1")
	first := a.QuotaAt
	f.Quota["acc1"] = "上游挂了"
	svc.quotaStale(g.ID, "acc1")
	quotaRead(t, svc, StatusQuotaBudget, "acc1")
	b := svc.quotas(g)
	waitFor(t, "failed read", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return !b.rows["acc1"].tried.IsZero()
	})
	a, _ = quotaRead(t, svc, StatusQuotaBudget, "acc1")
	if used0(a) != 4 || a.QuotaError != "" || a.QuotaAt != first {
		t.Fatalf("failure replaced the reading: %+v", a)
	}
	if n := f.Calls("GET quota/acc1"); n != 2 {
		t.Fatal("retried within QuotaRetry", n)
	}
	// With no good reading the error is what there is.
	f.Quota["acc2"] = "上游挂了"
	if a, _ := quotaRead(t, svc, 2*time.Second, "acc2"); a.QuotaError == "" || a.QuotaError == QuotaPending {
		t.Fatalf("acc2 %+v", a)
	}
}

// Readings are written to the data dir and a new Service answers from them
// at once while it reads them again.
func TestQuotaOnDisk(t *testing.T) {
	svc, f, dir := setup(t)
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 5.0, "dailyLimit": 10.0}}
	g := svc.Store.Gateways()[0]
	quotaRead(t, svc, 2*time.Second, "acc1")
	path := quotaFile(dir, g.ID)
	waitFor(t, "quota file", func() bool { _, err := os.Stat(path); return err == nil })
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatal("mode", st.Mode())
	}
	svc.Close()
	f.Quota["acc1"] = map[string]any{"dailyUsed": 6.0, "dailyLimit": 10.0}
	f.QuotaDelay = 3 * time.Second
	svc2, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc2.Close)
	a, took := quotaRead(t, svc2, StatusQuotaBudget, "acc1")
	if used0(a) != 5 || a.QuotaAt == 0 || took > 300*time.Millisecond {
		t.Fatalf("read back %v: %+v", took, a)
	}
	waitFor(t, "read again", func() bool { a, _ := quotaRead(t, svc2, 50*time.Millisecond, "acc1"); return used0(a) == 6 })
	if new(Service).dir != "" || quotaFile("", g.ID) != "" {
		t.Fatal("no dir, no file")
	}
}

// A running hub reads its accounts' quota on its own, and stops when closed.
func TestQuotaWarm(t *testing.T) {
	old := QuotaWarmEvery
	QuotaWarmEvery = 50 * time.Millisecond
	defer func() { QuotaWarmEvery = old }()
	svc, f, _ := setup(t)
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 7.0, "dailyLimit": 10.0}}
	g := svc.Store.Gateways()[0]
	svc.hubFor(g).use(context.Background())
	waitFor(t, "warm read", func() bool { return svc.quotas(g).fresh("acc1") })
	svc.Close()
	time.Sleep(100 * time.Millisecond)
	n := f.Calls("GET quota/acc1")
	svc.quotaStale(g.ID, "acc1")
	time.Sleep(200 * time.Millisecond)
	if m := f.Calls("GET quota/acc1"); m != n {
		t.Fatal("warm after close", n, m)
	}
}
