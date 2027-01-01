package cloudagent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/cloudagent/botarkfake"
	"github.com/HengXin666/hxoa/internal/proto"
)

// two groups: hark1 (acc1) in g1, grok1 (acc2) in g2, dot1 (acc3) in none.
func groupFake(f *botarkfake.Fake) {
	f.Groups = []map[string]any{{"id": "g1", "name": "工作"}, {"id": "g2", "name": "私人"}}
	f.Bots[0]["groupId"] = "g1"
	f.Bots = append(f.Bots,
		map[string]any{"id": "grok1", "name": "Grok", "platformId": "grok", "activeAccountId": "acc2", "activeSessionId": "s5", "groupId": "g2"},
		map[string]any{"id": "dot1", "name": "Dot", "platformId": "dot", "activeAccountId": "acc3"})
	f.Accounts["acc2"] = map[string]any{"id": "acc2", "platformId": "grok", "displayName": "G", "status": "online", "localLocked": true}
	f.Accounts["acc3"] = map[string]any{"id": "acc3", "platformId": "dot", "status": "offline"}
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 30.0, "dailyLimit": 120.0, "resetAt": "2027-01-02T00:00:00Z"}, "acc2": "上游超时"}
}

func TestGroupAllowlist(t *testing.T) {
	svc, f, _ := setup(t)
	groupFake(f)
	ctx := context.Background()
	g := svc.Store.Gateways()[0]
	if list, _ := svc.Agents(ctx, ""); len(list) != 3 || list[0].Group != "工作" || list[2].Group != "" {
		t.Fatalf("all groups by default: %+v", list)
	}
	if _, err := svc.SetGroups(ctx, g.ID, []string{"nope"}); err == nil {
		t.Fatal("unknown group accepted")
	}
	if _, err := svc.SetGroups(ctx, g.ID, []string{"g1", "g1"}); err != nil {
		t.Fatal(err)
	}
	if got := svc.Store.Gateways()[0].Groups; len(got) != 1 {
		t.Fatal(got)
	}
	list, _ := svc.Agents(ctx, "")
	if len(list) != 2 || list[0].ID != "hark1" || list[1].ID != "dot1" {
		t.Fatalf("%+v", list)
	}
	want := "网关 botark 的分组 私人 没开放调度: 到面板「云 Agent」勾选; 可用的: hark1 (Hark), dot1 (Dot)"
	for name, err := range map[string]error{
		"send agent": func() error { _, e := svc.Send(ctx, proto.CloudSendReq{Agent: "grok1", Text: "x"}, ""); return e }(),
		"send acct": func() error {
			_, e := svc.Send(ctx, proto.CloudSendReq{Account: "acc2", Session: "s5", Text: "x"}, "")
			return e
		}(),
		"new":      func() error { _, e := svc.NewSession(ctx, proto.CloudNewReq{Agent: "Grok"}, noInit, ""); return e }(),
		"sessions": func() error { _, e := svc.Sessions(ctx, "", "acc2"); return e }(),
		"reply": func() error {
			tg, _ := svc.Session(context.Background(), "", "acc2", "s5")
			_, e := svc.Reply(ctx, tg, "m1")
			return e
		}(),
	} {
		if err == nil || err.Error() != want {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := svc.Sessions(ctx, "", "acc3"); err != nil {
		t.Fatal("agents in no group stay dispatchable", err)
	}
	if _, err := svc.Sessions(ctx, "", "accX"); err == nil || !strings.Contains(err.Error(), "不属于任何可调度的云 Agent") {
		t.Fatal(err)
	}
	if len(f.Sent()) != 0 {
		t.Fatal("sent past the allowlist")
	}
	a := &A2A{Svc: svc}
	if _, err := a.Card(ctx, Call{Agent: "grok1"}); err == nil || err.Error() != want {
		t.Fatal("a2a card", err)
	}
	if _, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "ok"}, ""); err != nil {
		t.Fatal(err)
	}
	svc.SetGroups(ctx, g.ID, nil)
	if list, _ := svc.Agents(ctx, ""); len(list) != 3 {
		t.Fatal("nil is every group again")
	}
}

func TestPanelWorkspaceShape(t *testing.T) {
	svc, f, _ := setup(t)
	groupFake(f)
	ctx := context.Background()
	g := svc.Store.Gateways()[0]
	v, err := svc.SetGroups(ctx, g.ID, []string{"g2"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	var out map[string]any
	json.Unmarshal(b, &out)
	groups := out["groups"].([]any)
	g1, g2 := groups[0].(map[string]any), groups[1].(map[string]any)
	if g1["allowed"] != false || g2["allowed"] != true || out["ok"] != true || out["ungrouped"].(map[string]any)["allowed"] != true || out["ungrouped"].(map[string]any)["agents"].([]any)[0].(map[string]any)["id"] != "dot1" {
		t.Fatal(string(b))
	}
	acc1 := g1["accounts"].([]any)[0].(map[string]any)
	q := acc1["quota"].([]any)[0].(map[string]any)
	if q["id"] != "daily" || q["percent"] != 25.0 || q["used"] != 30.0 || q["limit"] != 120.0 || q["unit"] != "token" || q["reset_at"] != 1798848000.0 {
		t.Fatal(acc1)
	}
	acc2 := g2["accounts"].([]any)[0].(map[string]any)
	if acc2["locked_remote"] != true || acc2["quota_error"] != "上游超时" || len(acc2["quota"].([]any)) != 0 {
		t.Fatal(acc2)
	}
	if out["quota_at"].(float64) == 0 || out["quota_error"] != nil {
		t.Fatal(string(b))
	}
	svc.PanelWorkspace(ctx, g.ID, false)
	if n := f.Calls("GET quota"); n != 1 {
		t.Fatal("quota must be cached", n)
	}
	svc.PanelWorkspace(ctx, g.ID, true)
	if n := f.Calls("GET quota"); n != 2 {
		t.Fatal("refresh must read again", n)
	}
}

func TestQuotaMeters(t *testing.T) {
	var raw any
	json.Unmarshal([]byte(`{"plan":{"poolUsed":50,"poolLimit":200,"periodEnd":1790000000},
		"limits":[{"used":3,"limit":10},{"used":3,"total":4}],
		"usedTokens":0,"limitTokens":0,"weeklyRatio":0.42,"sessionPercent":77,"spent":5,"budget":20}`), &raw)
	got := map[string]Meter{}
	for _, m := range normalizeMeters(raw) {
		got[m.ID] = m
	}
	want := map[string]Meter{
		"pool":    {ID: "pool", Label: "周期额度", Used: 50, Limit: 200, Unit: "token", Percent: 25, ResetAt: 1790000000},
		"used":    {ID: "used", Label: "额度", Used: 3, Limit: 10, Unit: "count", Percent: 30},
		"total":   {ID: "total", Label: "总额度", Used: 3, Limit: 4, Unit: "count", Percent: 75},
		"budget":  {ID: "budget", Label: "预算", Used: 5, Limit: 20, Unit: "count", Percent: 25},
		"weekly":  {ID: "weekly", Label: "使用率", Used: 42, Limit: 100, Unit: "percent", Percent: 42},
		"session": {ID: "session", Label: "使用率", Used: 77, Limit: 100, Unit: "percent", Percent: 77},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for k, w := range want {
		if got[k] != w {
			t.Fatalf("%s: %+v want %+v", k, got[k], w)
		}
	}
	rows := quotaRows([]obj{{"accountId": "a", "error": obj{"message": "boom"}}, {"accountId": "b", "quota": obj{"dailyUsed": 1.0, "dailyLimit": 2.0}}})
	if rows["a"].err != "boom" || len(rows["b"].meters) != 1 {
		t.Fatal(rows)
	}
}
