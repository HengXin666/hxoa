package ghpool

import (
	"net/http"
	"testing"
	"time"
)

func testPool(now time.Time, members ...Member) *Pool {
	p := &Pool{Now: func() time.Time { return now }}
	p.Set(members)
	return p
}

func used(n int, reset time.Time) Usage {
	return Usage{Limit: 5000, Remaining: 5000 - n, Reset: reset}
}

func TestPickLeastWeightedLoad(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	later := now.Add(30 * time.Minute)
	p := testPool(now, Member{Name: "app:a"}, Member{Name: "app:b"}, Member{Name: "owner", Reserve: 0.2})
	p.Record("app:a", Core, used(3000, later))
	p.Record("app:b", Core, used(1000, later))
	p.Record("owner", Core, used(900, later)) // 900 of a usable 4000 is 22.5%, more than b's 20%
	if got, _ := p.Pick(Core, nil); got != "app:b" {
		t.Fatalf("least loaded is b, got %s", got)
	}
	p.Record("app:b", Core, used(1200, later)) // b 24% > owner 22.5%
	if got, _ := p.Pick(Core, nil); got != "owner" {
		t.Fatalf("owner within its share, got %s", got)
	}
	if got, _ := p.Pick(GraphQL, nil); got != "app:a" {
		t.Fatalf("graphql is counted apart, unread buckets are empty and ties go first: %s", got)
	}
}

func TestOwnerKeepsItsReserve(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	later := now.Add(time.Minute)
	p := testPool(now, Member{Name: "app:a"}, Member{Name: "owner", Reserve: 0.2})
	p.Record("app:a", Core, used(4990, later))
	p.Record("owner", Core, used(4000, later)) // the usable 80% is spent; the last 1000 are the owner's
	if got, ok := p.Pick(Core, nil); !ok || got != "app:a" {
		t.Fatalf("an almost spent App still beats an owner at its reserve: %s %v", got, ok)
	}
	p.Record("app:a", Core, used(5000, later))
	if got, ok := p.Pick(Core, nil); ok {
		t.Fatalf("nothing left in the pool should say so, got %s", got)
	}
}

func TestWeightAndReset(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	p := testPool(now, Member{Name: "app:a", Weight: 3}, Member{Name: "app:b"})
	p.Record("app:a", Core, used(1000, now.Add(time.Hour)))
	p.Record("app:b", Core, used(2000, now.Add(time.Hour)))
	if got, _ := p.Pick(Core, nil); got != "app:b" {
		t.Fatalf("a's weight 3 makes 20%% count as 60%%: %s", got)
	}
	p.Record("app:b", Core, used(4999, now)) // reset reached: b is empty again
	if got, _ := p.Pick(Core, nil); got != "app:b" {
		t.Fatalf("past reset the bucket is empty: %s", got)
	}
}

func TestAllowedAndObserve(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	p := testPool(now, Member{Name: "app:a"}, Member{Name: "app:b"})
	if got, _ := p.Pick(Core, func(n string) bool { return n == "app:b" }); got != "app:b" {
		t.Fatalf("only members that reach the repo: %s", got)
	}
	h := http.Header{}
	h.Set("X-RateLimit-Limit", "5000")
	h.Set("X-RateLimit-Remaining", "100")
	h.Set("X-RateLimit-Reset", "1003600")
	h.Set("X-RateLimit-Resource", "graphql")
	p.Observe("app:a", h)
	if got, _ := p.Pick(GraphQL, nil); got != "app:b" {
		t.Fatalf("headers update the graphql bucket: %s", got)
	}
	if s := p.Stale(Core, time.Minute); len(s) != 2 {
		t.Fatalf("core was never read: %v", s)
	}
	if s := p.Stale(GraphQL, time.Minute); len(s) != 1 || s[0] != "app:b" {
		t.Fatalf("stale graphql: %v", s)
	}
	p.Set([]Member{{Name: "app:a"}})
	if r := p.Rows(); len(r) != 1 || r[0].Usage[GraphQL].Remaining != 100 {
		t.Fatalf("Set keeps the readings of members that stay: %+v", r)
	}
}
