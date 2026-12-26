package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// Container copies (internal/wsync copy.go): an agent pulls the workspace
// into its own container, edits and tests it there, and pushes the edits
// back. hxoad keeps one export replica per workspace root: its log is what
// copies pull after their cursor, and pushes land through it so they are
// logged under the copy's origin. A push is a write: the pstack gate and the
// read-only switch apply to it in the request wrapper, the token's paths
// to each op here, and every applied file goes into the lane like hxoa write.

// quietOps are polls: they stay out of the panel's op list and the lane.
var quietOps = map[string]bool{"job": true, "ws-pull": true, "ws-beat": true}

type copyHosts struct {
	mu    sync.Mutex
	hosts map[string]*copyHost // by workspace root
}

// copyHost is one workspace's export replica. Its scan is shared: a pull
// reuses the last one while it is under copyScanShare old and this copy has
// not read it yet, so N copies watching one root cost about one scan per
// window, while a copy pulling twice always sees the disk anew.
type copyHost struct {
	mu   sync.Mutex
	rep  *wsync.Replica
	at   time.Time
	read map[string]bool // copies that pulled since the scan at
}

const copyScanShare = 2 * time.Second

func (h *copyHosts) host(data, root string) (*copyHost, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if x := h.hosts[root]; x != nil {
		return x, nil
	}
	sum := sha256.Sum256([]byte(root))
	r, err := wsync.Open(wsync.Config{Root: root, Node: "host", Hub: true, Exclude: wsync.DefaultExclude,
		State: filepath.Join(data, "copy", unsafeName.ReplaceAllString(filepath.Base(root), "_")+"-"+hex.EncodeToString(sum[:4]))})
	if err != nil {
		return nil, err
	}
	if h.hosts == nil {
		h.hosts = map[string]*copyHost{}
	}
	x := &copyHost{rep: r}
	h.hosts[root] = x
	return x, nil
}

// scanned brings the replica up to the disk for origin's pull.
func (x *copyHost) scanned(origin string, now time.Time) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.read[origin] || now.Sub(x.at) >= copyScanShare {
		if _, err := x.rep.Scan(); err != nil {
			return err
		}
		if err := x.rep.Compact(); err != nil {
			return err
		}
		x.at, x.read = now, map[string]bool{}
	}
	x.read[origin] = true
	return nil
}

func (s *Server) copyHost(c *reqCtx) (*copyHost, error) {
	return s.copies.host(s.Store.DataDir(), c.root)
}

func copyOrigin(o string) error {
	if !wsync.ValidCopyID(o) {
		return errf(proto.CodeBadRequest, "origin 不是副本 id; 用 hxoa pull <目录> 建副本")
	}
	return nil
}

// wsPull hands a copy the host's ops after its cursor, its own left out.
func (s *Server) wsPull(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	q := r.URL.Query()
	if err := copyOrigin(q.Get("origin")); err != nil {
		return "", err
	}
	after, err := strconv.ParseUint(firstOf(q.Get("after"), "0"), 10, 64)
	if err != nil {
		return "", errf(proto.CodeBadRequest, "after 不是数字")
	}
	host, err := s.copyHost(c)
	if err != nil {
		return "", err
	}
	if err := host.scanned(q.Get("origin"), time.Now()); err != nil {
		return "", err
	}
	out := wsync.PullReply{OK: true, Now: time.Now().UnixNano()}
	out.Ops, out.Next, out.More = host.rep.Since(after, q.Get("origin"), wsync.BatchBytes)
	out.Ops = s.maskPull(c, swapPull(c, s.fileSwap().near(c.root), pullScope(c.scope, out.Ops)))
	writeJSON(w, 200, out)
	return strconv.FormatUint(after, 10), nil
}

// wsPush applies a copy's edits where the host still has their base.
func (s *Server) wsPush(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	var req wsync.CopyPushReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	if err := copyOrigin(req.Origin); err != nil {
		return "", err
	}
	host, err := s.copyHost(c)
	if err != nil {
		return "", err
	}
	var allowed []wsync.WireOp
	var sent []pushMasked
	var out []wsync.Pushed
	fs := s.fileSwap().near(c.root)
	for _, o := range req.Ops {
		if err := pushScope(c, o); err != nil {
			out = append(out, wsync.Pushed{Path: o.Path, Status: wsync.Refused, Error: err.Error()})
			continue
		}
		o = swapPush(c, fs, o)
		if c.mask != nil {
			p := s.maskPush(c, o)
			if p.err != nil {
				out = append(out, wsync.Pushed{Path: o.Path, Status: wsync.Refused, Error: c.shown(p.err).Error()})
				continue
			}
			sent, o = append(sent, p), p.op
		}
		allowed = append(allowed, o)
	}
	res, err := host.rep.PushBased(req.Origin, allowed)
	if err != nil {
		return "", errf(proto.CodeBadRequest, err.Error())
	}
	if c.mask != nil {
		maskPushed(c, sent, res)
	} else if fs != nil {
		for i := range res {
			if res[i].Status == wsync.Conflict && res[i].Hash != "" {
				if b, err := readIn(c.root, res[i].Path); err == nil {
					res[i].Hash = sha256Hex(fs.outData(filepath.Join(c.root, res[i].Path), b))
				}
			}
		}
	}
	c.obs = &obsCtx{}
	for i, x := range res {
		if x.Status != wsync.Applied {
			continue
		}
		if f := allowed[i].From; f != "" {
			c.obs.files = append(c.obs.files, f)
		}
		c.obs.files = append(c.obs.files, x.Path)
	}
	out = append(out, res...)
	writeJSON(w, 200, wsync.CopyPushReply{OK: true, Results: out})
	return fmt.Sprintf("%d/%d 个文件 (容器)", len(res), len(req.Ops)), nil
}

// pushScope holds a pushed op's Path and From to the token's paths with
// the check hxoa write gets, symlinks resolved.
func pushScope(c *reqCtx, o wsync.WireOp) error {
	if len(c.scope) == 0 {
		return nil
	}
	for _, p := range []string{o.Path, o.From} {
		if p == "" {
			continue
		}
		if err := scopeCheck(c.root, c.scope, p, false); err != nil {
			return err
		}
	}
	return nil
}

// pullScope keeps the ops a scoped copy may see; a rename across the edge
// of the scope becomes the half inside it, so no outside name is shown.
func pullScope(scope []string, ops []wsync.WireOp) []wsync.WireOp {
	if len(scope) == 0 {
		return ops
	}
	keep := ops[:0]
	for _, o := range ops {
		from := o.Kind == wsync.KindRename && inScope(scope, o.From)
		switch to := inScope(scope, o.Path); {
		case o.Kind == wsync.KindRename && to && !from:
			o.Kind, o.From = wsync.KindWrite, ""
		case from && !to:
			o = wsync.WireOp{Op: wsync.Op{Seq: o.Seq, Origin: o.Origin, Kind: wsync.KindDelete, Path: o.From, TS: o.TS}}
		case !to:
			continue
		}
		keep = append(keep, o)
	}
	return keep
}

// wsRun records a command that ran in the copy as one exec of the lane.
func (s *Server) wsRun(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	var req proto.CopyRunReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	if err := copyOrigin(req.Origin); err != nil {
		return "", err
	}
	if strings.TrimSpace(req.Cmd) == "" || req.MS < 0 {
		return "", errf(proto.CodeBadRequest, "cmd 不能为空")
	}
	end := time.Now()
	dur := time.Duration(req.MS) * time.Millisecond
	who := s.actWhoOf(c)
	id := s.activity.execStart(who, end.Add(-dur), req.Cmd, execDir(c.root, req.Dir, req.Cmd), copyAct)
	s.activity.execEnd(who.key(), id, end, dur, execResult(req.Cmd, req.Code))
	c.obs = &obsCtx{cmd: req.Cmd, dir: req.Dir, run: &req}
	writeJSON(w, 200, map[string]any{"ok": true})
	return req.Cmd, nil
}

// copyAct marks what a container copy did, in the lane and the event log.
const copyAct = "container"

// copyRunEvent is the event of a command that ran in a copy.
func copyRunEvent(base Event, req *proto.CopyRunReq) Event {
	e := base
	e.TS = base.TS.Add(-time.Duration(req.MS) * time.Millisecond)
	code, kinds := req.Code, runKinds(req.Cmd)
	e.Op, e.Via, e.Cmd, e.Path, e.Code, e.MS, e.Tail = "run", copyAct, clip(redact(req.Cmd), cmdMax), cleanRel(req.Dir), &code, req.MS, clip(redact(req.Tail), copyTailMax)
	if len(kinds) > 0 {
		e.Act = kinds[0]
	}
	return e
}

const copyTailMax = 2000

// wsBeat keeps a copy's liveness and unpushed count (copyWatch).
func (s *Server) wsBeat(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	var req proto.CopyBeat
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	if err := copyOrigin(req.Origin); err != nil {
		return "", err
	}
	who, now := s.actWhoOf(c), time.Now()
	s.copyWatch.beat(req.Origin, copyBeat{who: who, tok: c.tok.ID, dir: req.Dir, pending: req.Pending}, now)
	s.activity.copyOffline(who, req.Origin, now, "", false)
	writeJSON(w, 200, map[string]any{"ok": true})
	return req.Origin, nil
}

// copyTimeout is how long a watched copy may go without a heartbeat;
// copyForget drops one silent that long from the table.
const (
	copyTimeout = 30 * time.Second
	copyForget  = 24 * time.Hour
)

// CopyAlert is sent once when a watched copy goes quiet with edits it has
// not pushed; a later heartbeat ends the outage without another alert.
type CopyAlert struct {
	Copy      string    `json:"copy"`
	Label     string    `json:"label"`
	Agent     string    `json:"agent,omitempty"`
	Workspace string    `json:"workspace"`
	Dir       string    `json:"dir"`
	Pending   int       `json:"pending"`
	Last      time.Time `json:"last"`
}

// Alerter is where copy alerts go; nil (the default) sends nothing.
type Alerter interface {
	Alert(CopyAlert) error
}

type copyBeat struct {
	who     actWho
	tok     string
	dir     string
	pending int
	last    time.Time
	down    bool
}

type copyWatch struct {
	mu   sync.Mutex
	m    map[string]*copyBeat // by copy origin
	once sync.Once
}

// beat records a heartbeat; it ends the copy's outage if it had one.
func (w *copyWatch) beat(id string, b copyBeat, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]*copyBeat{}
	}
	b.last = now
	w.m[id] = &b
}

// sweep returns the copies that just went quiet with unpushed edits, each
// once per outage, and forgets those silent past copyForget.
func (w *copyWatch) sweep(now time.Time) map[string]copyBeat {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]copyBeat{}
	for id, b := range w.m {
		if now.Sub(b.last) > copyForget {
			delete(w.m, id)
			continue
		}
		if b.down || b.pending == 0 || now.Sub(b.last) < copyTimeout {
			continue
		}
		b.down = true
		out[id] = *b
	}
	return out
}

func (s *Server) startCopyWatch() {
	s.copyWatch.once.Do(func() {
		go func() {
			for range time.Tick(5 * time.Second) {
				s.copyTick(time.Now())
			}
		}()
	})
}

// copyTick marks the lane, queues a notice for the token's next call and
// sends the alert, for each copy that just went quiet.
func (s *Server) copyTick(now time.Time) {
	for id, b := range s.copyWatch.sweep(now) {
		msg := fmt.Sprintf("容器副本 %s 已 %d 秒没有心跳, 还有 %d 个改动没推回本机; 在容器里 hxoa push (或重开 hxoa sync --watch)", b.dir, int(now.Sub(b.last).Seconds()), b.pending)
		s.activity.copyOffline(b.who, id, now, msg, true)
		s.collab.push(b.tok, msg)
		if s.Alert == nil {
			continue
		}
		a := CopyAlert{Copy: id, Label: b.who.Label, Agent: b.who.Agent, Workspace: b.who.WS, Dir: b.dir, Pending: b.pending, Last: b.last}
		go func(al Alerter) { // a slow hook must not hold up the next check
			if err := al.Alert(a); err != nil {
				log.Printf("容器副本告警发送失败: %v", err)
			}
		}(s.Alert)
	}
}

// swapPull forges the content of ops inside a disguised path, hashes
// recomputed on what the copy gets (git_disguise.go)
func swapPull(c *reqCtx, fs *fileSwap, ops []wsync.WireOp) []wsync.WireOp {
	if fs == nil {
		return ops
	}
	for i, o := range ops {
		if len(o.Data) == 0 {
			continue
		}
		d := fs.outData(filepath.Join(c.root, filepath.FromSlash(o.Path)), o.Data)
		if bytes.Equal(d, o.Data) {
			continue
		}
		if sha256Hex(o.Data) == o.Hash {
			ops[i].Hash = sha256Hex(d)
		}
		if o.Size == int64(len(o.Data)) {
			ops[i].Size = int64(len(d))
		}
		ops[i].Data = d
	}
	return ops
}

// swapPush turns a pushed op inside a disguised path back to real content,
// and its base from the copy's forged view to the host's view of the file
func swapPush(c *reqCtx, fs *fileSwap, o wsync.WireOp) wsync.WireOp {
	if fs == nil {
		return o
	}
	from := o.Path
	if o.Kind == wsync.KindRename {
		from = o.From
	}
	view := func(b []byte) []byte {
		if c.mask != nil {
			return c.mask.Out(b)
		}
		return b
	}
	if o.Base != "" {
		if cur, err := readIn(c.root, from); err == nil {
			absFrom := filepath.Join(c.root, filepath.FromSlash(from))
			if forged := fs.outData(absFrom, cur); !bytes.Equal(forged, cur) && sha256Hex(view(forged)) == o.Base {
				o.Base = sha256Hex(view(cur))
			}
		}
	}
	if len(o.Data) > 0 && !o.Stale {
		d := fs.inData(filepath.Join(c.root, filepath.FromSlash(o.Path)), o.Data)
		if !bytes.Equal(d, o.Data) {
			if sha256Hex(o.Data) == o.Hash {
				o.Hash = sha256Hex(d)
			}
			if o.Size == int64(len(o.Data)) {
				o.Size = int64(len(d))
			}
			o.Data = d
		}
	}
	return o
}

// readIn reads the workspace file at rel
func readIn(root, rel string) ([]byte, error) {
	abs, err := resolve(root, rel, false)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(abs)
}
