package wsync

import (
	"errors"
	"os"
	"path/filepath"
)

// A container copy (copy.go) pushes its edits back as ops that name the
// content it started from (Base); the host applies one only while its own
// file still has that content, so nothing changed on the host meanwhile is
// overwritten. Applied ops go into the host's log under the copy's origin,
// so that copy's pulls skip them and every other reader gets them

// Outcome is what happened to one pushed op
type Outcome string

const (
	Applied  Outcome = "ok"
	Conflict Outcome = "conflict" // the host's file is no longer Base; Hash is what it is now
	Refused  Outcome = "refused"  // not allowed or not applicable; Error says why
)

// Pushed is the reply for one pushed op
type Pushed struct {
	Path   string  `json:"path"`
	Status Outcome `json:"status"`
	Hash   string  `json:"hash,omitempty"` // conflict: the host's current hash, "" when it has no file
	Error  string  `json:"error,omitempty"`
}

// CopyPushReq is POST /v1/ws/push; Base on each op is the content hash the
// copy last synced for its path ("" when the host had no file); for a
// rename it is the hash of From
type CopyPushReq struct {
	Origin string   `json:"origin"`
	Ops    []WireOp `json:"ops"`
}

type CopyPushReply struct {
	OK      bool     `json:"ok"`
	Results []Pushed `json:"results"`
}

// PushBased applies a copy's ops in order and reports each one
func (r *Replica) PushBased(origin string, ops []WireOp) ([]Pushed, error) {
	if origin == "" || origin == r.cfg.Node {
		return nil, errors.New("副本来源不能为空或与本机相同")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Pushed, 0, len(ops))
	for _, w := range ops {
		out = append(out, r.pushOne(origin, w))
	}
	return out, r.saveLocked()
}

func (r *Replica) pushOne(origin string, w WireOp) Pushed {
	res := Pushed{Path: w.Path, Status: Refused}
	w.Origin, w.TS = origin, r.hubNow()
	if err := w.valid(r.cfg.MaxBytes); err != nil {
		res.Error = err.Error()
		return res
	}
	if w.Kind == KindMkdir || w.Stale {
		res.Error = "副本只推文件的写入, 删除和改名"
		return res
	}
	from := w.Path
	if w.Kind == KindRename {
		from = w.From
	}
	for _, p := range w.paths() {
		if err := r.refresh(p); err != nil {
			res.Error = err.Error()
			return res
		}
	}
	cur, err := r.diskHash(from)
	if err == nil && w.Kind == KindRename {
		_, err = r.diskHash(w.Path)
	}
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if done, err := r.landed(w, cur); err != nil || done {
		if err != nil {
			res.Error = err.Error()
			return res
		}
		res.Status, res.Hash = Applied, w.Hash
		return res
	}
	if cur != w.Base {
		res.Status, res.Hash = Conflict, cur
		return res
	}
	if w.Kind == KindRename {
		if to, err := r.diskHash(w.Path); err != nil || to != "" {
			res.Status, res.Hash, res.Error = Conflict, to, "目标已存在"
			if err != nil {
				res.Status, res.Error = Refused, err.Error()
			}
			return res
		}
	}
	// hash again just before writing, so an edit on the host since the check
	// above conflicts too; what lands between this and the rename is the
	// window the host's own sync (Apply) also has
	if now, err := r.diskHash(from); err != nil || now != cur {
		res.Status, res.Hash = Conflict, now
		return res
	}
	if err := r.land(w); err != nil {
		res.Error = err.Error()
		return res
	}
	res.Status, res.Hash = Applied, w.Hash
	return res
}

// landed says the host already holds what the op leads to, as after a push
// whose reply was lost: a retry then succeeds instead of conflicting
func (r *Replica) landed(w WireOp, cur string) (bool, error) {
	switch w.Kind {
	case KindDelete:
		return cur == "" && w.Base != "", nil
	case KindRename:
		if cur != "" {
			return false, nil
		}
		to, err := r.diskHash(w.Path)
		return to == w.Hash, err
	}
	return cur == w.Hash && cur != w.Base, nil
}

// diskHash is the hash of the file at p now, "" when there is none
func (r *Replica) diskHash(p string) (string, error) {
	abs, err := r.abs(p)
	if err != nil {
		return "", err
	}
	st, err := os.Lstat(abs)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("不是普通文件: " + p)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	return hashOf(b), nil
}

// land changes the disk for an op already checked against Base and records it
func (r *Replica) land(w WireOp) error {
	abs, err := r.abs(w.Path)
	if err != nil {
		return err
	}
	o := w.Op
	o.TS = r.nextTS(o.Path, o.TS)
	switch o.Kind {
	case KindDelete:
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			return err
		}
		r.removeEmpty(abs)
		return r.record(o, &Entry{Gone: true})
	case KindRename:
		src, err := r.abs(o.From)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		if err := os.Rename(src, abs); err != nil {
			return err
		}
		r.removeEmpty(src)
		o.TS = r.nextTS(o.From, o.TS)
		r.idx[o.From] = &Entry{Gone: true, TS: o.TS, Origin: o.Origin}
	default:
		if _, err := put(abs, w.Data, w.Mode); err != nil {
			return err
		}
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	o.Mode = fileMode(st)
	return r.record(o, &Entry{Hash: o.Hash, Size: o.Size, Mode: o.Mode, MTime: st.ModTime().UnixNano()})
}
