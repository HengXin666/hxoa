package server

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/wsync"
)

// Endpoints whose bytes are not JSON strings map them here: the tar stream,
// container copy ops (base64 data and hashes of that data) and the remote admin API

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// maskedTar streams the tar with names and text mapped; a binary file holding a
// secret is left out: the owner's op list says why, the token's next call only
// that it was skipped (a strict connection is not told at all)
func (s *Server) maskedTar(c *reqCtx, rel string, w io.Writer, skipHeavy bool) error {
	fs := s.fileSwap().near(c.root)
	if c.mask == nil && fs == nil {
		return writeTar(c.root, rel, w, skipHeavy, tarKeep(c.scope))
	}
	// names in the tar are relative to base, as writeTarF puts them
	base := c.root
	if abs, err := resolve(c.root, rel, false); err == nil && abs != c.root {
		base = filepath.Dir(abs)
	}
	if c.mask == nil {
		return writeTarF(c.root, rel, w, skipHeavy, tarKeep(c.scope), func(name string, data []byte) (string, []byte, bool) {
			return name, fs.outData(filepath.Join(base, name), data), false
		})
	}
	c.mw.streamed()
	var skipped []string
	err := writeTarF(c.root, rel, w, skipHeavy, tarKeep(c.scope), func(name string, data []byte) (string, []byte, bool) {
		data = fs.outData(filepath.Join(base, name), data) // a disguised repository's files go forged (git_disguise.go)
		n, d, skip := c.mask.tarFile(name, data)
		if skip {
			skipped = append(skipped, n)
		}
		return n, d, skip
	})
	for _, n := range skipped {
		s.maskSkipped(c, "tar", n)
		if !c.strict {
			s.collab.push(c.tok.ID, "tar 没有打包 "+n+": 已跳过")
		}
	}
	return err
}

// maskSkipped tells the owner, in the op list only, which binary file holding
// a secret a connection did not get
func (s *Server) maskSkipped(c *reqCtx, op, path string) {
	s.ops.add(opEntry{At: time.Now(), Who: c.tok.Label, WS: c.ws.Name, Op: op, Target: path, Note: "二进制文件里有脱敏明文, 没有发给连接"})
}

// maskPull gives a copy its ops in alias form, hashes recomputed on the mapped
// bytes; an op carrying a binary file that holds a secret is dropped with a
// plain skip notice
func (s *Server) maskPull(c *reqCtx, ops []wsync.WireOp) []wsync.WireOp {
	if c.mask == nil {
		return ops
	}
	keep := ops[:0]
	for _, o := range ops {
		if len(o.Data) > 0 {
			d, ok := c.mask.outData(o.Data)
			if !ok {
				s.maskSkipped(c, "ws-pull", o.Path)
				c.mw.note("容器副本没有拉取 " + o.Path + ": 已跳过")
				continue
			}
			if sha256Hex(o.Data) == o.Hash {
				o.Hash = sha256Hex(d)
			}
			o.Data = d
		}
		keep = append(keep, o)
	}
	return keep
}

// pushMasked is a pushed op turned back into real bytes and hashes; aliasHash
// is the hash the copy sent, for the reply
type pushMasked struct {
	op        wsync.WireOp
	aliasHash string
	err       error
}

// maskPush restores one pushed op against the host file it replaces (the same
// three-way restore as write, R = the current host file), translates its base
// from the copy's alias view to the host's real hash and runs the write guard
func (s *Server) maskPush(c *reqCtx, o wsync.WireOp) pushMasked {
	p := pushMasked{op: o, aliasHash: o.Hash}
	m := c.mask
	from := o.Path
	if o.Kind == wsync.KindRename {
		from = o.From
	}
	abs, err := resolve(c.root, from, false)
	if err != nil {
		p.err = err
		return p
	}
	cur, rerr := os.ReadFile(abs)
	exists := rerr == nil
	based := exists && sha256Hex(m.Out(cur)) == o.Base
	if len(o.Data) > 0 && !o.Stale {
		var d []byte
		var err error
		if based {
			d, err = m.restore(cur, o.Data)
		} else {
			d, err = m.literal(o.Data)
		}
		if err != nil {
			p.err = err
			return p
		}
		if sha256Hex(o.Data) == o.Hash {
			p.op.Hash = sha256Hex(d)
		}
		p.op.Data = d
	}
	if !based {
		return p // the replica reports the conflict
	}
	p.op.Base = sha256Hex(cur)
	g := s.maskGuard(c)
	switch o.Kind {
	case wsync.KindDelete:
		p.err = g(abs, cur, true, nil, true)
	case wsync.KindCreate, wsync.KindWrite:
		p.err = g(abs, cur, true, p.op.Data, false)
	}
	return p
}

// aliasHashAt is the hash of the file at rel as the copy sees it, "" when there is none
func aliasHashAt(c *reqCtx, rel string) string {
	abs, err := resolve(c.root, rel, false)
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return ""
	}
	return sha256Hex(c.mask.Out(b))
}

// maskPushed puts the replica's results back in the copy's alias view
func maskPushed(c *reqCtx, sent []pushMasked, res []wsync.Pushed) {
	for i := range res {
		switch res[i].Status {
		case wsync.Applied:
			res[i].Hash = sent[i].aliasHash
		case wsync.Conflict:
			if res[i].Hash == "" {
				continue
			}
			p := res[i].Path
			if o := sent[i].op; o.Kind == wsync.KindRename && res[i].Error == "" {
				p = o.From
			}
			res[i].Hash = aliasHashAt(c, p)
		}
	}
}

// unionMask maps every stored secret to its alias for the remote admin API and
// push replies; it is built from the raw rules so that it still hides secrets
// while the stored set fails validation; longest secrets match first, it is
// never used inbound
func (s *Store) unionMask() *maskSet {
	rules := s.MaskRules()
	if len(rules) == 0 {
		return nil
	}
	sort.SliceStable(rules, func(i, j int) bool { return len(rules[i].Secret) > len(rules[j].Secret) })
	return newMaskSet(rules)
}

// maskAdmin maps every remote admin reply out, except the peer sync routes,
// which carry real content between the owner's own hxoad instances
func (s *Server) maskAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, adminPrefix), adminPrefixOld)
		m := s.Store.unionMask()
		// parked mails (mailhold) go back to the Worker untouched and must flush their headers early
		if m == nil || strings.HasPrefix(rest, "sync/") || strings.HasPrefix(rest, "mailhold") {
			next.ServeHTTP(w, r)
			return
		}
		mw := newMaskWriter(w, m)
		defer mw.finish()
		next.ServeHTTP(mw, r)
	})
}
