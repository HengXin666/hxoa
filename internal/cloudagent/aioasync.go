package cloudagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// The AIOA sync reports every message hxoad follows to HX-AIOA's global
// ledger on the push AIOA registered (HX-AIOA docs/api/ledger-report.md),
// with nobody doing anything for it: every change of the followed items
// (pendStore) wakes it, it folds each message into a snapshot, and what
// changed since the last snapshot becomes "dispatch" messages in the
// outbox. One sender posts the outbox in batches and backs off while AIOA is
// unreachable; the outbox is on disk, so a restart or a long outage loses
// nothing. AIOA keeps, per message id, the state with the latest at, so a
// retry or a replay is harmless. The push's answer may carry the owner's
// verdicts, which go to the dispatcher and the agent as notices.

// Files in the data dir, both 0600.
const (
	AioaFile   = "aioa-sync.json"   // the switch
	AioaOutbox = "aioa-outbox.json" // what waits to go out, and what went out last
)

// Sync timings; tests shorten them.
var (
	AioaDebounce   = 300 * time.Millisecond // changes this close together go out as one
	AioaBatchMax   = 50                     // messages in one POST
	AioaPerMessage = 20                     // reports kept per message while AIOA is away
	AioaBackoffMin = time.Second
	AioaBackoffMax = 5 * time.Minute
)

// ErrNoTarget: AIOA has not registered its push with this hxoad yet.
var ErrNoTarget = errors.New("AIOA 还没登记推送 (在 AIOA 接入这台 hxoad 后自动有), 先排着")

// AioaTransport posts reports on hxoad's push and returns the verdicts in
// the answer; Target is the push address, "" when none (the server sets both).
type AioaTransport struct {
	Post   func(msgs []proto.AioaDispatch) ([]proto.AioaReview, error)
	Target func() string
}

// meta is what the sync reports beyond the followed item itself.
type meta struct {
	Title string   `json:"title,omitempty"`
	Text  string   `json:"text,omitempty"` // the task as sent, cut to proto.AioaTextMax runes
	PRs   []string `json:"prs,omitempty"`  // pull request links in the reply
}

var prRe = regexp.MustCompile(`https?://[^\s)\]>"'` + "`" + `]+/pull/\d+`)

// prLinks is the distinct pull request links in text, in order.
func prLinks(text string) []string {
	var out []string
	for _, m := range prRe.FindAllString(text, -1) {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

var prParts = regexp.MustCompile(`github\.com/([^/\s]+/[^/\s]+)/pull/(\d+)`)

// repoPR is the owner/name and number of a GitHub pull request link.
func repoPR(link string) (string, int) {
	m := prParts.FindStringSubmatch(link)
	if m == nil {
		return "", 0
	}
	n, _ := strconv.Atoi(m[2])
	return m[1], n
}

// snap is what decides whether a message changed; last_op alone does not.
type snap struct {
	State      string            `json:"state"`
	Connecting bool              `json:"connecting,omitempty"`
	Seen       int64             `json:"seen,omitempty"`  // when the agent's token first authenticated
	Recon      int64             `json:"recon,omitempty"` // the last reconnect
	Plan       []proto.CloudStep `json:"plan,omitempty"`
	Current    string            `json:"current,omitempty"`
	Stalled    bool              `json:"stalled,omitempty"`
	PRs        []string          `json:"prs,omitempty"`
}

func stepMarks(p []proto.CloudStep) string {
	var b strings.Builder
	for _, s := range p {
		b.WriteString(s.ID + "\x00" + s.Title + "\x00" + s.Status + "\x01")
	}
	return b.String()
}

// states is what to report between a and b, in the order it happened.
func states(a, b snap) []string {
	var out []string
	add := func(on bool, st string) {
		if on && (len(out) == 0 || out[len(out)-1] != st) {
			out = append(out, st)
		}
	}
	add(a.Seen == 0 && b.Seen != 0 || a.Connecting && !b.Connecting && b.State == "pending", proto.AioaStateConnected)
	add(b.Recon != 0 && b.Recon != a.Recon, proto.AioaStateReconnected)
	add(stepMarks(a.Plan) != stepMarks(b.Plan) || a.Current != b.Current, proto.AioaStateProgress)
	add(!a.Stalled && b.Stalled, proto.AioaStateStalled)
	for _, p := range b.PRs {
		if !slices.Contains(a.PRs, p) {
			add(true, proto.AioaStatePR)
			break
		}
	}
	if a.State != b.State {
		switch b.State {
		case "replied":
			add(true, proto.AioaStateReplied)
		case "failed", "expired":
			add(true, proto.AioaStateStalled)
		}
	}
	return out
}

// now is the one state that sums up s, for a backfill.
func now(s snap) string {
	switch {
	case len(s.PRs) > 0:
		return proto.AioaStatePR
	case s.State == "replied":
		return proto.AioaStateReplied
	case s.Stalled || s.State == "failed" || s.State == "expired":
		return proto.AioaStateStalled
	case len(s.Plan) > 0:
		return proto.AioaStateProgress
	case s.Seen != 0 || !s.Connecting:
		return proto.AioaStateConnected
	}
	return proto.AioaStateSent
}

// row is a followed item with its agent's link, copied out of the store.
type row struct {
	it    item
	seen  int64
	recon int64
	prog  *proto.CloudProgress
	root  string // the id AIOA knows this task by
	base  item   // the item of the task itself (a resume's is the task it resumes)
}

// rows copies every followed item with the progress of its agent.
func (p *pendStore) rows() []row {
	p.mu.Lock()
	defer p.mu.Unlock()
	byID := map[string]*item{}
	for _, x := range p.items {
		byID[x.MessageID] = x
		if x.Alias != "" {
			byID[x.Alias] = x
		}
	}
	out := make([]row, 0, len(p.items))
	for _, x := range p.items {
		r := row{it: *x, base: *x}
		r.it.PRs = slices.Clone(x.PRs)
		r.root = firstOf(x.Alias, x.MessageID)
		if x.ResumeOf != "" {
			r.root = x.ResumeOf
			if o := byID[x.ResumeOf]; o != nil {
				r.root, r.base = firstOf(o.Alias, o.MessageID), *o
			}
		}
		if l := p.links[x.TokenID]; l != nil && x.TokenID != "" {
			pr := l.Progress
			pr.Plan = slices.Clone(l.Progress.Plan)
			r.seen, r.recon, r.prog = l.Seen, l.ReconAt, &pr
		}
		out = append(out, r)
	}
	return out
}

func (p *pendStore) kickSync() {
	if p.kick != nil {
		p.kick()
	}
}

func (r row) key() string { return firstOf(r.it.Alias, r.it.MessageID) }

func (r row) snap() snap {
	s := snap{State: r.it.State, Connecting: r.it.Connecting != 0, Seen: r.seen, Recon: r.recon, PRs: r.it.PRs}
	if r.prog != nil {
		s.Plan, s.Current, s.Stalled = r.prog.Plan, r.prog.Current, r.prog.Stalled
	}
	return s
}

// report is the message for state st of r.
func (r row) report(st string, at int64) proto.AioaDispatch {
	b := r.base
	d := proto.AioaDispatch{Type: "dispatch", At: at, ID: r.root, State: st, Text: firstOf(b.Text, r.it.Text), Agent: r.it.Agent,
		Title: clip(firstOf(b.Title, r.it.Title), proto.AioaTitleMax), Session: r.it.Account + "/" + r.it.Session}
	if n := len(r.it.PRs); n > 0 {
		d.Repo, d.PR = repoPR(r.it.PRs[n-1])
	}
	if r.prog != nil && len(r.prog.Plan) > 0 {
		s := &proto.AioaStep{Total: len(r.prog.Plan)}
		for _, x := range r.prog.Plan {
			if x.Status == "done" {
				s.Done++
			}
			if x.ID == r.prog.Current || s.Title == "" && x.Status != "done" {
				s.Title = x.Title
			}
		}
		d.Step = s
	}
	switch st {
	case proto.AioaStateStalled:
		switch {
		case r.it.State == "failed" || r.it.State == "expired":
			d.Note = firstOf(r.it.Error, "没有回复")
		case r.prog != nil:
			d.Note = "10 分钟没有 hxoa 操作"
			if r.prog.LastOp != "" {
				d.Note += ", 最后是 " + r.prog.LastOp
			}
		}
	case proto.AioaStateReconnected:
		d.Note = "重接后接着做"
	}
	d.Note = clip(d.Note, proto.AioaNoteMax)
	return d
}

type aioaConf struct {
	Off bool `json:"off,omitempty"` // on unless switched off
}

// qmsg is one queued report; Seq tells it from a newer one of the same state.
type qmsg struct {
	Seq int64              `json:"seq"`
	Msg proto.AioaDispatch `json:"msg"`
}

type outbox struct {
	Last   map[string]snap   `json:"last"`   // the last snapshot reported, by item
	Queue  map[string][]qmsg `json:"queue"`  // by item
	Order  []string          `json:"order"`  // queued items, first queued first
	Seq    int64             `json:"seq"`    // the last Seq given
	Target string            `json:"target"` // the push address reported to; another one gets a backfill
}

// AioaSync is the sync of one hxoad.
type AioaSync struct {
	dir    string
	pend   *pendStore
	notify func(tok, msg string)

	mu     sync.Mutex
	tr     AioaTransport
	conf   aioaConf
	out    outbox
	lastOK int64
	try    int64
	err    string
	pushed int64
	wake   chan struct{}
	send   chan struct{}
	closed chan struct{}
	loops  sync.WaitGroup
	stop   sync.Once
}

func openAioa(dir string, p *pendStore, notify func(tok, msg string)) (*AioaSync, error) {
	a := &AioaSync{dir: dir, pend: p, notify: notify, out: outbox{Last: map[string]snap{}, Queue: map[string][]qmsg{}},
		wake: make(chan struct{}, 1), send: make(chan struct{}, 1), closed: make(chan struct{})}
	if dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, AioaFile)); err == nil {
			if err := json.Unmarshal(b, &a.conf); err != nil {
				return nil, fmt.Errorf("%s: %w", AioaFile, err)
			}
		}
		if b, err := os.ReadFile(filepath.Join(dir, AioaOutbox)); err == nil {
			var o outbox
			if json.Unmarshal(b, &o) == nil {
				if o.Last != nil {
					a.out.Last = o.Last
				}
				if o.Queue != nil {
					a.out.Queue = o.Queue
				}
				a.out.Seq, a.out.Target = o.Seq, o.Target
				for _, k := range o.Order {
					if len(a.out.Queue[k]) > 0 {
						a.out.Order = append(a.out.Order, k)
					}
				}
			}
		}
	}
	p.kick = a.kick
	a.loops.Add(2)
	go func() { defer a.loops.Done(); a.scanLoop() }()
	go func() { defer a.loops.Done(); a.sendLoop() }()
	return a, nil
}

// SetTransport sets how reports go out; the sync starts with it.
func (a *AioaSync) SetTransport(t AioaTransport) {
	a.mu.Lock()
	a.tr = t
	a.mu.Unlock()
	a.kick()
	a.poke()
}

// close stops the sync and waits for a push under way.
func (a *AioaSync) close() {
	a.stop.Do(func() { close(a.closed) })
	a.loops.Wait()
}

func (a *AioaSync) kick() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *AioaSync) poke() {
	select {
	case a.send <- struct{}{}:
	default:
	}
}

func writeFile0600(path string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, append(b, '\n'), 0o600) == nil {
		os.Rename(tmp, path)
	}
}

func (a *AioaSync) saveOutLocked() {
	if a.dir != "" {
		writeFile0600(filepath.Join(a.dir, AioaOutbox), a.out)
	}
}

func (a *AioaSync) queuedLocked() int {
	n := 0
	for _, k := range a.out.Order {
		n += len(a.out.Queue[k])
	}
	return n
}

func (a *AioaSync) targetLocked() string {
	if a.tr.Target == nil {
		return ""
	}
	return a.tr.Target()
}

// View is the panel's view.
func (a *AioaSync) View() proto.AioaSyncView {
	a.mu.Lock()
	defer a.mu.Unlock()
	return proto.AioaSyncView{Enabled: !a.conf.Off, Target: a.targetLocked(), Queued: a.queuedLocked(), LastOK: a.lastOK, LastTry: a.try, Error: a.err, Pushed: a.pushed}
}

// Set switches the sync. Switching it on reports every followed message
// again (a backfill); while it is off nothing is queued.
func (a *AioaSync) Set(req proto.AioaSyncSet) proto.AioaSyncView {
	a.mu.Lock()
	was := !a.conf.Off
	if req.Enabled != nil {
		a.conf.Off = !*req.Enabled
	}
	on := !a.conf.Off
	a.err = ""
	if a.dir != "" {
		writeFile0600(filepath.Join(a.dir, AioaFile), a.conf)
	}
	a.mu.Unlock()
	if on && !was {
		a.scan(true)
	}
	a.poke()
	return a.View()
}

func (a *AioaSync) on() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.conf.Off && a.tr.Post != nil
}

func (a *AioaSync) scanLoop() {
	for {
		select {
		case <-a.closed:
			return
		case <-a.wake:
		}
		select {
		case <-a.closed:
			return
		case <-time.After(AioaDebounce):
		}
		if a.on() {
			a.mu.Lock()
			t := a.targetLocked()
			moved := t != "" && t != a.out.Target
			a.mu.Unlock()
			a.scan(moved) // a new push address gets everything again
		}
	}
}

// scan queues what changed in every message since the last report; full
// reports every message's state as it is now.
func (a *AioaSync) scan(full bool) {
	rows := a.pend.rows()
	at := Now().UnixMilli()
	a.mu.Lock()
	defer a.mu.Unlock()
	if t := a.targetLocked(); full && t != "" {
		a.out.Target = t
	}
	live := map[string]bool{}
	added := false
	for _, r := range rows {
		k := r.key()
		live[k] = true
		s := r.snap()
		prev, had := a.out.Last[k]
		if had && !full && stepMarks(prev.Plan) == stepMarks(s.Plan) && prev.Current == s.Current && prev.State == s.State &&
			prev.Seen == s.Seen && prev.Recon == s.Recon && prev.Stalled == s.Stalled && prev.Connecting == s.Connecting && slices.Equal(prev.PRs, s.PRs) {
			continue
		}
		a.out.Last[k] = s
		if r.it.Superseded {
			continue // the resume reports this task from here
		}
		var sts []string
		switch {
		case full && had:
			sts = []string{now(s)}
		case !had:
			first := proto.AioaStateSent
			if r.it.ResumeOf != "" {
				first = proto.AioaStateReconnected
			}
			sts = append([]string{first}, states(snap{Connecting: r.it.InitID != ""}, s)...)
		default:
			sts = states(prev, s)
		}
		for i, st := range sts {
			ts := at + int64(i) // AIOA keeps the latest at: later states of one change get a later one
			if st == proto.AioaStateSent {
				ts = r.it.At
			}
			a.enqueueLocked(k, r.report(st, ts))
			added = true
		}
	}
	for k := range a.out.Last {
		if !live[k] && len(a.out.Queue[k]) == 0 {
			delete(a.out.Last, k) // hxoad stopped following it; AIOA keeps what it got
		}
	}
	if added || full {
		a.saveOutLocked()
	}
	if added {
		a.poke()
	}
}

// enqueueLocked adds m to item k's queue; a report of the state the queue
// ends with replaces it, and the oldest go past AioaPerMessage.
func (a *AioaSync) enqueueLocked(k string, m proto.AioaDispatch) {
	m.Server = Version
	a.out.Seq++
	q := a.out.Queue[k]
	if len(q) == 0 {
		a.out.Order = append(a.out.Order, k)
	}
	if n := len(q); n > 0 && q[n-1].Msg.State == m.State {
		q[n-1] = qmsg{a.out.Seq, m}
	} else {
		q = append(q, qmsg{a.out.Seq, m})
	}
	if len(q) > AioaPerMessage {
		q = q[len(q)-AioaPerMessage:]
	}
	a.out.Queue[k] = q
}

// Version is what reports name as their server; the server sets it.
var Version = "hxoad"

func (a *AioaSync) sendLoop() {
	wait := AioaBackoffMin
	for {
		select {
		case <-a.closed:
			return
		case <-a.send:
		}
		for {
			ok, more := a.pushOnce()
			if ok {
				wait = AioaBackoffMin
				if more {
					continue
				}
				break
			}
			if !more {
				break
			}
			select {
			case <-a.closed:
				return
			case <-a.send: // news or a switch: try now
			case <-time.After(wait):
			}
			wait = min(wait*2, AioaBackoffMax)
		}
	}
}

// pushOnce posts the first batch of the outbox. ok is a success, more that
// the outbox is not empty (after a success) or still worth a retry.
func (a *AioaSync) pushOnce() (ok, more bool) {
	select {
	case <-a.closed:
		return true, false
	default:
	}
	a.mu.Lock()
	tr := a.tr
	if a.conf.Off || tr.Post == nil || len(a.out.Order) == 0 {
		a.mu.Unlock()
		return true, false
	}
	var msgs []proto.AioaDispatch
	sent := map[string][]int64{}
	for _, k := range a.out.Order {
		for _, q := range a.out.Queue[k] {
			if len(msgs) == AioaBatchMax {
				break
			}
			msgs = append(msgs, q.Msg)
			sent[k] = append(sent[k], q.Seq)
		}
	}
	a.try = Now().UnixMilli()
	a.mu.Unlock()

	var reviews []proto.AioaReview
	err := ErrNoTarget
	if tr.Target != nil && tr.Target() != "" {
		reviews, err = tr.Post(msgs)
	}

	a.mu.Lock()
	if err != nil {
		a.err = err.Error()
		a.mu.Unlock()
		return false, true
	}
	a.err, a.lastOK = "", Now().UnixMilli()
	a.pushed += int64(len(msgs))
	for k, seqs := range sent {
		q := slices.DeleteFunc(a.out.Queue[k], func(m qmsg) bool { return slices.Contains(seqs, m.Seq) })
		if len(q) == 0 {
			delete(a.out.Queue, k)
			a.out.Order = slices.DeleteFunc(a.out.Order, func(x string) bool { return x == k })
		} else {
			a.out.Queue[k] = q
		}
	}
	a.saveOutLocked()
	more = len(a.out.Order) > 0
	a.mu.Unlock()
	a.reviewed(reviews)
	return true, more
}

// reviewed hands the owner's verdicts to each task's dispatcher and agent.
func (a *AioaSync) reviewed(list []proto.AioaReview) {
	if len(list) == 0 || a.notify == nil {
		return
	}
	rows := a.pend.rows()
	for _, rv := range list {
		word := "通过了"
		if rv.Verdict == "reject" {
			word = "打回了"
		}
		told := map[string]bool{}
		for _, r := range rows {
			if r.root != rv.ID {
				continue
			}
			msg := fmt.Sprintf("主人在 HX-AIOA 全局盘面%s %s (%s)", word, rv.ID, r.it.Account+"/"+r.it.Session)
			if rv.Note != "" {
				msg += ": " + oneLine(rv.Note)
			}
			for _, tok := range []string{r.it.Tok, r.it.TokenID} {
				if tok != "" && !told[tok] {
					told[tok] = true
					a.notify(tok, msg)
				}
			}
		}
	}
}
