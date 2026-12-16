package server

import (
	"context"
	"errors"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

func TestRollup(t *testing.T) {
	at := time.Now()
	items := []rollupItem{
		{Name: "test", Status: "COMPLETED", Conclusion: "SUCCESS"},
		{Name: "lint", Status: "COMPLETED", Conclusion: "FAILURE", DetailsURL: "https://github.com/o/r/actions/runs/1"},
		{Name: "docs", Status: "COMPLETED", Conclusion: "SKIPPED"},
		{Name: "e2e", Status: "IN_PROGRESS"},
		{Context: "ci/legacy", State: "SUCCESS"},
	}
	c := rollup("o/r", 7, items, at)
	if c.Pass != 2 || c.Fail != 1 || c.Pending != 1 || c.Skip != 1 || c.State != "fail" || c.URL != "https://github.com/o/r/actions/runs/1" {
		t.Fatalf("got %+v", c)
	}
	if c := rollup("o/r", 7, items[3:4], at); c.State != "pending" || c.URL != "https://github.com/o/r/pull/7/checks" {
		t.Fatalf("pending: %+v", c)
	}
	if c := rollup("o/r", 7, nil, at); c.State != "none" {
		t.Fatalf("empty: %+v", c)
	}
	if n := ciNext(ActCI{State: "pending"}, "OPEN", at); n.Sub(at) != ciPendingTTL {
		t.Fatalf("pending polls every minute, got %v", n.Sub(at))
	}
	if n := ciNext(ActCI{State: "pass"}, "MERGED", at); !n.IsZero() {
		t.Fatal("finished checks of a merged PR are never asked again")
	}
	if ciBackoff(1) != 2*time.Minute || ciBackoff(3) != 8*time.Minute || ciBackoff(9) != ciRetryMax {
		t.Fatal("backoff doubles up to the cap")
	}
}

func waitIdle(g *ghLinks) {
	for i := 0; i < 200; i++ {
		g.mu.Lock()
		n := len(g.busy)
		g.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLaneCI(t *testing.T) {
	g := newGhLinks()
	var calls atomic.Int32
	g.run = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		calls.Add(1)
		return []byte(`{"state":"MERGED","statusCheckRollup":[{"name":"go","status":"COMPLETED","conclusion":"SUCCESS"}]}`), nil
	}
	v := AgentActivity{Links: []ActLink{{Repo: "o/r", Num: 3, Kind: "issue"}, {Repo: "o/r", Num: 4, Kind: "pr", State: "merged"}}}
	now := time.Now()
	if c := g.ci(v, now); c != nil {
		t.Fatalf("first look has no answer yet: %+v", c)
	}
	waitIdle(g)
	c := g.ci(v, now)
	if c == nil || c.Num != 4 || c.State != "pass" || c.Pass != 1 || c.Inferred {
		t.Fatalf("got %+v", c)
	}
	waitIdle(g)
	g.ci(v, now.Add(time.Hour))
	waitIdle(g)
	if calls.Load() != 1 {
		t.Fatalf("finished checks of a merged PR were asked %d times", calls.Load())
	}
}

func TestLaneCIInferredWithoutGh(t *testing.T) {
	g := newGhLinks()
	g.run = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		return nil, &exec.Error{Name: "gh", Err: exec.ErrNotFound}
	}
	if !errors.Is(&exec.Error{Name: "gh", Err: exec.ErrNotFound}, exec.ErrNotFound) {
		t.Fatal("exec.Error wraps ErrNotFound")
	}
	v := AgentActivity{State: stateWorking, Phases: []ActPhase{{Phase: phShip}}, Links: []ActLink{{Repo: "o/r", Num: 4, Kind: "pr", State: "open"}}}
	g.ci(v, time.Now())
	waitIdle(g)
	c := g.ci(v, time.Now())
	if c == nil || !c.Inferred || c.State != "pending" {
		t.Fatalf("got %+v", c)
	}
}
