package main

import (
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// cmdCkpt records a checkpoint in the server's event log:
// hxoa ckpt <phase> <decision> [--why ...] [--evidence ...] [--result ...].
func cmdCkpt(c *config, args []string) error {
	f := parse(args, "why", "evidence", "result")
	if len(f.pos) < 2 {
		return usage("ckpt <phase> <decision> [--why ...] [--evidence <sha|file:line|cmd>] [--result ...]")
	}
	req := &proto.CkptReq{Phase: f.pos[0], Decision: strings.Join(f.pos[1:], " "),
		Why: f.str("why"), Evidence: f.str("evidence"), Result: f.str("result")}
	var r struct {
		TS     time.Time `json:"ts"`
		Logged bool      `json:"logged"`
	}
	if err := call(c, "POST", "/v1/ckpt", nil, req, &r); err != nil {
		return err
	}
	if !r.Logged {
		meta("ckpt 已收到, 但服务端没有开事件日志")
		return nil
	}
	meta("ckpt %s 已记录 %s", req.Phase, r.TS.Local().Format("15:04:05"))
	return nil
}
