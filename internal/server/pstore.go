package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Plugin state store (HX-AIOA #1439): a receiver keeps derived rows (cloud
// agent sent / delivery state) here instead of in its own database. One JSON
// file per namespace under <data dir>/pstore/, 0600, written tmp + rename at
// most once per pstoreSaveDelay after a change and on FlushPstore; loaded on
// first use. Reachable remotely as /v1/admin/pstore/{ns} with an admin token.
// Nothing here logs a key or a value.

const (
	pstoreDirName  = "pstore"
	pstoreTTLDef   = 604800
	pstoreTTLMin   = 3600
	pstoreTTLMax   = 7776000
	pstoreBodyMax  = 4 << 20
	pstoreBatchMax = 500
	pstoreKeyMax   = 512
	pstoreValueMax = 64 << 10
	pstoreLimitDef = 200
	pstoreLimitMax = 1000
)

// Overridable by tests.
var (
	pstoreMaxRecs   = 20000
	pstoreMaxBytes  = 32 << 20
	pstoreSaveDelay = 2 * time.Second
	pstoreNow       = time.Now
)

var pstoreNSRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// PRecord is one stored row; At is unix ms.
type PRecord struct {
	Key   string          `json:"key"`
	At    int64           `json:"at"`
	Rev   int64           `json:"rev"` // ns 内只增, hxoad 发 (#1441)
	Value json.RawMessage `json:"value"`
}

type pstoreFile struct {
	TTL     int64     `json:"ttl_s"`
	Perm    bool      `json:"perm,omitempty"` // 永久: 不过期, 不按上限丢
	Last    int64     `json:"last_rev,omitempty"`
	Records []PRecord `json:"records"`
}

type pstoreNS struct {
	ttl   int64 // seconds
	perm  bool  // 永久 ns, ttl 不起作用
	last  int64 // 发过的最大 rev
	recs  map[string]PRecord
	bytes int
	dirty bool
}

type pstore struct {
	once  sync.Once
	dir   string
	mu    sync.Mutex
	ns    map[string]*pstoreNS
	timer *time.Timer
}

func (s *Server) startPstore() *pstore {
	p := &s.pstore
	p.once.Do(func() {
		p.dir = filepath.Join(s.Store.DataDir(), pstoreDirName)
		p.ns = map[string]*pstoreNS{}
	})
	return p
}

// FlushPstore writes every changed namespace now (shutdown, hot upgrade).
func (s *Server) FlushPstore() {
	p := s.startPstore()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	p.saveLocked()
}

// getLocked returns the namespace, loading its file on first use.
func (p *pstore) getLocked(name string) *pstoreNS {
	if n := p.ns[name]; n != nil {
		return n
	}
	n := &pstoreNS{ttl: pstoreTTLDef, recs: map[string]PRecord{}}
	read := 0
	if raw, err := os.ReadFile(filepath.Join(p.dir, name+".json")); err == nil {
		var f pstoreFile
		if json.Unmarshal(raw, &f) == nil {
			if f.TTL >= pstoreTTLMin && f.TTL <= pstoreTTLMax {
				n.ttl = f.TTL
			}
			n.perm, n.last = f.Perm, f.Last
			for _, r := range f.Records {
				n.set(r)
			}
			read = len(f.Records)
		}
	}
	n.prune(pstoreNow())
	n.evict()
	fixed := n.fillRevs()
	n.dirty = len(n.recs) != read || fixed // rewrite a file that held expired rows
	p.ns[name] = n
	return n
}

func (n *pstoreNS) set(r PRecord) {
	if len(r.Value) == 0 {
		r.Value = json.RawMessage("null")
	}
	if old, ok := n.recs[r.Key]; ok {
		n.bytes -= len(old.Value)
	}
	n.recs[r.Key] = r
	n.bytes += len(r.Value)
	n.dirty = true
}

func (n *pstoreNS) drop(key string) bool {
	old, ok := n.recs[key]
	if ok {
		delete(n.recs, key)
		n.bytes -= len(old.Value)
		n.dirty = true
	}
	return ok
}

// prune drops records older than the namespace's ttl.
func (n *pstoreNS) prune(now time.Time) {
	if n.perm {
		return
	}
	cut := now.UnixMilli() - n.ttl*1000
	for k, r := range n.recs {
		if r.At < cut {
			n.drop(k)
		}
	}
}

// sorted returns the records newest at first, ties by key ascending.
func (n *pstoreNS) sorted() []PRecord {
	out := make([]PRecord, 0, len(n.recs))
	for _, r := range n.recs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// evict drops the oldest records until the namespace is within its caps.
func (n *pstoreNS) evict() {
	if n.perm {
		return // 永久 ns 不丢, 超上限在 PUT 时整批拒
	}
	if len(n.recs) <= pstoreMaxRecs && n.bytes <= pstoreMaxBytes {
		return
	}
	all := n.sorted()
	for i := len(all) - 1; i >= 0 && (len(n.recs) > pstoreMaxRecs || n.bytes > pstoreMaxBytes); i-- {
		n.drop(all[i].Key)
	}
}

// changedLocked schedules a save if none is pending.
func (p *pstore) changedLocked() {
	if p.timer != nil {
		return
	}
	p.timer = time.AfterFunc(pstoreSaveDelay, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.timer = nil
		if !p.saveLocked() {
			p.changedLocked() // try again later
		}
	})
}

// saveLocked writes each dirty namespace; false if any write failed.
func (p *pstore) saveLocked() bool {
	ok := true
	now := pstoreNow()
	for name, n := range p.ns {
		n.prune(now)
		if !n.dirty {
			continue
		}
		f := pstoreFile{TTL: n.ttl, Perm: n.perm, Last: n.last, Records: n.sorted()}
		if n.perm {
			f.TTL = 0
		}
		raw, _ := json.Marshal(f)
		if err := writeFile0600(filepath.Join(p.dir, name+".json"), raw); err != nil {
			log.Printf("pstore: save %s failed: %v", name, err)
			ok = false
			continue
		}
		n.dirty = false
	}
	return ok
}

func writeFile0600(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	os.Chmod(tmp, 0o600) // WriteFile keeps the mode of a file left over
	return os.Rename(tmp, path)
}
