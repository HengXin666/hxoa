package wsync

import (
	"errors"
	"strconv"
	"time"
)

// The hub serves two calls per workspace, under its remote admin API:
//   POST <base>/v1/admin/sync/<name>/push  PushReq  -> PushReply
//   GET  <base>/v1/admin/sync/<name>/pull?after=&origin=&branch=&max= -> PullReply
// Every reply carries the hub's clock so the client can keep its offset

type PushReq struct {
	Origin string   `json:"origin"`
	Branch string   `json:"branch"`
	Ops    []WireOp `json:"ops"`
}

type PushReply struct {
	OK     bool   `json:"ok"`
	Now    int64  `json:"now"`
	Result Result `json:"result"`
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"`
}

type PullReply struct {
	OK    bool     `json:"ok"`
	Now   int64    `json:"now"`
	Ops   []WireOp `json:"ops"`
	Next  uint64   `json:"next"`
	More  bool     `json:"more"`
	Error string   `json:"error,omitempty"`
	Code  string   `json:"code,omitempty"`
}

// CodeBranch: the two checkouts are on different branches, so syncing
// their work trees would mix them; sync waits until they match
const CodeBranch = "branch"

// BatchBytes caps the content in one push or pull
const BatchBytes = 8 << 20

func branchErr(mine, theirs string) error {
	return errors.New("两端分支不同 (本机 " + orNone(theirs) + ", VPS " + orNone(mine) + "), 同步暂停; 切到同一分支后自动继续")
}

func orNone(b string) string {
	if b == "" {
		return "无"
	}
	return b
}

// HubPush applies a client's batch on the hub
func HubPush(r *Replica, req PushReq) PushReply {
	rep := PushReply{Now: r.cfg.Now().UnixNano()}
	if b := r.Branch(); b != req.Branch {
		rep.Error, rep.Code = branchErr(b, req.Branch).Error(), CodeBranch
		return rep
	}
	if err := r.ScanIfOlder(500 * time.Millisecond); err != nil {
		rep.Error = err.Error()
		return rep
	}
	res, err := r.Apply(req.Ops)
	rep.Result = res
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	rep.OK = true
	return rep
}

// HubPull hands a client the hub's ops after its cursor
func HubPull(r *Replica, after, origin, branch, max string) PullReply {
	rep := PullReply{Now: r.cfg.Now().UnixNano()}
	if b := r.Branch(); b != branch {
		rep.Error, rep.Code = branchErr(b, branch).Error(), CodeBranch
		return rep
	}
	n, err := strconv.ParseUint(after, 10, 64)
	if err != nil && after != "" {
		rep.Error = "after 不是数字"
		return rep
	}
	limit, _ := strconv.Atoi(max)
	if limit <= 0 || limit > BatchBytes {
		limit = BatchBytes
	}
	if err := r.ScanIfOlder(500 * time.Millisecond); err != nil {
		rep.Error = err.Error()
		return rep
	}
	rep.Ops, rep.Next, rep.More = r.Since(n, origin, limit)
	rep.OK = true
	return rep
}
