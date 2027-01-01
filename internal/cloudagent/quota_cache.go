package cloudagent

import (
	"context"
	"sync"
	"time"
)

// QuotaMaxAge is the oldest quota reading a read reuses; a settled turn or a
// status event on the account makes it stale sooner.
var QuotaMaxAge = 60 * time.Second

type quotaEntry struct {
	q  accountQuota
	at time.Time
}

// quotaBook is one gateway's quota readings by account, read lazily: the
// whole /quota once, then /accounts/{id}/quota for accounts gone stale.
type quotaBook struct {
	mu      sync.Mutex
	rows    map[string]*quotaEntry
	marks   map[string]int // bumps when an account goes stale; a read started before keeps it stale
	err     string         // of the last whole read
	flights map[string]chan struct{}
}

// quotaView is what one read found: rows for the accounts asked, the oldest reading's time.
type quotaView struct {
	rows map[string]accountQuota
	at   time.Time
	err  string
}

// quotas is the gateway's book.
func (s *Service) quotas(g Gateway) *quotaBook {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.quota[g.ID]
	if b == nil {
		b = &quotaBook{rows: map[string]*quotaEntry{}, marks: map[string]int{}, flights: map[string]chan struct{}{}}
		s.quota[g.ID] = b
	}
	return b
}

// quotaStale marks accounts of gateway gw for a fresh read.
func (s *Service) quotaStale(gw string, accounts ...string) {
	s.mu.Lock()
	b := s.quota[gw]
	s.mu.Unlock()
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range accounts {
		if e := b.rows[a]; e != nil {
			e.at = time.Time{}
		}
		b.marks[a]++
	}
}

// once runs fn for key unless a call for key is running, then waits for that one.
func (b *quotaBook) once(ctx context.Context, key string, fn func()) {
	b.mu.Lock()
	if ch := b.flights[key]; ch != nil {
		b.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		return
	}
	ch := make(chan struct{})
	b.flights[key] = ch
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.flights, key)
		b.mu.Unlock()
		close(ch)
	}()
	fn()
}

// read answers the accounts ids, fetching what is missing, stale or older
// than QuotaMaxAge; refresh reads everything again.
func (b *quotaBook) read(ctx context.Context, c *Client, ids []string, refresh bool) quotaView {
	b.mu.Lock()
	whole := refresh || len(b.rows) == 0
	var need []string
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if e := b.rows[id]; e == nil || time.Since(e.at) >= QuotaMaxAge {
			need = append(need, id)
		}
	}
	marks := map[string]int{}
	for k, v := range b.marks {
		marks[k] = v
	}
	b.mu.Unlock()
	if whole {
		b.once(ctx, "*", func() {
			if refresh || b.empty() {
				b.fetchAll(ctx, c, marks)
			}
		})
	} else {
		var wg sync.WaitGroup
		for _, id := range need {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				b.once(ctx, id, func() {
					if !b.fresh(id) { // a read that just ended may have fetched it
						b.fetchOne(ctx, c, id, marks[id])
					}
				})
			}(id)
		}
		wg.Wait()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := quotaView{rows: map[string]accountQuota{}, err: b.err}
	for id := range seen {
		if e := b.rows[id]; e != nil {
			out.rows[id] = e.q
			if at := e.at; !at.IsZero() && (out.at.IsZero() || at.Before(out.at)) {
				out.at = at
			}
		}
	}
	if len(out.rows) > 0 && out.at.IsZero() {
		out.at = time.Now()
	}
	return out
}

// readEach is read that fetches each missing or stale account on its own,
// at most 8 at a time, and gives up waiting when ctx ends.
func (b *quotaBook) readEach(ctx context.Context, c *Client, ids []string) quotaView {
	b.mu.Lock()
	var need []string
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if e := b.rows[id]; e == nil || time.Since(e.at) >= QuotaMaxAge {
			need = append(need, id)
		}
	}
	marks := map[string]int{}
	for k, v := range b.marks {
		marks[k] = v
	}
	b.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for _, id := range need {
			wg.Add(1)
			sem <- struct{}{}
			go func(id string) {
				defer func() { <-sem; wg.Done() }()
				b.once(context.WithoutCancel(ctx), id, func() {
					if !b.fresh(id) {
						b.fetchOne(context.WithoutCancel(ctx), c, id, marks[id])
					}
				})
			}(id)
		}
		wg.Wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := quotaView{rows: map[string]accountQuota{}}
	for id := range seen {
		if e := b.rows[id]; e != nil {
			out.rows[id] = e.q
		}
	}
	return out
}

func (b *quotaBook) empty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.rows) == 0
}

func (b *quotaBook) fresh(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.rows[id]
	return e != nil && !e.at.IsZero() && time.Since(e.at) < QuotaMaxAge
}

// putLocked stores a reading; one taken before the account went stale stays stale.
func (b *quotaBook) putLocked(id string, q accountQuota, mark int) {
	at := time.Now()
	if b.marks[id] != mark {
		at = time.Time{}
	}
	b.rows[id] = &quotaEntry{q: q, at: at}
}

func (b *quotaBook) fetchAll(ctx context.Context, c *Client, marks map[string]int) {
	rows, err := c.Quota(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.err = "额度读取失败: " + err.Error()
		return
	}
	b.err = ""
	for id, q := range quotaRows(rows) {
		b.putLocked(id, q, marks[id])
	}
}

func (b *quotaBook) fetchOne(ctx context.Context, c *Client, id string, mark int) {
	raw, err := c.AccountQuota(ctx, id)
	q := accountQuota{meters: []Meter{}}
	if err != nil {
		q.err = err.Error()
	} else {
		q.meters = normalizeMeters(raw)
	}
	b.mu.Lock()
	b.putLocked(id, q, mark)
	b.mu.Unlock()
}
