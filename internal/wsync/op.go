// Package wsync keeps one workspace directory in step with a peer through an
// ordered, persisted log of file operations; one side is the hub (the VPS):
// it wins ties and relays what it applies; the other side is a client that
// pushes its own operations and pulls the hub's
package wsync

import (
	"errors"
	"path"
	"strings"
)

// Kind is what an operation does to its path
type Kind string

const (
	KindCreate Kind = "create"
	KindWrite  Kind = "write"
	KindDelete Kind = "delete"
	KindRename Kind = "rename" // From moves to Path, content Hash
	KindMkdir  Kind = "mkdir"
)

// Op is one file change; TS is unix nanoseconds on the hub's clock, so both
// sides compare times on one scale; Seq orders the ops of the log that holds
// it and is reassigned when a hub relays an op into its own log
type Op struct {
	Seq    uint64 `json:"seq"`
	Origin string `json:"origin"`
	Kind   Kind   `json:"kind"`
	Path   string `json:"path"`
	From   string `json:"from,omitempty"`
	Hash   string `json:"hash,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Mode   uint32 `json:"mode,omitempty"`
	TS     int64  `json:"ts"`
}

// WireOp is an op on the wire; Data is the content for create, write and
// rename; Stale means the sender's file has changed since, so a later op
// carries the content and this one only advances the cursor; Base is set
// only on a container copy's push (based.go)
type WireOp struct {
	Op
	Base  string `json:"base,omitempty"`
	Data  []byte `json:"data,omitempty"`
	Stale bool   `json:"stale,omitempty"`
}

func (o Op) paths() []string {
	if o.Kind == KindRename {
		return []string{o.From, o.Path}
	}
	return []string{o.Path}
}

func (o Op) hasData() bool {
	return o.Kind == KindCreate || o.Kind == KindWrite || o.Kind == KindRename
}

// hardExcluded are path segments never synced: git's own store, hxoa's state
// and worktrees, and dependency trees
var hardExcluded = map[string]bool{".git": true, ".hxoa": true, ".hxoa-wt": true, ".wt": true, "node_modules": true}

// tempPrefix marks hxoa's in-flight temp files (fsops and replay alike)
const tempPrefix = ".hxoa-"

// cleanRel checks a workspace-relative slash path from the wire or from git
func cleanRel(p string) (string, error) {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return "", errors.New("非法路径: " + p)
	}
	c := path.Clean(p)
	if c != p || c == "." {
		return "", errors.New("非法路径: " + p)
	}
	for _, seg := range strings.Split(c, "/") {
		if seg == ".." || hardExcluded[seg] {
			return "", errors.New("不同步的路径: " + p)
		}
	}
	if strings.HasPrefix(path.Base(c), tempPrefix) {
		return "", errors.New("不同步的临时文件: " + p)
	}
	return c, nil
}

// valid checks an incoming op before anything touches the disk
func (w WireOp) valid(maxBytes int64) error {
	switch w.Kind {
	case KindCreate, KindWrite, KindDelete, KindRename, KindMkdir:
	default:
		return errors.New("未知操作: " + string(w.Kind))
	}
	for _, p := range w.paths() {
		if _, err := cleanRel(p); err != nil {
			return err
		}
	}
	if w.Origin == "" || w.TS <= 0 {
		return errors.New("操作缺少来源或时间: " + w.Path)
	}
	if !w.hasData() || w.Stale {
		return nil
	}
	if w.Size > maxBytes || int64(len(w.Data)) != w.Size {
		return errors.New("内容大小不符: " + w.Path)
	}
	if hashOf(w.Data) != w.Hash {
		return errors.New("内容哈希不符: " + w.Path)
	}
	return nil
}
