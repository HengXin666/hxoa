package cloudagent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

func TestJudge(t *testing.T) {
	def := compileRules(nil)
	fail := []opRec{{Op: "exec gh api", Err: "退出码 1: HTTP 401", At: 1}}
	okThenFail := []opRec{{Op: "read a", At: 1}, {Op: "exec gh api", Err: "退出码 1", At: 2}}
	failThenOK := []opRec{{Op: "exec gh api", Err: "退出码 1", At: 1}, {Op: "read a", At: 2}}
	for _, c := range []struct {
		reply string
		ops   []opRec
		why   string // "" is not stuck
	}{
		{"群议题没动: 14 份外接令牌全报 401, 要一把群 100008 的议题令牌才能清", nil, "claim"},
		{"这个仓库我没有权限推送", nil, "claim"},
		{"Push failed: permission denied, needs a token from the owner", nil, "claim"},
		{"只能你来手动清掉这些议题", nil, "claim"},
		{"先停在这里", okThenFail, "giveup"},
		{"先停在这里", nil, ""},
		{"先停在这里", failThenOK, ""},
		{"接口 403, 先交回", nil, "giveup"},
		{"I gave up after the API returned an error", nil, "giveup"},
		{"PR 已开: https://x/pr/1, 测试全过, 交你审", fail, ""},
		{"需要你审一下再合", nil, ""},
		{"之前 401, 改用主人身份后已清完", fail, ""},
		{"都做完了", nil, ""},
		{"这一步不需要额外权限, 已经清完", nil, ""},
		{"无需授权, 直接改好了", nil, ""},
	} {
		v := judge(c.reply, c.ops, def)
		if v.Stuck != (c.why != "") || v.Why != c.why {
			t.Errorf("%q: %+v, want %q", c.reply, v, c.why)
		}
	}
	v := judge("先停在这里", okThenFail, def)
	if len(v.Errs) != 1 || v.Errs[0].Op != "exec gh api" || v.Phrase != "停在" {
		t.Fatalf("%+v", v)
	}

	// custom lists replace the defaults; a bad regexp is skipped
	zero := 0
	r := compileRules(&CorrectRules{Claims: []string{"(", "要老板"}, Max: &zero})
	if r.max != 0 || len(r.claims) != 1 || len(r.giveup) != len(defaultGiveUp) {
		t.Fatalf("%+v", r)
	}
	if v := judge("这得要老板点头", nil, r); !v.Stuck || v.Why != "claim" {
		t.Fatalf("%+v", v)
	}
	if v := judge("我没有权限", nil, r); v.Stuck {
		t.Fatalf("default claims still on: %+v", v)
	}
	if r := compileRules(&CorrectRules{}); r.max != DefaultCorrections || len(r.claims) != len(defaultClaims) || len(r.errors) != len(defaultErrors) {
		t.Fatalf("%+v", r)
	}
}

func TestStoreCorrectRulesFollowConfig(t *testing.T) {
	svc, _, _ := setup(t)
	if svc.Store.correctRules().max != DefaultCorrections {
		t.Fatal("default")
	}
	one := 1
	svc.Store.mu.Lock()
	svc.Store.cfg.Correct = &CorrectRules{Max: &one}
	svc.Store.mu.Unlock()
	if svc.Store.correctRules().max != 1 {
		t.Fatal("config change not seen")
	}
}

// NoteOp keeps the last maxOps calls, failed ones with their error redacted.
func TestNoteOpKeepsFailures(t *testing.T) {
	svc, _, _ := setup(t)
	svc.Link("tokF", "A", "gw", "acc1/s1", "Hark", LinkScope{})
	for i := 0; i < maxOps+2; i++ {
		svc.NoteOp("tokF", "read", "a.go", "")
	}
	svc.NoteOp("tokF", "exec", "gh api", "退出码 1: token hx_0123456789abcdef0123 bad")
	l := svc.progress("tokF", func(*link) {})
	if len(l.Ops) != maxOps {
		t.Fatal(len(l.Ops))
	}
	last := l.Ops[maxOps-1]
	if last.Op != "exec gh api" || !strings.HasPrefix(last.Err, "退出码 1") || strings.Contains(last.Err, "0123456789abcdef") || l.Ops[0].Err != "" {
		t.Fatalf("%+v", last)
	}
}

const stuckReply = "群议题没动: 14 份外接令牌全报 401, 要一把群 100008 的议题令牌才能清"

// stuckSetup dispatches a task to a new session linked to tokID; the fake
// answers the task with first and the n-th correction with fixes(n).
func stuckSetup(t *testing.T, tokID, first string, fixes func(n int) string) (*Service, func() []string, func() []string, string) {
	t.Helper()
	svc, f, _ := setup(t)
	var mu sync.Mutex
	var notes []string
	svc.Notify = func(tok, msg string) { mu.Lock(); notes = append(notes, msg); mu.Unlock() }
	n := 0
	f.Reply = func(text string) []map[string]any {
		say := "connected"
		switch {
		case strings.HasPrefix(text, TaskLead):
			say = first
		case strings.HasPrefix(text, "刚才这一回合"):
			n++
			say = fixes(n)
		}
		var steps []map[string]any
		for i := 0; i < 20; i++ { // a turn long enough to look at the item while it runs
			steps = append(steps, map[string]any{"role": "assistant", "text": "", "toolCalls": []any{map[string]any{"name": "exec", "status": "running"}}})
		}
		return append(steps, map[string]any{"role": "assistant", "text": say})
	}
	f.AutoStep = 10 * time.Millisecond
	f.Pause(true)
	t.Cleanup(f.Start())
	ctx := context.Background()
	if _, err := svc.NewSession(ctx, proto.CloudNewReq{Agent: "hark1", Text: "清掉群 100008 的议题"}, tokInit(tokID), "A"); err != nil {
		t.Fatal(err)
	}
	svc.Connected(tokID)
	var mid string
	eventually(t, "task followed", func() bool {
		it := svc.Status(ctx, "A", "").Items[0]
		mid = it.MessageID
		return it.Connecting == 0 && !strings.HasPrefix(mid, "task-")
	})
	svc.NoteOp(tokID, "exec", "gh api repos/x/issues", "退出码 1: HTTP 401 Bad credentials")
	f.Pause(false)
	fixPosts := func() []string {
		var out []string
		for _, p := range postsOf(f) {
			if strings.HasPrefix(p, "刚才这一回合") {
				out = append(out, p)
			}
		}
		return out
	}
	got := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), notes...) }
	return svc, fixPosts, got, mid
}

func itemOf(svc *Service) proto.CloudItem { return svc.Status(context.Background(), "A", "").Items[0] }

// (b) (c): a stuck turn gets one correction in the same session, the item
// stays pending under its original id, and a finished reply then settles it.
func TestStuckGetsCorrectionThenSettles(t *testing.T) {
	svc, fixes, notes, mid := stuckSetup(t, "tokS", stuckReply, func(int) string { return "PR 已开: https://x/pr/9, 测试全过, 交你审" })
	eventually(t, "correction", func() bool { return len(fixes()) == 1 })
	eventually(t, "counted", func() bool { return itemOf(svc).Corrections == 1 })
	it := itemOf(svc)
	if it.State != "pending" || it.MessageID == mid {
		t.Fatalf("%+v", it)
	}
	t.Log("correction message:\n" + fixes()[0])
	if fx := fixes()[0]; !strings.Contains(fx, "- exec gh api repos/x/issues: 退出码 1: HTTP 401 Bad credentials") || !strings.Contains(fx, "「群议题没动: 14 份外接令牌全报 401, 要一把群 100008") || strings.Contains(fx, "hxoad") {
		t.Fatal(fx)
	}
	w, err := svc.WaitItems(context.Background(), "A", []string{mid}, 10*time.Millisecond)
	if err != nil || len(w.Items) != 1 || w.Done {
		t.Fatalf("%+v %v", w, err)
	}
	if pr := it.Progress; pr == nil || pr.Corrections != 1 || !strings.Contains(pr.Line(time.Now()), "已纠正 1 次") {
		t.Fatalf("%+v", pr)
	}
	w, err = svc.WaitItems(context.Background(), "A", []string{mid}, 3*time.Second)
	if err != nil || !w.Done || w.Items[0].State != "replied" || !strings.Contains(w.Items[0].Reply, "测试全过") || w.Items[0].Blocked != "" {
		t.Fatalf("%+v %v", w, err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(fixes()) != 1 {
		t.Fatal("corrected a finished reply")
	}
	j := strings.Join(notes(), "\n")
	t.Log("notices:\n" + j)
	if !strings.Contains(j, "遇错即停, 已自动纠正 (第 1/2 次): 说缺权限或要人 「要一把」; 最后报错 exec gh api repos/x/issues: 退出码 1: HTTP 401") || strings.Contains(j, "作为真阻塞") {
		t.Fatal(j)
	}
}

// (c) the settle notice says it was corrected, when no wait takes it.
func TestCorrectedNoticeCounts(t *testing.T) {
	svc, fixes, notes, _ := stuckSetup(t, "tokN", stuckReply, func(int) string { return "都清完了, 测试全过" })
	eventually(t, "settled", func() bool { return itemOf(svc).State == "replied" })
	eventually(t, "notice", func() bool { return strings.Contains(strings.Join(notes(), "\n"), "(已纠正 1 次)") })
	if len(fixes()) != 1 {
		t.Fatal(len(fixes()))
	}
}

// (d): still giving up after max corrections settles as a real blocker.
func TestStuckAfterMaxIsBlocked(t *testing.T) {
	svc, fixes, notes, mid := stuckSetup(t, "tokD", stuckReply, func(n int) string {
		return "试了 gh 和文档, 还是没权限, 要一把议题令牌"
	})
	eventually(t, "blocked", func() bool { return itemOf(svc).State == "replied" })
	it := itemOf(svc)
	if len(fixes()) != 2 || it.Corrections != 2 || !strings.HasPrefix(it.Blocked, "没权限") {
		t.Fatalf("%d %+v", len(fixes()), it)
	}
	eventually(t, "notice", func() bool {
		return strings.Contains(strings.Join(notes(), "\n"), "纠正 2 次后仍放弃, 作为真阻塞交回")
	})
	j := strings.Join(notes(), "\n")
	t.Log("notices:\n" + j)
	if !strings.Contains(j, "第 2/2 次") {
		t.Fatal(j)
	}
	w, err := svc.WaitItems(context.Background(), "A", []string{mid}, 10*time.Millisecond)
	if err != nil || !w.Done || w.Items[0].Blocked == "" {
		t.Fatalf("%+v %v", w, err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(fixes()) != 2 {
		t.Fatal("a third correction")
	}
}

// (e): a finished first reply gets no correction.
func TestFinishedReplyNotCorrected(t *testing.T) {
	svc, fixes, notes, _ := stuckSetup(t, "tokE", "PR 已开, 测试全过, 交你审", func(int) string { return "x" })
	eventually(t, "settled", func() bool { return itemOf(svc).State == "replied" })
	time.Sleep(50 * time.Millisecond)
	it := itemOf(svc)
	if len(fixes()) != 0 || it.Corrections != 0 || it.Blocked != "" {
		t.Fatalf("%+v", it)
	}
	if j := strings.Join(notes(), "\n"); strings.Contains(j, "已纠正") {
		t.Fatal(j)
	}
}

// Off in the config: a stuck reply settles as it is.
func TestCorrectionOff(t *testing.T) {
	svc, fixes, _, _ := stuckSetup(t, "tokO", stuckReply, func(int) string { return "x" })
	zero := 0
	svc.Store.mu.Lock()
	svc.Store.cfg.Correct = &CorrectRules{Max: &zero}
	svc.Store.mu.Unlock()
	eventually(t, "settled", func() bool { return itemOf(svc).State == "replied" })
	if len(fixes()) != 0 || itemOf(svc).Blocked != "" {
		t.Fatal("corrected while off")
	}
}

// A correction a restart cut short (Correcting left in the file) goes out on the next tick, once.
func TestCorrectionResumesAfterRestart(t *testing.T) {
	svc, f, _, _, mid := reconSetup(t, "tokR2")
	g := svc.Store.Gateways()[0]
	svc.pend.update(g.ID, mid, func(x *item) bool {
		x.Correcting, x.Fix = true, &fixing{Text: "刚才这一回合停在了报错上。X", Note: "n"}
		return true
	})
	eventually(t, "posted", func() bool { return itemOf(svc).Corrections == 1 })
	time.Sleep(100 * time.Millisecond)
	n := 0
	for _, p := range postsOf(f) {
		if strings.HasPrefix(p, "刚才这一回合") {
			n++
		}
	}
	if it := itemOf(svc); n != 1 || it.State != "pending" || it.MessageID == mid {
		t.Fatalf("%d %+v", n, it)
	}
}
