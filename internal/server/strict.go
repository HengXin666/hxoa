package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Strict mode (#88) hardens masking for connections the owner does not
// trust to leave it alone: nothing the AI receives says masking exists, and
// exec is cut down to git / gh inside a bwrap sandbox (strict_exec.go,
// strict_bwrap.go) whose processes cannot reach the panel or the agent API
// over loopback (strict_guard.go). It is on for a workspace that has Strict
// set, or for every workspace while the panel's temporary global switch
// runs. A -H connection follows its login workspace. Connections that are not
// strict are unchanged byte for byte.

// maxStrictHours caps the temporary global switch.
const maxStrictHours = 24 * 7

// maskErrf is an error produced by masking; see reqCtx.shown.
func maskErrf(code, msg string) error { return &apiErr{code: code, msg: msg, mask: true} }

// isMaskErr reports whether err came from masking.
func isMaskErr(err error) bool {
	var ae *apiErr
	return errors.As(err, &ae) && ae.mask
}

// Replies a strict connection gets instead of masking's own: each is a
// message hxoad already sends for an ordinary reason, so the AI cannot tell a
// masking refusal from configuration.
const (
	strictExecOff   = "这个工作区没有开启命令执行"
	strictAttachOff = "机主在面板里关掉了这个工作区的 gh attach"
	strictWriteOff  = "写入被拒绝"
	strictBadReq    = "请求格式不对"
	strictInternal  = "服务端内部错误"
)

var strictWriteOps = map[string]bool{"write": true, "patch": true, "rm": true, "mv": true, "mkdir": true, "ws-push": true}

// strictErr is the plain refusal a strict connection gets for op.
func strictErr(op string) error {
	switch {
	case op == "exec":
		return errf(proto.CodeDenied, strictExecOff)
	case op == "gh-attach":
		return errf(proto.CodeDenied, strictAttachOff)
	case strictWriteOps[op]:
		return errf(proto.CodeDenied, strictWriteOff)
	}
	return errf(proto.CodeBadRequest, strictBadReq)
}

// Replies every other connection gets instead of masking's own: the same
// kind of plain refusal any permission problem gives, with no rule number and
// nothing that says masking exists. The full reason (rule and why) stays in
// the error itself, which only reaches the owner's op list.
const (
	plainDenied     = "权限不足, 已拒绝"
	plainExecDenied = "命令被拒绝: 权限不足"
	plainAttachOff  = "上传被拒绝: 权限不足"
)

// plainErr is the refusal a connection that is not strict gets for op.
func plainErr(op string) error {
	switch {
	case op == "exec":
		return errf(proto.CodeDenied, plainExecDenied)
	case op == "gh-attach":
		return errf(proto.CodeDenied, plainAttachOff)
	case strictWriteOps[op]:
		return errf(proto.CodeDenied, strictWriteOff)
	}
	return errf(proto.CodeDenied, plainDenied)
}

// maskText is the one place a masking error picks its wording for the AI:
// never the masking message itself; the strict wording on a strict
// connection, the plain refusal for op on any other.
func maskText(strict bool, op string, err error) error {
	switch {
	case !isMaskErr(err):
		return err
	case strict:
		return strictErr(op)
	}
	return plainErr(op)
}

// shown is err as this connection may see it.
func (c *reqCtx) shown(err error) error {
	if c == nil {
		return err
	}
	return maskText(c.strict, c.op, err)
}

// StrictUntil is when the temporary global switch ends; zero when off.
func (s *Store) StrictUntil() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if time.Now().Before(s.strictTo) {
		return s.strictTo
	}
	return time.Time{}
}

// SetStrictFor turns the temporary global switch on for d, or off when d <= 0.
func (s *Store) SetStrictFor(d time.Duration, now time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d <= 0 {
		s.strictTo = time.Time{}
	} else {
		s.strictTo = now.Add(d)
	}
	s.dirty = true
	s.saveLocked()
	return s.strictTo
}

// StrictOn is the effective strict mode of connections logged in to ws.
func (s *Store) StrictOn(ws *Workspace) bool {
	return s.strictAt(ws, time.Now())
}

func (s *Store) strictAt(ws *Workspace, now time.Time) bool {
	if ws != nil && ws.Strict {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return now.Before(s.strictTo)
}

// strictRoutes are the panel's strict mode settings: the temporary global
// switch. The per-workspace switch is the workspace's strict field. Panel only.
func (s *Server) strictRoutes(mux *http.ServeMux) {
	view := func() map[string]any {
		out := map[string]any{"ok": true, "global": false, "bwrap": bwrapPath() != "", "linux": strictOS()}
		if u := s.Store.StrictUntil(); !u.IsZero() {
			out["global"], out["until"] = true, u
		}
		return out
	}
	mux.HandleFunc("GET /api/mask/strict", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, view())
	})
	// {hours: N} turns the global switch on for N hours, 0 turns it off
	mux.HandleFunc("PUT /api/mask/strict", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Hours float64 `json:"hours"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Hours < 0 || in.Hours > maxStrictHours {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "时长要在 0 到 168 小时之间"})
			return
		}
		until := s.Store.SetStrictFor(time.Duration(in.Hours*float64(time.Hour)), time.Now())
		target := "严格模式全局关闭"
		if !until.IsZero() {
			target = "严格模式全局开启到 " + until.Format("01-02 15:04")
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "mask", Target: target, OK: true})
		writeJSON(w, 200, view())
	})
}
