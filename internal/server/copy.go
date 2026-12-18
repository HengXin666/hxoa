package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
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
	mu   sync.Mutex
	reps map[string]*wsync.Replica // by workspace root
}

func (h *copyHosts) replica(data, root string) (*wsync.Replica, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r := h.reps[root]; r != nil {
		return r, nil
	}
	sum := sha256.Sum256([]byte(root))
	r, err := wsync.Open(wsync.Config{Root: root, Node: "host", Hub: true, Exclude: wsync.DefaultExclude,
		State: filepath.Join(data, "copy", unsafeName.ReplaceAllString(filepath.Base(root), "_")+"-"+hex.EncodeToString(sum[:4]))})
	if err != nil {
		return nil, err
	}
	if h.reps == nil {
		h.reps = map[string]*wsync.Replica{}
	}
	h.reps[root] = r
	return r, nil
}

func (s *Server) copyReplica(c *reqCtx) (*wsync.Replica, error) {
	return s.copies.replica(s.Store.DataDir(), c.root)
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
	rep, err := s.copyReplica(c)
	if err != nil {
		return "", err
	}
	if _, err := rep.Scan(); err != nil {
		return "", err
	}
	if err := rep.Compact(); err != nil {
		return "", err
	}
	out := wsync.PullReply{OK: true, Now: time.Now().UnixNano()}
	out.Ops, out.Next, out.More = rep.Since(after, q.Get("origin"), wsync.BatchBytes)
	if len(c.scope) > 0 {
		keep := out.Ops[:0]
		for _, o := range out.Ops {
			if inScope(c.scope, o.Path) {
				keep = append(keep, o)
			}
		}
		out.Ops = keep
	}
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
	rep, err := s.copyReplica(c)
	if err != nil {
		return "", err
	}
	var allowed []wsync.WireOp
	var out []wsync.Pushed
	for _, o := range req.Ops {
		if len(c.scope) > 0 && (!inScope(c.scope, o.Path) || o.From != "" && !inScope(c.scope, o.From)) {
			out = append(out, wsync.Pushed{Path: o.Path, Status: wsync.Refused, Error: "这个连接只开放了 " + strings.Join(c.scope, ", ")})
			continue
		}
		allowed = append(allowed, o)
	}
	res, err := rep.PushBased(req.Origin, allowed)
	if err != nil {
		return "", errf(proto.CodeBadRequest, err.Error())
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
	who := s.actWhoOf(c)
	if s.copyWatch.beat(req.Origin, copyBeat{who: who, tok: c.tok.ID, dir: req.Dir, pending: req.Pending}, req.Watch, time.Now()) {
		s.activity.copyOffline(who, time.Now(), "", false)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
	return req.Origin, nil
}

// copyTimeout is how long a watched copy may go without a heartbeat.
const copyTimeout = 30 * time.Second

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

// beat records a heartbeat and says whether it ended an outage. Only the
// watch loop's beats put a copy under watch; others refresh one already there.
func (w *copyWatch) beat(id string, b copyBeat, watch bool, now time.Time) (recovered bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	old := w.m[id]
	if old == nil && !watch {
		return false
	}
	if w.m == nil {
		w.m = map[string]*copyBeat{}
	}
	b.last = now
	w.m[id] = &b
	return old != nil && old.down
}

// sweep returns the copies that just went quiet with unpushed edits, each
// once per outage.
func (w *copyWatch) sweep(now time.Time) map[string]copyBeat {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]copyBeat{}
	for id, b := range w.m {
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
		s.activity.copyOffline(b.who, now, msg, true)
		s.collab.push(b.tok, msg)
		if s.Alert == nil {
			continue
		}
		a := CopyAlert{Copy: id, Label: b.who.Label, Agent: b.who.Agent, Workspace: b.who.WS, Dir: b.dir, Pending: b.pending, Last: b.last}
		if err := s.Alert.Alert(a); err != nil {
			log.Printf("容器副本告警发送失败: %v", err)
		}
	}
}
