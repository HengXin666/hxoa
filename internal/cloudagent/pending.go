package cloudagent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// PendingFile keeps the sent messages hxoad follows, and their agents' progress.
const PendingFile = "cloud-pending.json"

// Pending limits; tests shorten the times.
var (
	MaxItems    = 200                // per sender
	ItemMaxAge  = 6 * time.Hour      // a reply not in by then is given up on
	KeepSettled = time.Hour          // a settled item stays listed this long
	LinkKeep    = 7 * 24 * time.Hour // a link nothing follows stays reconnectable this long after its last use
)

// item is one followed message; Tok is the sender's hxoa token id.
type item struct {
	Tok string `json:"tok"`
	proto.CloudItem
	handoff
	checked time.Time // last reconcile
	quiet   bool      // had its one check for passing ExpectQuiet
}

func (it *item) key() string { return it.Account + "/" + it.Session }

// link ties a minted token to who dispatched it and where.
type link struct {
	Tok      string              `json:"tok"`
	Gateway  string              `json:"gw"`
	Key      string              `json:"key"`
	Agent    string              `json:"agent"`
	Depth    int                 `json:"depth,omitempty"` // its dispatcher's depth plus one
	Seen     int64               `json:"seen,omitempty"`  // when the token first authenticated (unix ms)
	Progress proto.CloudProgress `json:"progress"`
	// what a reissued token gets: the same workspace, paths and read only
	WS    string   `json:"ws,omitempty"`
	Paths []string `json:"paths,omitempty"`
	RO    bool     `json:"ro,omitempty"`
	At    int64    `json:"at,omitempty"` // when the link was made (unix ms)
	// Reconnects counts re-sent prompts; ReconAt is the last, AutoAt the last automatic one
	Reconnects int   `json:"reconnects,omitempty"`
	ReconAt    int64 `json:"recon_at,omitempty"`
	AutoAt     int64 `json:"auto_at,omitempty"`
	// Temped is set once its token was made a temporary connection
	Temped bool `json:"temped,omitempty"`
	// Ops is its last maxOps hxoa calls, failed ones with their error
	Ops []opRec `json:"ops,omitempty"`
}

// maxOps is how many calls a link keeps.
const maxOps = 8

// opRec is one hxoa call of a dispatched agent; Err is "" when it worked.
type opRec struct {
	Op  string `json:"op"`
	Err string `json:"err,omitempty"`
	At  int64  `json:"at"` // unix ms
}

type pendFile struct {
	Items []*item          `json:"items"`
	Links map[string]*link `json:"links"`
}

// pendStore is the followed items, saved to PendingFile (0600) on change.
type pendStore struct {
	path    string
	mu      sync.Mutex
	items   []*item
	links   map[string]*link // by minted token id
	waiting map[string]int   // sender -> open waits, which take its notices
	posting map[string]bool  // gw+" "+stand-in id -> its task is being posted now
	changed chan struct{}
	dirty   bool
	recon   sync.Mutex // one reconnect at a time, so two never post twice
	// onCovered tells the sender of an item another reply covered; called without p.mu
	onCovered func(item)
}

func openPend(dir string) *pendStore {
	p := &pendStore{path: filepath.Join(dir, PendingFile), links: map[string]*link{}, waiting: map[string]int{}, posting: map[string]bool{}, changed: make(chan struct{})}
	if dir == "" {
		p.path = ""
		return p
	}
	if b, err := os.ReadFile(p.path); err == nil {
		var f pendFile
		if json.Unmarshal(b, &f) == nil {
			p.items = f.Items
			if f.Links != nil {
				p.links = f.Links
			}
		}
	}
	return p
}

// saveLocked writes the file; the caller holds p.mu.
func (p *pendStore) saveLocked() {
	p.dirty = false
	if p.path == "" {
		return
	}
	b, err := json.MarshalIndent(pendFile{Items: p.items, Links: p.links}, "", "  ")
	if err != nil {
		return
	}
	tmp := p.path + ".tmp"
	if os.WriteFile(tmp, append(b, '\n'), 0o600) == nil {
		os.Rename(tmp, p.path)
	}
}

func (p *pendStore) notifyLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// add follows a sent message for tok, capped at MaxItems per sender.
func (p *pendStore) add(it *item) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, x := range p.items {
		if x.Gateway == it.Gateway && x.is(it.MessageID) {
			return
		}
	}
	if it.TokenID == "" {
		for _, x := range p.items {
			if x.Gateway == it.Gateway && x.key() == it.key() && x.TokenID != "" {
				it.TokenID = x.TokenID
			}
		}
	}
	p.items = append(p.items, it)
	var mine []*item
	for _, x := range p.items {
		if x.Tok == it.Tok {
			mine = append(mine, x)
		}
	}
	for n := len(mine) - MaxItems; n > 0; n-- {
		p.dropLocked(oldest(mine))
		mine = without(mine, oldest(mine))
	}
	p.saveLocked()
	p.notifyLocked()
}

// oldest prefers a settled item.
func oldest(list []*item) *item {
	var o *item
	for _, x := range list {
		if o == nil || (x.State != "pending") && o.State == "pending" || (x.State != "pending") == (o.State != "pending") && x.At < o.At {
			o = x
		}
	}
	return o
}

func without(list []*item, it *item) []*item {
	out := list[:0:0]
	for _, x := range list {
		if x != it {
			out = append(out, x)
		}
	}
	return out
}

func (p *pendStore) dropLocked(it *item) { p.items = without(p.items, it) }

func (p *pendStore) hasGateway(gw string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, x := range p.items {
		if x.Gateway == gw && x.State == "pending" {
			return true
		}
	}
	return false
}

func (p *pendStore) hasSession(gw, key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, x := range p.items {
		if x.Gateway == gw && x.key() == key && x.State == "pending" {
			return true
		}
	}
	return false
}

// pendingOn is a copy of the pending items of one session, or of every session when key is "".
func (p *pendStore) pendingOn(gw, key string) []item {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []item
	for _, x := range p.items {
		if x.State == "pending" && (gw == "" || x.Gateway == gw) && (key == "" || x.key() == key) {
			out = append(out, *x)
		}
	}
	return out
}

// update changes the item of gw and mid in place; it returns the item after
// the change and whether its sender has a wait open that takes the news.
// A reply settling an item covers the sender's earlier pending ones in its session.
func (p *pendStore) update(gw, mid string, fn func(*item) bool) (item, bool, bool) {
	p.mu.Lock()
	var covered []item
	defer func() {
		p.mu.Unlock()
		if p.onCovered != nil {
			for _, c := range covered {
				p.onCovered(c)
			}
		}
	}()
	for _, x := range p.items {
		if x.Gateway == gw && x.is(mid) {
			was := x.State
			if !fn(x) {
				return *x, false, false
			}
			if was == "pending" && x.State == "replied" {
				covered = p.coverLocked(x)
			}
			p.saveLocked()
			p.notifyLocked()
			return *x, true, p.waiting[x.Tok] > 0
		}
	}
	return item{}, false, false
}

// mine is the sender's items, newest first, settled ones kept KeepSettled.
func (p *pendStore) mine(tok string) []item {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []item
	for _, x := range p.items {
		if x.Tok == tok {
			c := *x
			if l := p.links[x.TokenID]; l != nil && x.TokenID != "" {
				pr := l.Progress
				c.Progress = &pr
			}
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

// prune drops settled items past KeepSettled and links nothing refers to.
func (p *pendStore) prune(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	keep := p.items[:0:0]
	used := map[string]bool{}
	for _, x := range p.items {
		if x.State != "pending" && now.Sub(time.UnixMilli(x.SettledAt)) > KeepSettled {
			p.dirty = true
			continue
		}
		keep = append(keep, x)
		used[x.TokenID] = true
	}
	p.items = keep
	for id, l := range p.links {
		if now.Sub(time.UnixMilli(l.touched())) < LinkKeep {
			used[id] = true // still reconnectable
		}
	}
	for id, l := range p.links {
		if used[id] {
			used[l.Tok] = true // a dispatcher's link keeps the depth of what it dispatched
		}
	}
	for id := range p.links {
		if !used[id] {
			delete(p.links, id)
			p.dirty = true
		}
	}
	if p.dirty {
		p.saveLocked()
	}
}

func wantsWas(want map[string]bool, was []string) bool {
	for _, w := range was {
		if want[w] {
			return true
		}
	}
	return false
}

// WaitItems blocks until the sender's items named by ids (all of its pending
// ones when none) settle or d passes; notices they settle with are not queued.
func (s *Service) WaitItems(ctx context.Context, tok string, ids []string, d time.Duration) (proto.CloudWaited, error) {
	p := s.pend
	p.mu.Lock()
	p.waiting[tok]++
	want := map[string]bool{}
	for _, id := range ids {
		want[canon(id)] = true
	}
	if len(ids) == 0 {
		for _, x := range p.items {
			if x.Tok == tok && x.State == "pending" {
				want[firstOf(x.Alias, x.MessageID)] = true
			}
		}
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.waiting[tok]--
		p.mu.Unlock()
	}()
	deadline := time.Now().Add(d)
	for {
		p.mu.Lock()
		out := proto.CloudWaited{Items: []proto.CloudItem{}, Done: true}
		for _, x := range p.items {
			if x.Tok == tok && (want[x.MessageID] || x.Alias != "" && want[x.Alias] || wantsWas(want, x.Was)) {
				out.Items = append(out.Items, x.CloudItem)
				out.Done = out.Done && x.State != "pending"
			}
		}
		ch := p.changed
		p.mu.Unlock()
		if len(ids) > 0 && len(out.Items) < len(want) {
			return out, notFound("没有在跟踪这些 message_id 中的一部分: 只有本令牌发出的消息会被跟踪 (hxoa cloud status 列出)")
		}
		if out.Done || !time.Now().Before(deadline) {
			return out, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(time.Until(deadline)):
		}
	}
}
