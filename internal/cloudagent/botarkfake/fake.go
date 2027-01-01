// Package botarkfake is a small in-memory BotArk REST v1 for tests and smoke
// runs: the REST routes hxoad uses, the /api/v1/events SSE stream with ids and
// Last-Event-ID replay, and knobs to drop events, lose the replay history,
// kill streams, lock an account and count upstream calls per route.
// Replies move one step per Step (or per AutoStep tick), never on reads.
package botarkfake

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type obj = map[string]any

// Fake is the server; set fields before serving.
type Fake struct {
	Token    string
	Bots     []obj
	Accounts map[string]obj
	Groups   []obj
	// Quota is each account's raw quota answer; a string is its error.
	Quota map[string]any
	// QuotaPerReply is added to an account's dailyUsed when a reply completes.
	QuotaPerReply float64
	HasStop       bool
	// Reply gives the successive states of the reply to text; nil is a
	// running tool, then "echo: <last line>".
	Reply func(text string) []obj
	// AutoStep, when set before Start, steps every reply on a timer.
	AutoStep time.Duration
	// PingEvery is the stream's keepalive comment interval.
	PingEvery time.Duration

	mu      sync.Mutex
	n       int
	clock   int64
	msgs    map[string][]obj // by account/session
	pending []*pending
	Posts   []Post
	Stops   []string
	calls   map[string]int
	hist    []evt
	seq     int
	drop    int
	subs    map[*sub]bool
	noEvt   bool
}

// Post is one message a caller sent.
type Post struct {
	Account, Session, Text string
}

type pending struct {
	key, account, session string
	id                    string
	steps                 []obj
	at                    int // next step; the message is in msgs once at > 0
}

type evt struct {
	id      string
	payload []byte
}

type sub struct {
	ch   chan []byte
	done chan struct{}
}

// New is a fake with one Hark bot on account acc1, session s0.
func New(token string) *Fake {
	return &Fake{Token: token,
		Bots:     []obj{{"id": "hark1", "name": "Hark", "platformId": "hark", "activeAccountId": "acc1", "activeSessionId": "s0", "activeSessionTitle": "main"}},
		Accounts: map[string]obj{"acc1": {"id": "acc1", "platformId": "hark", "handle": "a@x", "status": "online"}},
	}
}

// Start runs AutoStep when set; the func it returns stops it.
func (f *Fake) Start() func() {
	done := make(chan struct{})
	if f.AutoStep > 0 {
		go func() {
			t := time.NewTicker(f.AutoStep)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					f.Step()
				}
			}
		}()
	}
	return func() { close(done) }
}

func (f *Fake) next(prefix string) string {
	f.n++
	return prefix + strconv.Itoa(f.n)
}

func (f *Fake) now() int64 {
	f.clock += 1000
	return 1767000000000 + f.clock
}

// Seed puts messages into a session as they are.
func (f *Fake) Seed(account, session string, msgs ...obj) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.msgs == nil {
		f.msgs = map[string][]obj{}
	}
	k := account + "/" + session
	for _, m := range msgs {
		if _, ok := m["createdAt"]; !ok {
			m["createdAt"] = f.now()
		}
		f.msgs[k] = append(f.msgs[k], m)
	}
}

// Sent is a copy of every message callers sent.
func (f *Fake) Sent() []Post {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Post(nil), f.Posts...)
}

// Calls is how often a route was called, keyed like "GET messages".
func (f *Fake) Calls(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[route]
}

// Drop makes the next n events vanish: state changes, nobody hears of it.
func (f *Fake) Drop(n int) {
	f.mu.Lock()
	f.drop += n
	f.mu.Unlock()
}

// EventsDown makes /api/v1/events answer 503 (and ends open streams) while on.
func (f *Fake) EventsDown(on bool) {
	f.mu.Lock()
	f.noEvt = on
	f.mu.Unlock()
	if on {
		f.KillStreams()
	}
}

// LoseHistory forgets the replay buffer, as BotArk does after 5 minutes.
func (f *Fake) LoseHistory() {
	f.mu.Lock()
	f.hist = nil
	f.mu.Unlock()
}

// KillStreams ends every open event stream.
func (f *Fake) KillStreams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for s := range f.subs {
		close(s.done)
		delete(f.subs, s)
	}
}

// Lock marks an account locked for remote use and announces the snapshot.
func (f *Fake) Lock(account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a := f.Accounts[account]; a != nil {
		a["localLocked"] = true
	}
	f.emit(obj{"type": "snapshot", "snapshot": f.snapshot()})
}

// TwoGroups puts hark1 in group grp_work (工作) and adds Dot (dot1, account
// acc2) in grp_priv (私人), then announces the snapshot.
func (f *Fake) TwoGroups() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Groups = []obj{{"id": "grp_work", "name": "工作"}, {"id": "grp_priv", "name": "私人"}}
	if b := f.bot("hark1"); b != nil {
		b["groupId"] = "grp_work"
	}
	if f.bot("dot1") == nil {
		f.Bots = append(f.Bots, obj{"id": "dot1", "name": "Dot", "platformId": "dot", "activeAccountId": "acc2", "activeSessionId": "d0", "groupId": "grp_priv"})
		f.Accounts["acc2"] = obj{"id": "acc2", "platformId": "dot", "handle": "d@x", "status": "online"}
	}
	f.emit(obj{"type": "snapshot", "snapshot": f.snapshot()})
}

// SetStatus changes an account's status and emits a status event.
func (f *Fake) SetStatus(account, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a := f.Accounts[account]; a != nil {
		a["status"] = status
	}
	f.emit(obj{"type": "status", "accountId": account, "status": status})
}

func (f *Fake) snapshot() obj {
	groups := []obj{}
	groups = append(groups, f.Groups...)
	return obj{"bots": f.Bots, "accounts": f.Accounts, "groups": groups, "messages": obj{}}
}

// emit records and broadcasts one event; the caller holds f.mu.
func (f *Fake) emit(ev obj) {
	if f.drop > 0 {
		f.drop--
		return
	}
	f.seq++
	id := "evt_" + strconv.Itoa(f.seq)
	data, _ := json.Marshal(ev)
	p := []byte("id: " + id + "\nevent: " + ev["type"].(string) + "\ndata: " + string(data) + "\n\n")
	f.hist = append(f.hist, evt{id, p})
	if len(f.hist) > 1000 {
		f.hist = f.hist[len(f.hist)-1000:]
	}
	for s := range f.subs {
		select {
		case s.ch <- p:
		default:
		}
	}
}

func (f *Fake) defaultReply(text string) []obj {
	line := strings.TrimSpace(text)
	if i := strings.LastIndex(line, "\n"); i >= 0 {
		line = line[i+1:]
	}
	return []obj{
		{"role": "assistant", "text": "", "toolCalls": []any{obj{"name": "search", "status": "running"}}},
		{"role": "assistant", "text": "echo: " + line, "toolCalls": []any{obj{"name": "search", "status": "completed", "summary": "1 hit"}}},
	}
}

func (f *Fake) post(account, session, text string) string {
	if f.msgs == nil {
		f.msgs = map[string][]obj{}
	}
	k := account + "/" + session
	id := f.next("m")
	at := f.now()
	f.msgs[k] = append(f.msgs[k], obj{"id": id, "role": "user", "text": text, "createdAt": at})
	f.Posts = append(f.Posts, Post{account, session, text})
	steps := f.defaultReply(text)
	if f.Reply != nil {
		steps = f.Reply(text)
	}
	if len(steps) > 0 {
		f.pending = append(f.pending, &pending{key: k, account: account, session: session, id: f.next("r"), steps: steps})
	}
	// like BotArk: the sent message goes out without its project
	f.emit(obj{"type": "message", "botId": "hark1", "message": obj{"id": id, "accountId": account, "role": "user", "text": text, "createdAt": at}})
	return id
}

// Step moves every reply one step and emits what BotArk would.
func (f *Fake) Step() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pending {
		if p.at >= len(p.steps) {
			continue
		}
		m := obj{}
		for key, v := range p.steps[p.at] {
			m[key] = v
		}
		m["id"] = p.id
		list := f.msgs[p.key]
		found := false
		for i := range list {
			if list[i]["id"] == p.id {
				m["createdAt"] = list[i]["createdAt"]
				list[i], found = m, true
			}
		}
		if !found {
			m["createdAt"] = f.now()
			f.msgs[p.key] = append(list, m)
		}
		p.at++
		done := p.at == len(p.steps)
		ev := obj{"type": "message_delta", "accountId": p.account, "projectId": p.session, "messageId": "hark_" + p.id, "text": m["text"], "full": true, "done": done}
		if tc, ok := m["toolCalls"]; ok {
			ev["tools"] = tc
		}
		f.emit(ev)
		if done {
			f.spend(p.account)
			f.emit(obj{"type": "message", "botId": "hark1", "message": obj{"id": "hark_" + p.id, "accountId": p.account, "role": "bot", "text": m["text"], "createdAt": m["createdAt"]}})
		}
	}
}

// spend bumps an account's dailyUsed by QuotaPerReply; the caller holds f.mu.
func (f *Fake) spend(account string) {
	if q, ok := f.Quota[account].(map[string]any); ok && f.QuotaPerReply > 0 {
		if n, ok := q["dailyUsed"].(float64); ok {
			q["dailyUsed"] = n + f.QuotaPerReply
		}
	}
}

func (f *Fake) bot(id string) obj {
	for _, b := range f.Bots {
		if b["id"] == id {
			return b
		}
	}
	return nil
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	write(w, status, obj{"ok": false, "error": obj{"code": code, "message": msg}})
}

// locked answers 403 like BotArk's remote lock guard; the caller holds f.mu.
func (f *Fake) locked(w http.ResponseWriter, account string) bool {
	if a := f.Accounts[account]; a != nil && a["localLocked"] == true {
		fail(w, 403, "account_locked_local_only", "该账号已被锁定为仅本地使用（禁止 VPS / 远程调度），请在锁定它的桌面 BotArk 上使用或解除锁定")
		return true
	}
	return false
}
