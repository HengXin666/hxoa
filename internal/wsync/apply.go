package wsync

import (
	"errors"
	"os"
	"path/filepath"
)

// Since returns this replica's ops after seq, skipping those that came from
// origin (they would only echo back), with the content read from disk now
// It stops before maxBytes of content; next is the seq to ask after next
// time and more says whether ops are left
func (r *Replica) Since(after uint64, origin string, maxBytes int) (ops []WireOp, next uint64, more bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next = after
	size := 0
	for _, o := range r.log.after(after) {
		if o.Origin == origin {
			next = o.Seq
			continue
		}
		w := WireOp{Op: o}
		if o.hasData() {
			w.Data, w.Stale = r.content(o)
			if len(ops) > 0 && size+len(w.Data) > maxBytes {
				return ops, next, true
			}
			size += len(w.Data)
		}
		ops = append(ops, w)
		next = o.Seq
	}
	return ops, next, false
}

// content reads an op's file and reports it stale when the disk no longer
// holds the content the op names
func (r *Replica) content(o Op) ([]byte, bool) {
	abs, err := r.abs(o.Path)
	if err != nil {
		return nil, true
	}
	b, err := os.ReadFile(abs)
	if err != nil || int64(len(b)) != o.Size || hashOf(b) != o.Hash {
		return nil, true
	}
	return b, false
}

// Result counts what Apply did with a batch
type Result struct {
	Applied int `json:"applied"`
	Skipped int `json:"skipped"` // older than what this side has, stale or echoes
}

// Apply replays the peer's ops in order; For each path the later TS wins;
// on a tie the hub's version stays; A hub writes every op it applied into
// its own log under a new seq, keeping the op's origin, so other clients get
// it and the sender never sees it again
func (r *Replica) Apply(ops []WireOp) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var res Result
	for _, w := range ops {
		if err := w.valid(r.cfg.MaxBytes); err != nil {
			return res, err
		}
	}
	for _, w := range ops {
		if w.Origin == r.cfg.Node {
			res.Skipped++
			continue
		}
		changed, err := r.apply(w)
		if err != nil {
			return res, errors.New(w.Path + ": " + err.Error())
		}
		if !changed {
			res.Skipped++
			continue
		}
		res.Applied++
		if r.cfg.Hub {
			o, err := r.log.append(w.Op)
			if err != nil {
				return res, err
			}
			r.meta.Last = o.Seq
		}
		r.dirty = true
	}
	return res, r.saveLocked()
}

// wins says whether an incoming op beats what this side has at p
func (r *Replica) wins(p string, w WireOp) (bool, error) {
	if err := r.refresh(p); err != nil {
		return false, err
	}
	e := r.idx[p]
	switch {
	case e != nil && e.TS == w.TS && e.Origin == w.Origin:
		return false, nil // already has exactly this op: a retry or a relay
	case e == nil || w.TS > e.TS:
		return true, nil
	case w.TS == e.TS:
		return !r.cfg.Hub, nil
	}
	return false, nil
}

func (r *Replica) apply(w WireOp) (bool, error) {
	switch w.Kind {
	case KindMkdir:
		return r.applyMkdir(w)
	case KindDelete:
		return r.applyDelete(w.Path, w)
	case KindCreate, KindWrite:
		if w.Stale {
			return false, nil
		}
		return r.applyWrite(w.Path, w)
	}
	// rename: the source goes and the target gets the content, each only
	// where the op is newer than this side's own version
	wf, err := r.wins(w.From, w)
	if err != nil {
		return false, err
	}
	wt, err := r.wins(w.Path, w)
	if err != nil {
		return false, err
	}
	changed := false
	if wt && wf && r.idx[w.From].live() && r.idx[w.From].Hash == w.Hash {
		if ok, err := r.moveLocal(w); err != nil || ok {
			return ok, err
		}
	}
	if wt && !w.Stale {
		if changed, err = r.applyWrite(w.Path, w); err != nil {
			return false, err
		}
	}
	if wf {
		c, err := r.applyDelete(w.From, w)
		if err != nil {
			return false, err
		}
		changed = changed || c
	}
	return changed, nil
}

func (r *Replica) moveLocal(w WireOp) (bool, error) {
	from, err := r.abs(w.From)
	if err != nil {
		return false, err
	}
	to, err := r.abs(w.Path)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	if err := os.Rename(from, to); err != nil {
		return false, nil // fall back to writing the content
	}
	r.removeEmpty(from)
	st, err := os.Lstat(to)
	if err != nil {
		return false, err
	}
	r.idx[w.From] = &Entry{Gone: true, TS: w.TS, Origin: w.Origin}
	r.idx[w.Path] = &Entry{Hash: w.Hash, Size: w.Size, Mode: fileMode(st), MTime: st.ModTime().UnixNano(), TS: w.TS, Origin: w.Origin}
	return true, nil
}

func (r *Replica) applyWrite(p string, w WireOp) (bool, error) {
	ok, err := r.wins(p, w)
	if err != nil || !ok {
		return false, err
	}
	e := r.idx[p]
	if e.live() && !e.Dir && e.Hash == w.Hash && e.Mode == w.Mode {
		e.TS, e.Origin = w.TS, w.Origin
		return true, nil
	}
	abs, err := r.abs(p)
	if err != nil {
		return false, err
	}
	st, err := put(abs, w.Data, w.Mode)
	if err != nil {
		return false, err
	}
	r.idx[p] = &Entry{Hash: w.Hash, Size: w.Size, Mode: fileMode(st), MTime: st.ModTime().UnixNano(), TS: w.TS, Origin: w.Origin}
	return true, nil
}

func (r *Replica) applyDelete(p string, w WireOp) (bool, error) {
	ok, err := r.wins(p, w)
	if err != nil || !ok {
		return false, err
	}
	abs, err := r.abs(p)
	if err != nil {
		return false, err
	}
	if st, err := os.Lstat(abs); err == nil {
		if st.IsDir() {
			os.Remove(abs) // only when empty; a directory with files stays
		} else if err := os.Remove(abs); err != nil {
			return false, err
		}
		r.removeEmpty(abs)
	}
	r.idx[p] = &Entry{Gone: true, TS: w.TS, Origin: w.Origin}
	return true, nil
}

func (r *Replica) applyMkdir(w WireOp) (bool, error) {
	ok, err := r.wins(w.Path, w)
	if err != nil || !ok {
		return false, err
	}
	abs, err := r.abs(w.Path)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return false, err
	}
	r.idx[w.Path] = &Entry{Dir: true, TS: w.TS, Origin: w.Origin}
	return true, nil
}

func (r *Replica) removeEmpty(abs string) {
	if root, err := filepath.EvalSymlinks(r.cfg.Root); err == nil {
		removeEmptyParents(root, abs)
	}
}
