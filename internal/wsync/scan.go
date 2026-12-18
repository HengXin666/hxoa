package wsync

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// list returns the files a scan looks at; In a git repo that is git's own
// answer, so every .gitignore, info/exclude and global exclude applies:
// tracked files (even when deleted, so the delete is seen) plus untracked,
// not ignored ones; Elsewhere it walks the tree and also reports empty
// directories; Exclude applies to untracked files only
func (r *Replica) list() (files, dirs []string, err error) {
	return listTree(r.cfg.Root, r.cfg.Exclude)
}

func listTree(root string, exclude []string) (files, dirs []string, err error) {
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		return listGit(root, exclude)
	}
	return listWalk(root, exclude)
}

func listGit(root string, exclude []string) (files, dirs []string, err error) {
	tracked, err := gitZ(root, "ls-files", "-z", "-c")
	if err != nil {
		return nil, nil, err
	}
	untracked, err := gitZ(root, "ls-files", "-z", "-o", "--exclude-standard")
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	add := func(p string, extra bool) {
		if seen[p] || strings.HasSuffix(p, "/") {
			return
		}
		if _, err := cleanRel(p); err != nil || (extra && excluded(p, exclude)) {
			return
		}
		seen[p] = true
		files = append(files, p)
	}
	for _, p := range tracked {
		add(p, false)
	}
	for _, p := range untracked {
		add(p, true)
	}
	return files, nil, nil
}

func listWalk(root string, exclude []string) (files, dirs []string, err error) {
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, root+string(os.PathSeparator)))
		if _, cerr := cleanRel(rel); cerr != nil || excluded(rel, exclude) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if ents, _ := os.ReadDir(p); len(ents) == 0 {
				dirs = append(dirs, rel)
			}
			return nil
		}
		files = append(files, rel)
		return nil
	})
	return files, dirs, err
}

func excluded(rel string, exclude []string) bool {
	for _, seg := range strings.Split(rel, "/") {
		for _, x := range exclude {
			if seg == x {
				return true
			}
		}
	}
	return false
}

func gitZ(dir string, args ...string) ([]string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.quotepath=off"}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var res []string
	for _, b := range bytes.Split(out, []byte{0}) {
		if len(b) > 0 {
			res = append(res, string(b))
		}
	}
	return res, nil
}

// Branch is the checked-out branch of the root, "" when detached or not git
func (r *Replica) Branch() string {
	out, err := exec.Command("git", "-C", r.cfg.Root, "symbolic-ref", "--short", "-q", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// observe compares one path on disk with the index and returns the op that
// change makes, or nil; A file that is now too big, a symlink or a special
// file drops out of the index without an op, the same as an ignored file
func (r *Replica) observe(rel string) *Op {
	e := r.idx[rel]
	abs, err := r.abs(rel)
	if err != nil {
		return nil
	}
	st, err := os.Lstat(abs)
	if os.IsNotExist(err) {
		if e.live() {
			return &Op{Kind: KindDelete, Path: rel, TS: r.nextTS(rel, r.hubNow())}
		}
		return nil
	}
	if err != nil {
		return nil
	}
	if st.IsDir() {
		if e.live() && e.Dir {
			return nil
		}
		if e.live() {
			delete(r.idx, rel)
			r.dirty = true
		}
		return nil
	}
	if !st.Mode().IsRegular() || st.Size() > r.cfg.MaxBytes {
		if e != nil && !e.Gone {
			delete(r.idx, rel)
			r.dirty = true
		}
		return nil
	}
	mode := fileMode(st)
	mt := st.ModTime().UnixNano()
	if e.live() && !e.Dir && e.MTime == mt && e.Size == st.Size() && e.Mode == mode {
		return nil
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil
	}
	h := hashOf(data)
	if e.live() && !e.Dir && e.Hash == h && e.Mode == mode {
		e.MTime, e.Size = mt, st.Size()
		r.dirty = true
		return nil
	}
	kind := KindWrite
	if !e.live() {
		kind = KindCreate
	}
	return &Op{Kind: kind, Path: rel, Hash: h, Size: int64(len(data)), Mode: mode, TS: r.nextTS(rel, r.toHub(mt))}
}

func fileMode(st os.FileInfo) uint32 {
	if runtime.GOOS == "windows" {
		return 0
	}
	return uint32(st.Mode().Perm())
}

// commit records an op observed on disk, filling the index entry from it
func (r *Replica) commit(o Op) error {
	e := &Entry{Hash: o.Hash, Size: o.Size, Mode: o.Mode}
	switch o.Kind {
	case KindDelete:
		e = &Entry{Gone: true}
	case KindMkdir:
		e = &Entry{Dir: true}
	case KindRename:
		r.idx[o.From] = &Entry{Gone: true, TS: o.TS, Origin: r.cfg.Node}
	}
	if abs, err := r.abs(o.Path); err == nil && e.Hash != "" {
		if st, err := os.Lstat(abs); err == nil {
			e.MTime = st.ModTime().UnixNano()
		}
	}
	return r.record(o, e)
}

// refresh brings one path's index entry up to date with the disk before an
// incoming op is weighed against it, so a local edit not yet scanned is
// recorded with its own time instead of being overwritten unseen
func (r *Replica) refresh(rel string) error {
	if o := r.observe(rel); o != nil {
		return r.commit(*o)
	}
	return nil
}

// Scan records every change on disk since the last scan as ops and returns
// how many it recorded; A delete and a create of the same content in one
// scan become a rename
func (r *Replica) Scan() (int, error) {
	files, dirs, err := r.list()
	if err != nil {
		return 0, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastScan = r.cfg.Now()
	seen := map[string]bool{}
	var ops []Op
	for _, f := range files {
		seen[f] = true
		if o := r.observe(f); o != nil {
			ops = append(ops, *o)
		}
	}
	for _, d := range dirs {
		seen[d] = true
		if !r.idx[d].live() {
			ops = append(ops, Op{Kind: KindMkdir, Path: d, TS: r.nextTS(d, r.hubNow())})
		}
	}
	for p, e := range r.idx {
		if !e.live() || seen[p] {
			continue
		}
		abs, err := r.abs(p)
		if err != nil {
			continue
		}
		if _, err := os.Lstat(abs); err == nil {
			if !e.Dir {
				delete(r.idx, p) // still there but no longer synced (ignored, excluded)
				r.dirty = true
			}
			continue
		}
		ops = append(ops, Op{Kind: KindDelete, Path: p, TS: r.nextTS(p, r.hubNow())})
	}
	ops = r.pairRenames(ops)
	sort.Slice(ops, func(i, j int) bool { return ops[i].Path < ops[j].Path })
	for _, o := range ops {
		if err := r.commit(o); err != nil {
			return 0, err
		}
	}
	return len(ops), r.saveLocked()
}

func (r *Replica) pairRenames(ops []Op) []Op {
	creates := map[string][]int{}
	for i, o := range ops {
		if o.Kind == KindCreate {
			creates[o.Hash] = append(creates[o.Hash], i)
		}
	}
	used := map[int]bool{}
	var out []Op
	for _, o := range ops {
		if o.Kind != KindDelete {
			continue
		}
		e := r.idx[o.Path]
		if e == nil || e.Dir || len(creates[e.Hash]) == 0 {
			out = append(out, o)
			continue
		}
		i := creates[e.Hash][0]
		creates[e.Hash] = creates[e.Hash][1:]
		used[i] = true
		c := ops[i]
		ts := max(r.nextTS(c.Path, r.hubNow()), r.nextTS(o.Path, r.hubNow()))
		out = append(out, Op{Kind: KindRename, From: o.Path, Path: c.Path, Hash: c.Hash, Size: c.Size, Mode: c.Mode, TS: ts})
	}
	for i, o := range ops {
		if o.Kind != KindDelete && !used[i] {
			out = append(out, o)
		}
	}
	return out
}

// ScanIfOlder scans unless the last scan is younger than d
func (r *Replica) ScanIfOlder(d time.Duration) error {
	r.mu.Lock()
	fresh := r.cfg.Now().Sub(r.lastScan) < d
	r.mu.Unlock()
	if fresh {
		return nil
	}
	_, err := r.Scan()
	return err
}
