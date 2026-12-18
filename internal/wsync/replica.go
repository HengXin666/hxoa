package wsync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Entry is what a replica last knew about one path; TS and Origin are the
// op that set it; MTime and Size are the local file at that moment, for the
// quick unchanged check; Gone is a tombstone so a late, older write loses
type Entry struct {
	Hash   string `json:"h,omitempty"`
	Size   int64  `json:"s,omitempty"`
	Mode   uint32 `json:"m,omitempty"`
	MTime  int64  `json:"t,omitempty"`
	TS     int64  `json:"ts"`
	Origin string `json:"o"`
	Dir    bool   `json:"d,omitempty"`
	Gone   bool   `json:"x,omitempty"`
}

func (e *Entry) live() bool { return e != nil && !e.Gone }

// Config is one side of one workspace
type Config struct {
	Root     string   // the workspace directory
	State    string   // this replica's own directory for its log and index
	Node     string   // this side's id, stamped on every op it records
	Hub      bool     // wins ties and relays what it applies into its log
	MaxBytes int64    // bigger files are not synced
	Exclude  []string // path segments skipped among untracked files
	Now      func() time.Time
}

// meta is the small durable state next to the log: the log's last seq even
// when compaction emptied it, the client's cursors and the clock offset
type meta struct {
	Last   uint64 `json:"last"`
	Pushed uint64 `json:"pushed"` // own seq the hub has acknowledged
	Pulled uint64 `json:"pulled"` // hub seq applied here
	Offset int64  `json:"offset"` // hub clock minus local clock, ns
}

// Replica is one workspace on one side; All methods are safe to call from
// several goroutines
type Replica struct {
	cfg      Config
	mu       sync.Mutex
	idx      map[string]*Entry
	log      *opLog
	meta     meta
	dirty    bool
	lastScan time.Time
}

const (
	DefaultMaxBytes = 4 << 20
	// LimitMaxBytes keeps one file inside a push body the hub accepts
	LimitMaxBytes = 16 << 20
)

func Open(cfg Config) (*Replica, error) {
	if cfg.Node == "" || cfg.Root == "" || cfg.State == "" {
		return nil, errors.New("wsync: Root, State, Node 都要有")
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	cfg.MaxBytes = min(cfg.MaxBytes, LimitMaxBytes)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if err := os.MkdirAll(cfg.State, 0o700); err != nil {
		return nil, err
	}
	r := &Replica{cfg: cfg, idx: map[string]*Entry{}}
	if err := readJSON(r.file("meta.json"), &r.meta); err != nil {
		return nil, err
	}
	if err := readJSON(r.file("index.json"), &r.idx); err != nil {
		return nil, err
	}
	l, err := openLog(r.file("ops.jsonl"), r.meta.Last)
	if err != nil {
		return nil, err
	}
	r.log = l
	return r, nil
}

func (r *Replica) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.saveLocked()
	r.log.close()
}

func (r *Replica) file(name string) string { return filepath.Join(r.cfg.State, name) }

// hubNow is the current time on the hub's clock
func (r *Replica) hubNow() int64 { return r.cfg.Now().UnixNano() + r.meta.Offset }

// toHub moves a local clock reading onto the hub's clock, never past now
func (r *Replica) toHub(local int64) int64 {
	return min(local+r.meta.Offset, r.hubNow())
}

// record appends an op made on this side, or applied here for a container
// copy when o names that copy as its origin, and updates the index
func (r *Replica) record(o Op, e *Entry) error {
	if o.Origin == "" {
		o.Origin = r.cfg.Node
	}
	e.TS, e.Origin = o.TS, o.Origin
	o, err := r.log.append(o)
	if err != nil {
		return err
	}
	r.meta.Last = o.Seq
	r.idx[o.Path] = e
	r.dirty = true
	return nil
}

// nextTS keeps a path's own ops strictly increasing in time
func (r *Replica) nextTS(p string, ts int64) int64 {
	if e := r.idx[p]; e != nil && ts <= e.TS {
		return e.TS + 1
	}
	return ts
}

func (r *Replica) saveLocked() error {
	if !r.dirty {
		return nil
	}
	r.meta.Last = max(r.meta.Last, r.log.last)
	if err := writeJSON(r.file("index.json"), r.idx); err != nil {
		return err
	}
	if err := writeJSON(r.file("meta.json"), r.meta); err != nil {
		return err
	}
	r.dirty = false
	return nil
}

// Save persists the index and cursors; the log is already on disk
func (r *Replica) Save() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.saveLocked()
}

// abs maps a clean relative path into the root and refuses one whose
// existing part resolves outside it through a symlink
func (r *Replica) abs(rel string) (string, error) { return underRoot(r.cfg.Root, rel) }

func underRoot(root, rel string) (string, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	probe := filepath.Dir(full)
	for {
		if _, err := os.Lstat(probe); err == nil {
			break
		}
		probe = filepath.Dir(probe)
	}
	real, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return "", err
	}
	if real != root && !strings.HasPrefix(real, root+string(os.PathSeparator)) {
		return "", errors.New("路径越出工作区: " + rel)
	}
	return full, nil
}

// put writes a file atomically: a temp file in the same directory, then
// rename over the target
func put(abs string, data []byte, mode uint32) (os.FileInfo, error) {
	if st, err := os.Lstat(abs); err == nil && st.IsDir() {
		return nil, errors.New("目标是目录: " + abs)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), tempPrefix+"sync-*")
	if err != nil {
		return nil, err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if mode == 0 {
		mode = 0o644
	}
	os.Chmod(tmp.Name(), os.FileMode(mode))
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), abs)
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return nil, werr
	}
	return os.Lstat(abs)
}

// removeEmptyParents deletes directories left empty by a delete, up to root
func removeEmptyParents(root, abs string) {
	for d := filepath.Dir(abs); d != root && strings.HasPrefix(d, root); d = filepath.Dir(d) {
		if os.Remove(d) != nil {
			return
		}
	}
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp") // unique: two processes may save at once
	if err != nil {
		return err
	}
	_, err = tmp.Write(raw)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// Status is what the panel and CLI show about one replica
type Status struct {
	Files    int       `json:"files"`
	Seq      uint64    `json:"seq"`
	Pending  int       `json:"pending"` // own ops the hub has not acknowledged (client only)
	Pushed   uint64    `json:"pushed,omitempty"`
	Pulled   uint64    `json:"pulled,omitempty"`
	OffsetMS int64     `json:"offset_ms"`
	LastScan time.Time `json:"last_scan,omitempty"`
}

func (r *Replica) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{Seq: r.log.last, OffsetMS: r.meta.Offset / int64(time.Millisecond), LastScan: r.lastScan}
	for _, e := range r.idx {
		if e.live() && !e.Dir {
			st.Files++
		}
	}
	if !r.cfg.Hub {
		st.Pending = len(r.log.after(r.meta.Pushed))
		st.Pushed, st.Pulled = r.meta.Pushed, r.meta.Pulled
	}
	return st
}
