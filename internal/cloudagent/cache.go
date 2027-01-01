package cloudagent

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// CacheDepth is how many newest messages a session's cache holds.
const CacheDepth = 200

// maxSessions caps the cached sessions of one gateway.
const maxSessions = 500

// ProjectsTTL is how long an account's session list is reused.
var ProjectsTTL = 15 * time.Second

// sessEntry is one session's newest messages, in order. It is fresh while the
// stream that kept it current since its fill is still the same connection.
type sessEntry struct {
	list    []entry
	fresh   bool
	gen     int
	fetched time.Time // last upstream read
	used    time.Time
	filling bool
	buf     []entry // events that came during a fill, applied on top of it
}

func (e *sessEntry) put(x entry) {
	if x.seen.IsZero() {
		x.seen = time.Now()
	}
	if e.filling {
		e.buf = append(e.buf, x)
		return
	}
	e.list = upsert(e.list, x)
}

func (e *sessEntry) has(id string) bool {
	for _, x := range e.list {
		if x.msg.ID == id {
			return true
		}
	}
	for _, x := range e.buf {
		if x.msg.ID == id {
			return true
		}
	}
	return false
}

// flight is one upstream read others wait on.
type flight struct {
	done chan struct{}
	list []entry
	rows []obj
	err  error
}

type projCache struct {
	rows []obj
	at   time.Time
}

// canon drops the hark_ prefix BotArk's events put on ids its reads return bare.
func canon(id string) string { return strings.TrimPrefix(id, "hark_") }

func accountOf(key string) string {
	a, _, _ := strings.Cut(key, "/")
	return a
}

// upsert puts x in list by id: a new id goes last, a known one is replaced,
// except that a stale running delta never reopens a finished reply.
//
// A send's stand-in (local) never replaces anything. BotArk's Hark send
// answers with the id of the reply, and echoes the sent message under that
// id as a user message: when the reply arrives with the same id, the user
// entry stays, as a stand-in, with the reply right after it; an echo after
// the reply is dropped. A new assistant message ends any earlier one still
// streaming: BotArk does not always send the last delta of a message when
// the agent moves on to the next.
func upsert(list []entry, x entry) []entry {
	real, ph := -1, -1
	for i := range list {
		if list[i].msg.ID != x.msg.ID {
			continue
		}
		if list[i].local {
			ph = i
		} else if real < 0 {
			real = i
		}
	}
	switch {
	case x.local && (real >= 0 || ph >= 0):
		return list
	case x.local:
		return capped(append(list, x))
	case real >= 0 && list[real].msg.Role != x.msg.Role:
		if list[real].msg.Role == "assistant" {
			return list
		}
		list[real].local = true
		return capped(insertAt(endStreams(list, x), real+1, x))
	case real >= 0:
		old := list[real]
		if x.delta && x.busy && !old.busy && old.msg.Role == "assistant" {
			return list
		}
		if x.msg.CreatedAt == 0 {
			x.msg.CreatedAt = old.msg.CreatedAt
		}
		if len(x.msg.Tools) == 0 && len(old.msg.Tools) > 0 {
			x.msg.Tools = settleTools(old.msg.Tools, x.busy)
		}
		if !old.seen.IsZero() && (x.seen.IsZero() || x.msg.Text == old.msg.Text && x.busy == old.busy && len(x.msg.Tools) == len(old.msg.Tools)) {
			x.seen = old.seen
		}
		list[real] = x
		return list
	case ph >= 0 && x.msg.Role == "user":
		list[ph] = x
		return list
	case ph >= 0:
		list[ph].seen = x.seen
		return capped(insertAt(endStreams(list, x), ph+1, x))
	}
	return capped(append(endStreams(list, x), x))
}

// endStreams settles the still-streaming messages a new assistant message x follows.
func endStreams(list []entry, x entry) []entry {
	if x.msg.Role != "assistant" {
		return list
	}
	for i := range list {
		if e := &list[i]; e.delta && e.busy && e.msg.Role == "assistant" && e.msg.ID != x.msg.ID {
			e.busy = false
			e.msg.Tools = settleTools(e.msg.Tools, false)
		}
	}
	return list
}

func insertAt(list []entry, i int, x entry) []entry {
	return append(list[:i:i], append([]entry{x}, list[i:]...)...)
}

func capped(list []entry) []entry {
	if len(list) > CacheDepth {
		list = list[len(list)-CacheDepth:]
	}
	return list
}

// visible is list as a log shows it: a stand-in whose id BotArk gave to the
// reply shows as the sent message with no id (BotArk's events never carry
// its own).
func visible(list []entry) []entry {
	real := map[string]bool{}
	for _, e := range list {
		if !e.local {
			real[e.msg.ID] = true
		}
	}
	out := make([]entry, 0, len(list))
	for _, e := range list {
		if e.local && real[e.msg.ID] {
			e.msg.ID = ""
		}
		out = append(out, e)
	}
	return out
}

func settleTools(in []proto.CloudTool, busy bool) []proto.CloudTool {
	out := append([]proto.CloudTool(nil), in...)
	if !busy {
		for i := range out {
			if out[i].Status == "running" {
				out[i].Status = "done"
			}
		}
	}
	return out
}

// stamp dates what a read brought: as before when the cache had it unchanged,
// now when it is new or changed since, and by its own time on a first read.
func stamp(list, was []entry, now time.Time) {
	old := map[string]entry{}
	for _, e := range was {
		if !e.local {
			old[e.msg.ID] = e
		}
	}
	for i := range list {
		e := &list[i]
		if o, ok := old[e.msg.ID]; ok && o.msg.Text == e.msg.Text && o.busy == e.busy {
			e.seen = o.seen
		} else if len(was) > 0 {
			e.seen = now
		} else if e.msg.CreatedAt > 0 {
			e.seen = time.UnixMilli(e.msg.CreatedAt)
		}
	}
}

// deltaEntry is a message_delta (full text so far) as an assistant message.
func deltaEntry(d obj) entry {
	e := normalize(obj{"id": str(d["messageId"]), "role": "assistant", "text": d["text"], "toolCalls": d["tools"]})
	if d["done"] == true {
		e.busy = false
		e.msg.Tools = settleTools(e.msg.Tools, false)
	} else {
		e.busy = true
	}
	e.delta = true
	return e
}

func clone(list []entry) []entry { return append([]entry(nil), list...) }

// freshLocked reports an entry the stream keeps current; the caller holds h.mu.
func (h *hub) freshLocked(e *sessEntry) bool { return e.fresh && e.gen == h.gen && h.upLocked() }

// messages reads a session through the cache: a fresh entry is answered as
// is; otherwise one upstream read, shared by concurrent callers and, while
// the stream is down, at most one per MinInterval.
func (h *hub) messages(ctx context.Context, account, session string) ([]entry, error) {
	h.use(ctx)
	k := account + "/" + session
	now := time.Now()
	h.mu.Lock()
	e := h.sess[k]
	if e != nil {
		e.used = now
		if h.freshLocked(e) || !h.upLocked() && !e.fetched.IsZero() && now.Sub(e.fetched) < MinInterval {
			h.stats.Hits++
			out := clone(e.list)
			h.mu.Unlock()
			return out, nil
		}
	}
	if f := h.flights[k]; f != nil {
		h.stats.Shared++
		h.mu.Unlock()
		return h.await(ctx, f)
	}
	f := &flight{done: make(chan struct{})}
	h.flights[k] = f
	if e == nil {
		e = &sessEntry{used: now}
		h.sess[k] = e
		h.evictLocked()
	}
	e.filling, e.buf = true, nil
	gen, up := h.gen, h.upLocked()
	h.stats.Misses++
	h.stats.Upstream["messages"]++
	h.mu.Unlock()

	cx, cancel := context.WithTimeout(context.WithoutCancel(ctx), Timeout)
	rows, err := h.client().Messages(cx, account, session, CacheDepth)
	cancel()

	h.mu.Lock()
	e.filling = false
	if err == nil {
		list := order(normalizeAll(rows))
		stamp(list, e.list, time.Now())
		for _, x := range e.buf {
			list = upsert(list, x)
		}
		e.list, e.fetched, e.gen = list, time.Now(), h.gen
		e.fresh = up && gen == h.gen && h.upLocked()
		f.list = clone(list)
		h.notifyLocked()
	}
	e.buf = nil
	f.err = err
	delete(h.flights, k)
	close(f.done)
	h.mu.Unlock()
	if err == nil {
		h.svc.settle(h, k)
	}
	return clone(f.list), err
}

func (h *hub) await(ctx context.Context, f *flight) ([]entry, error) {
	select {
	case <-f.done:
		return clone(f.list), f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// cached is a session's list as the cache holds it, without any upstream read.
func (h *hub) cached(k string) ([]entry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.sess[k]
	if e == nil {
		return nil, false
	}
	return clone(e.list), h.freshLocked(e)
}

func (h *hub) evictLocked() {
	for len(h.sess) > maxSessions {
		var oldK string
		var old time.Time
		for k, e := range h.sess {
			if e.filling || h.svc.pend.hasSession(h.g.ID, k) {
				continue
			}
			if oldK == "" || e.used.Before(old) {
				oldK, old = k, e.used
			}
		}
		if oldK == "" {
			return
		}
		delete(h.sess, oldK)
	}
}

// mark is where a message about to be sent goes in the session's list; it
// also notes the send so its announcement can be placed. done ends the note.
func (h *hub) mark(k string) (int, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	acc := accountOf(k)
	h.sending[acc] = append(h.sending[acc], k)
	var once sync.Once
	done := func() { once.Do(func() { h.unsend(acc, k) }) }
	if e := h.sess[k]; e != nil && !e.filling {
		return len(e.list), done
	}
	return -1, done
}

func (h *hub) unsend(acc, k string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, x := range h.sending[acc] {
		if x == k {
			h.sending[acc] = append(h.sending[acc][:i:i], h.sending[acc][i+1:]...)
			break
		}
	}
	if len(h.sending[acc]) == 0 {
		delete(h.sending, acc)
	}
}

// sent records our own message at mark, before anything that came during the send.
func (h *hub) sent(k, id, text string, mark int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.sess[k]
	if e == nil || id == "" || e.has(id) {
		return
	}
	x := entry{msg: proto.CloudMessage{ID: id, Role: "user", Text: Redact(text)}, local: true, seen: time.Now()} // redacted like what upstream reads give
	if e.filling {
		e.buf = append(e.buf, x)
		return
	}
	if mark < 0 || mark > len(e.list) {
		mark = len(e.list)
	}
	e.list = insertAt(e.list, mark, x)
	h.notifyLocked()
}

// created starts the cache of a session that was just made, and so is empty.
func (h *hub) created(account, session string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := account + "/" + session
	h.sess[k] = &sessEntry{fresh: h.upLocked(), gen: h.gen, fetched: time.Now(), used: time.Now()}
	delete(h.projects, "projects:"+account)
	h.evictLocked()
}

// botList is the snapshot's bots while the stream has one, else /bots at most once per MinInterval.
func (h *hub) botList(ctx context.Context) ([]obj, error) {
	h.use(ctx)
	h.mu.Lock()
	if h.upLocked() && h.bots != nil {
		h.stats.Hits++
		out := append([]obj(nil), h.bots...)
		h.mu.Unlock()
		return out, nil
	}
	h.mu.Unlock()
	return h.shared(ctx, "bots", MinInterval, func(cx context.Context) ([]obj, error) { return h.client().Bots(cx) })
}

// groupList is the snapshot's groups while the stream has one, else /workspace/groups at most once per MinInterval.
func (h *hub) groupList(ctx context.Context) ([]obj, error) {
	h.mu.Lock()
	if h.upLocked() && h.bots != nil {
		out := append([]obj(nil), h.groups...)
		h.mu.Unlock()
		return out, nil
	}
	h.mu.Unlock()
	return h.shared(ctx, "groups", MinInterval, func(cx context.Context) ([]obj, error) { return h.client().Groups(cx) })
}

// projectList is an account's sessions, reused for ProjectsTTL.
func (h *hub) projectList(ctx context.Context, account string) ([]obj, error) {
	return h.shared(ctx, "projects:"+account, ProjectsTTL, func(cx context.Context) ([]obj, error) { return h.client().Projects(cx, account) })
}

// shared runs one upstream read per key at a time and keeps its answer for ttl.
func (h *hub) shared(ctx context.Context, key string, ttl time.Duration, fn func(context.Context) ([]obj, error)) ([]obj, error) {
	h.mu.Lock()
	if p, ok := h.projects[key]; ok && time.Since(p.at) < ttl {
		h.stats.Hits++
		h.mu.Unlock()
		return p.rows, nil
	}
	if f := h.flights[key]; f != nil {
		h.stats.Shared++
		h.mu.Unlock()
		select {
		case <-f.done:
			return f.rows, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	h.flights[key] = f
	h.stats.Misses++
	h.stats.Upstream[strings.SplitN(key, ":", 2)[0]]++
	h.mu.Unlock()
	cx, cancel := context.WithTimeout(context.WithoutCancel(ctx), Timeout)
	f.rows, f.err = fn(cx)
	cancel()
	h.mu.Lock()
	if f.err == nil {
		h.projects[key] = projCache{f.rows, time.Now()}
	}
	delete(h.flights, key)
	close(f.done)
	h.mu.Unlock()
	return f.rows, f.err
}

// lockedAccounts ports BotArk's isAccountLockedForRemote over a snapshot.
func lockedAccounts(s obj) map[string]bool {
	accounts := asObj(s["accounts"])
	handle := func(a obj) string { return strings.ToLower(firstStr(a, "handle", "displayName")) }
	handles := map[string]bool{}
	for _, h := range asSlice(s["localLocks"]) {
		if v, _ := h.(string); strings.TrimSpace(v) != "" {
			handles[strings.ToLower(strings.TrimSpace(v))] = true
		}
	}
	for id, a := range accounts {
		if o := asObj(a); o["localLocked"] == true {
			h := handle(o)
			if h == "" {
				h = strings.ToLower(id)
			}
			handles[h] = true
		}
	}
	groups := objs(s["groups"])
	lockedG := map[string]bool{}
	for _, g := range groups {
		if g["localLocked"] == true {
			lockedG[str(g["id"])] = true
		}
	}
	for grew := true; grew; {
		grew = false
		for _, g := range groups {
			if p := str(g["parentId"]); p != "" && lockedG[p] && !lockedG[str(g["id"])] {
				lockedG[str(g["id"])], grew = true, true
			}
		}
	}
	for _, b := range objs(s["bots"]) {
		if b["localLocked"] == true || lockedG[str(b["groupId"])] {
			if h := handle(asObj(accounts[str(b["activeAccountId"])])); h != "" {
				handles[h] = true
			}
		}
	}
	out := map[string]bool{}
	for id, a := range accounts {
		o := asObj(a)
		if o["localLocked"] == true || handle(o) != "" && handles[handle(o)] {
			out[id] = true
		}
	}
	return out
}

func asSlice(v any) []any {
	a, _ := v.([]any)
	return a
}

func sortAccounts(a []proto.CloudAccount) {
	sort.Slice(a, func(i, j int) bool { return a[i].ID < a[j].ID })
}
