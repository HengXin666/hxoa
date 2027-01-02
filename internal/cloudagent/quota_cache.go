package cloudagent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Quota cache knobs; tests shorten them.
var (
	// QuotaMaxAge is the oldest quota reading counted fresh; a settled turn or a
	// status event on the account makes it stale sooner. A stale reading is
	// still answered at once by status while a background read replaces it.
	QuotaMaxAge = 60 * time.Second
	// PanelQuotaWait is how long a panel read waits for stale accounts
	// before answering with their last reading.
	PanelQuotaWait = 800 * time.Millisecond
	// QuotaRetry is how soon a failed background read of an account that
	// kept its older good reading is tried again.
	QuotaRetry = 10 * time.Second
	// QuotaSaveEvery bounds how often a gateway's readings are written to disk.
	QuotaSaveEvery = 10 * time.Second
	// QuotaWarmEvery is how often a running hub reads its allowed accounts'
	// quota in the background, so status finds a reading already there.
	QuotaWarmEvery = 5 * time.Minute
)

// QuotaParallel is how many per-account quota reads a gateway runs at once.
const QuotaParallel = 8

// QuotaPending is the quota error of an account with no reading yet, whose
// first read is still running.
const QuotaPending = "额度读取中"

type quotaEntry struct {
	q     accountQuota
	at    time.Time // when it was read
	stale bool      // an event moved it since, or it was read back from disk
	tried time.Time // last failed read that kept this older good reading
}

func (e *quotaEntry) fresh() bool {
	return e != nil && !e.stale && time.Since(e.at) < QuotaMaxAge
}

func (q accountQuota) good() bool { return q.err == "" && len(q.meters) > 0 }

// quotaBook is one gateway's quota readings by account: the whole /quota
// once, then /accounts/{id}/quota for accounts gone stale. It is kept on
// disk so a restart starts with the last readings.
type quotaBook struct {
	mu      sync.Mutex
	rows    map[string]*quotaEntry
	marks   map[string]int // bumps when an account goes stale; a read started before keeps it stale
	err     string         // of the last whole read
	flights map[string]chan struct{}
	sem     chan struct{} // bounds background per-account reads

	path     string // "" keeps nothing on disk
	dirty    bool
	closed   bool
	saveT    *time.Timer
	lastSave time.Time
	saveMu   sync.Mutex // one write at a time
}

// quotaView is what one read found: rows for the accounts asked, each
// reading's time, the oldest reading's time.
type quotaView struct {
	rows map[string]accountQuota
	ats  map[string]time.Time
	at   time.Time
	err  string
}

// quotaFile is a gateway's quota readings in the data dir.
func quotaFile(dir, gw string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "cloud-quota-"+filepath.Base(gw)+".json")
}

// quotas is the gateway's book, read back from disk the first time.
func (s *Service) quotas(g Gateway) *quotaBook {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.quota[g.ID]
	if b == nil {
		b = newQuotaBook(quotaFile(s.dir, g.ID))
		select {
		case <-s.closed:
			b.closed = true
		default:
		}
		s.quota[g.ID] = b
	}
	return b
}

func newQuotaBook(path string) *quotaBook {
	b := &quotaBook{rows: map[string]*quotaEntry{}, marks: map[string]int{}, flights: map[string]chan struct{}{},
		sem: make(chan struct{}, QuotaParallel), path: path}
	b.load()
	return b
}

type quotaDisk struct {
	Rows map[string]quotaDiskRow `json:"rows"`
}

type quotaDiskRow struct {
	Meters []Meter `json:"meters"`
	At     int64   `json:"at"` // unix seconds
}

// load reads the file back; its readings count as stale, so they answer at
// once and are read again in the background.
func (b *quotaBook) load() {
	if b.path == "" {
		return
	}
	raw, err := os.ReadFile(b.path)
	if err != nil {
		return
	}
	var f quotaDisk
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	for id, r := range f.Rows {
		if id == "" || len(r.Meters) == 0 {
			continue
		}
		b.rows[id] = &quotaEntry{q: accountQuota{meters: r.Meters}, at: time.Unix(r.At, 0), stale: true}
	}
}

// changedLocked schedules a write, at most one per QuotaSaveEvery; the caller holds b.mu.
func (b *quotaBook) changedLocked() {
	if b.path == "" || b.closed {
		return
	}
	b.dirty = true
	if b.saveT != nil {
		return
	}
	b.saveT = time.AfterFunc(max(0, QuotaSaveEvery-time.Since(b.lastSave)), func() { b.save(false) })
}

// save writes the good readings; final is Close's flush, after which nothing is written.
func (b *quotaBook) save(final bool) {
	b.saveMu.Lock()
	defer b.saveMu.Unlock()
	b.mu.Lock()
	if b.closed && !final || b.path == "" {
		b.mu.Unlock()
		return
	}
	if final {
		b.closed = true
		if b.saveT != nil {
			b.saveT.Stop()
		}
	}
	b.saveT = nil
	if !b.dirty {
		b.mu.Unlock()
		return
	}
	b.dirty, b.lastSave = false, time.Now()
	f := quotaDisk{Rows: map[string]quotaDiskRow{}}
	for id, e := range b.rows {
		if e.q.good() {
			f.Rows[id] = quotaDiskRow{Meters: e.q.meters, At: e.at.Unix()}
		}
	}
	b.mu.Unlock()
	raw, err := json.Marshal(f)
	if err == nil {
		err = writeAtomic(b.path, raw)
	}
	if err != nil {
		b.mu.Lock()
		b.dirty = true // the next change tries again
		b.mu.Unlock()
	}
}

// close flushes the readings and stops writing.
func (b *quotaBook) close() { b.save(true) }

// writeAtomic writes path through a temp file in its dir, mode 0600.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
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
			e.stale = true
			e.tried = time.Time{}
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

// refresh reads account id again in the background unless a read of it is
// running, at most QuotaParallel per gateway at once; the channel closes
// when that read ends. ctx ending drops a read still queued.
func (b *quotaBook) refresh(ctx context.Context, c *Client, id string, mark int) <-chan struct{} {
	b.mu.Lock()
	if ch := b.flights[id]; ch != nil {
		b.mu.Unlock()
		return ch
	}
	ch := make(chan struct{})
	b.flights[id] = ch
	b.mu.Unlock()
	go func() {
		defer func() {
			b.mu.Lock()
			delete(b.flights, id)
			b.mu.Unlock()
			close(ch)
		}()
		select {
		case b.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-b.sem }()
		if !b.fresh(id) { // a read that just ended may have fetched it
			b.fetchOne(ctx, c, id, mark)
		}
	}()
	return ch
}

// dueLocked reports an account a background read should refresh: never
// read, stale or older than QuotaMaxAge, and not a failure retried within
// QuotaRetry. The caller holds b.mu.
func (b *quotaBook) dueLocked(id string) bool {
	e := b.rows[id]
	return e == nil || !e.fresh() && time.Since(e.tried) >= QuotaRetry
}

// warm refreshes the stale accounts of ids in the background; ctx ending
// (the hub closing) drops what is still queued or running.
func (b *quotaBook) warm(ctx context.Context, c *Client, ids []string) {
	b.mu.Lock()
	marks := map[string]int{}
	var due []string
	for _, id := range ids {
		if _, dup := marks[id]; !dup && b.dueLocked(id) {
			due = append(due, id)
		}
		marks[id] = b.marks[id]
	}
	b.mu.Unlock()
	for _, id := range due {
		b.refresh(ctx, c, id, marks[id])
	}
}

// read answers the accounts ids, fetching what is missing, stale or older
// than QuotaMaxAge before it answers; refresh reads everything again.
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
		if !b.rows[id].fresh() {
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
		// stale accounts refresh in the background; the panel waits at most
		// PanelQuotaWait for them and otherwise shows the last reading
		bg := context.WithoutCancel(ctx)
		var waits []<-chan struct{}
		for _, id := range need {
			waits = append(waits, b.refresh(bg, c, id, marks[id]))
		}
		t := time.NewTimer(PanelQuotaWait)
		defer t.Stop()
	wait:
		for _, ch := range waits {
			select {
			case <-ch:
			case <-t.C:
				break wait
			case <-ctx.Done():
				break wait
			}
		}
	}
	return b.view(seen)
}

// readEach answers at once with every reading the book has, whatever its
// age; the stale ones are read again in the background for the next call.
// Only an account never read is waited for, until ctx ends.
func (b *quotaBook) readEach(ctx context.Context, c *Client, ids []string) quotaView {
	bg := context.WithoutCancel(ctx)
	b.mu.Lock()
	seen := map[string]bool{}
	type job struct {
		id   string
		mark int
		wait bool
	}
	var jobs []job
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if b.dueLocked(id) {
			jobs = append(jobs, job{id, b.marks[id], b.rows[id] == nil})
		}
	}
	b.mu.Unlock()
	var waits []<-chan struct{}
	for _, j := range jobs {
		if ch := b.refresh(bg, c, j.id, j.mark); j.wait {
			waits = append(waits, ch)
		}
	}
wait:
	for _, ch := range waits {
		select {
		case <-ch:
		case <-ctx.Done():
			break wait
		}
	}
	v := b.view(seen)
	v.err = "" // a whole read's error is the panel's, not these accounts'
	return v
}

// view is the book's readings of ids.
func (b *quotaBook) view(ids map[string]bool) quotaView {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := quotaView{rows: map[string]accountQuota{}, ats: map[string]time.Time{}, err: b.err}
	for id := range ids {
		if e := b.rows[id]; e != nil {
			out.rows[id] = e.q
			out.ats[id] = e.at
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

func (b *quotaBook) empty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.rows) == 0
}

func (b *quotaBook) fresh(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rows[id].fresh()
}

// putLocked stores a reading; one taken before the account went stale stays
// stale. An error never replaces a good reading: that one is kept, with its
// own time, and tried again after QuotaRetry.
func (b *quotaBook) putLocked(id string, q accountQuota, mark int) {
	now := time.Now()
	if old := b.rows[id]; q.err != "" && old != nil && old.q.good() {
		old.tried = now
		return
	}
	b.rows[id] = &quotaEntry{q: q, at: now, stale: b.marks[id] != mark}
	b.changedLocked()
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
	if err != nil && ctx.Err() != nil {
		return // given up (the hub closed): not the account's answer
	}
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
