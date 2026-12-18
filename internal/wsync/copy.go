package wsync

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
	"time"
)

// Copy is a container's working copy of a host workspace: the agent edits
// and tests it with its own tools, pulls the host's ops after a cursor and
// pushes its own edits back with the base they started from (based.go)
// Its state lives in <root>/.hxoa/copy, which no scan ever lists
type Copy struct {
	Root string
	st   copyState
}

type copyState struct {
	ID     string `json:"id"`     // this copy's origin in the host's log
	Cursor uint64 `json:"cursor"` // host seq applied here
	// Base is what the host had at each path when this copy last synced it
	Base map[string]baseFile `json:"base"`
	// Conflicts are paths both sides changed; the host's version waits in
	// theirs/ and the path is not pushed until it is resolved
	Conflicts map[string]bool `json:"conflicts,omitempty"`
	Home      bool            `json:"home,omitempty"` // pulled with hxoa -H: the home library
}

// baseFile is the synced hash plus the local file's size and mtime the last
// time it still had that content, so an unchanged file is not reread
type baseFile struct {
	Hash  string `json:"h"`
	Size  int64  `json:"s,omitempty"`
	MTime int64  `json:"t,omitempty"`
}

const copyDir = ".hxoa/copy"

func (c *Copy) stateFile() string { return filepath.Join(c.Root, copyDir, "state.json") }

// Theirs is where the host's side of a conflicted path is kept
func (c *Copy) Theirs(p string) string {
	return filepath.Join(c.Root, copyDir, "theirs", filepath.FromSlash(p))
}

func (c *Copy) ID() string     { return c.st.ID }
func (c *Copy) Home() bool     { return c.st.Home }
func (c *Copy) Cursor() uint64 { return c.st.Cursor }

// InitCopy makes dir a new, empty copy; It refuses a directory that has
// anything in it, so a pull never mixes with files it did not bring; In
// a fresh git repo the scan honours the .gitignore files the pull brings
func InitCopy(dir string, home bool) (*Copy, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if ents, err := os.ReadDir(abs); err == nil && len(ents) > 0 {
		return nil, errors.New(abs + " 不是空目录; 换一个空目录, 或在已有副本里直接 hxoa pull")
	}
	if err := os.MkdirAll(filepath.Join(abs, copyDir), 0o755); err != nil {
		return nil, err
	}
	if _, err := exec.LookPath("git"); err == nil {
		exec.Command("git", "-C", abs, "init", "-q").Run()
	}
	b := make([]byte, 6)
	rand.Read(b)
	c := &Copy{Root: abs, st: copyState{ID: "copy-" + hex.EncodeToString(b), Base: map[string]baseFile{}, Home: home}}
	return c, c.Save()
}

// FindCopy opens the copy that holds dir, looking upward
func FindCopy(dir string) (*Copy, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	for d := abs; ; d = filepath.Dir(d) {
		c := &Copy{Root: d}
		if _, err := os.Stat(c.stateFile()); err == nil {
			return c, c.load()
		}
		if filepath.Dir(d) == d {
			return nil, errors.New(abs + " 不在 hxoa pull 拉下的副本里")
		}
	}
}

func (c *Copy) Save() error { return writeJSON(c.stateFile(), c.st) }

// Lock takes the copy's lock, waiting while another hxoa holds it (a
// sync --watch and a push by hand), and rereads the state the other one
// may have changed; call the returned func to let go
func (c *Copy) Lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(c.Root, copyDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	if err := c.load(); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func (c *Copy) load() error {
	st := copyState{}
	if err := readJSON(c.stateFile(), &st); err != nil {
		return err
	}
	if st.Base == nil {
		st.Base = map[string]baseFile{}
	}
	c.st = st
	return nil
}

// local is the hash of the file at p now, "" when there is none
func (c *Copy) local(p string) (string, os.FileInfo, error) {
	abs, err := underRoot(c.Root, p)
	if err != nil {
		return "", nil, err
	}
	st, err := os.Lstat(abs)
	if os.IsNotExist(err) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if !st.Mode().IsRegular() {
		return "", st, errors.New("不是普通文件: " + p)
	}
	if b, ok := c.st.Base[p]; ok && b.MTime != 0 && b.MTime == st.ModTime().UnixNano() && b.Size == st.Size() {
		return b.Hash, st, nil
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", st, err
	}
	return hashOf(data), st, nil
}

// synced records that p holds the host's content h (h "" means gone)
func (c *Copy) synced(p, h string) {
	if h == "" {
		delete(c.st.Base, p)
		return
	}
	b := baseFile{Hash: h}
	if st, err := os.Lstat(filepath.Join(c.Root, filepath.FromSlash(p))); err == nil {
		if lh, _, _ := c.local(p); lh == h {
			b.Size, b.MTime = st.Size(), st.ModTime().UnixNano()
		}
	}
	c.st.Base[p] = b
}

// Pulled applies the host's ops in order and moves the cursor to next. An
// op lands where this copy has not changed the path since it last synced
// it; where both sides changed it the local file stays, the host's version
// goes to theirs/ and the path is returned as a conflict
func (c *Copy) Pulled(ops []WireOp, next uint64) (conflicts []string, err error) {
	for _, w := range ops {
		if err := w.valid(LimitMaxBytes); err != nil {
			return conflicts, err
		}
	}
	for _, w := range ops {
		if w.Kind == KindRename {
			if hit, err := c.take(w.From, "", nil, 0); err != nil {
				return conflicts, err
			} else if hit {
				conflicts = append(conflicts, w.From)
			}
		}
		if w.Kind == KindMkdir || (w.hasData() && w.Stale) {
			continue // a later op carries the content
		}
		h, data := w.Hash, w.Data
		if w.Kind == KindDelete {
			h, data = "", nil
		}
		hit, err := c.take(w.Path, h, data, w.Mode)
		if err != nil {
			return conflicts, err
		}
		if hit {
			conflicts = append(conflicts, w.Path)
		}
	}
	c.st.Cursor = next
	return conflicts, c.Save()
}

// take brings the host's content h (data) to p; reports a conflict. A path
// that is not a plain file in the copy, or leads out of it through a link
// the agent made, is a conflict too: nothing is written through it
func (c *Copy) take(p, h string, data []byte, mode uint32) (bool, error) {
	cur, _, err := c.local(p)
	base := c.st.Base[p].Hash
	abs := filepath.Join(c.Root, filepath.FromSlash(p))
	switch {
	case err != nil:
		return c.conflict(p, h, data, mode)
	case cur == h:
	case cur == base && h == "":
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			return false, err
		}
		removeEmptyParents(c.Root, abs)
	case cur == base:
		if _, err := put(abs, data, mode); err != nil {
			return false, err
		}
	default:
		return c.conflict(p, h, data, mode)
	}
	c.synced(p, h)
	return false, nil
}

// conflict keeps the local p and puts the host's version in theirs/
func (c *Copy) conflict(p, h string, data []byte, mode uint32) (bool, error) {
	if c.st.Conflicts == nil {
		c.st.Conflicts = map[string]bool{}
	}
	c.st.Conflicts[p] = true
	t := c.Theirs(p)
	os.Remove(t)
	if h != "" {
		if _, err := put(t, data, mode); err != nil {
			return false, err
		}
	}
	c.synced(p, h)
	return true, nil
}

// Changes lists the local edits not yet pushed, as ops carrying their base;
// a file gone and a new one with its content become a rename; conflicted
// paths are left out until Resolve. Every path the host sent counts, even
// one the copy's listing skips (a tracked file under build/), so new files
// follow the scan rules and synced ones always go back. Files over
// DefaultMaxBytes cannot be pushed: tooBig are synced ones, edits that stay
// pending; skipped are new ones, outside the scan rules as on the host
func (c *Copy) Changes() (ops []WireOp, tooBig, skipped []string, err error) {
	files, _, err := listTree(c.Root, DefaultExclude)
	if err != nil {
		return nil, nil, nil, err
	}
	listed := map[string]bool{}
	for _, p := range files {
		listed[p] = true
	}
	for p := range c.st.Base {
		if !listed[p] {
			if _, err := os.Lstat(filepath.Join(c.Root, filepath.FromSlash(p))); err == nil {
				files = append(files, p)
			}
		}
	}
	seen := map[string]bool{}
	now := time.Now().UnixNano()
	for _, p := range files {
		seen[p] = true
		if c.st.Conflicts[p] {
			continue
		}
		if st, err := os.Lstat(filepath.Join(c.Root, filepath.FromSlash(p))); err == nil && st.Mode().IsRegular() && st.Size() > DefaultMaxBytes {
			if _, ok := c.st.Base[p]; ok {
				tooBig = append(tooBig, p) // the host never sends one this big, so it is an edit here
			} else {
				skipped = append(skipped, p)
			}
			continue
		}
		h, st, err := c.local(p)
		if err != nil || st == nil {
			continue
		}
		base, ok := c.st.Base[p]
		if ok && base.Hash == h {
			if base.MTime == 0 {
				c.synced(p, h)
			}
			continue
		}
		data, err := os.ReadFile(filepath.Join(c.Root, filepath.FromSlash(p)))
		if err != nil || hashOf(data) != h {
			continue // changing under us; the next scan sends it
		}
		kind := KindWrite
		if !ok {
			kind = KindCreate
		}
		ops = append(ops, WireOp{Op: Op{Kind: kind, Path: p, Hash: h, Size: int64(len(data)), Mode: fileMode(st), TS: now}, Base: base.Hash, Data: data})
	}
	for p, b := range c.st.Base {
		if seen[p] || c.st.Conflicts[p] {
			continue
		}
		ops = append(ops, WireOp{Op: Op{Kind: KindDelete, Path: p, TS: now}, Base: b.Hash})
	}
	ops = pairCopyRenames(ops)
	sort.Slice(ops, func(i, j int) bool { return ops[i].Path < ops[j].Path })
	return ops, tooBig, skipped, nil
}

func pairCopyRenames(ops []WireOp) []WireOp {
	creates := map[string][]int{}
	for i, o := range ops {
		if o.Kind == KindCreate {
			creates[o.Hash] = append(creates[o.Hash], i)
		}
	}
	used := map[int]bool{}
	var out []WireOp
	for _, o := range ops {
		if o.Kind != KindDelete {
			continue
		}
		if len(creates[o.Base]) == 0 {
			out = append(out, o)
			continue
		}
		i := creates[o.Base][0]
		creates[o.Base] = creates[o.Base][1:]
		used[i] = true
		r := ops[i]
		r.Kind, r.From, r.Base = KindRename, o.Path, o.Base
		out = append(out, r)
	}
	for i, o := range ops {
		if o.Kind != KindDelete && !used[i] {
			out = append(out, o)
		}
	}
	return out
}

// Pushed records the host's answer to a push of ops
func (c *Copy) Pushed(ops []WireOp, res []Pushed) error {
	byPath := map[string]WireOp{}
	for _, o := range ops {
		byPath[o.Path] = o
	}
	for _, r := range res {
		o, ok := byPath[r.Path]
		if !ok || r.Status != Applied {
			continue
		}
		if o.Kind == KindRename {
			delete(c.st.Base, o.From)
		}
		h := o.Hash
		if o.Kind == KindDelete {
			h = ""
		}
		c.synced(o.Path, h)
	}
	return c.Save()
}

// ConflictPaths lists the paths waiting on Resolve
func (c *Copy) ConflictPaths() []string {
	var out []string
	for p := range c.st.Conflicts {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Resolve marks paths merged: they push again on top of the host's version
func (c *Copy) Resolve(paths ...string) error {
	for _, p := range paths {
		if !c.st.Conflicts[p] {
			return errors.New(p + " 没有冲突")
		}
		delete(c.st.Conflicts, p)
		os.Remove(c.Theirs(p))
	}
	return c.Save()
}

var copyID = regexp.MustCompile(`^copy-[0-9a-f]{6,32}$`)

// ValidCopyID checks an origin a copy sends
func ValidCopyID(s string) bool { return copyID.MatchString(s) }
