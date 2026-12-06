package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// cmdCkpt records a checkpoint in the server's event log:
// hxoa ckpt <phase> <decision> [--why ...] [--evidence ...] [--result ...] [--step N].
// Phase plan splits the decision on ; or ； into the plan's steps.
func cmdCkpt(c *config, args []string) error {
	f := parse(args, "why", "evidence", "result", "step")
	if len(f.pos) < 2 {
		return usage("ckpt <phase> <decision> [--why ...] [--evidence <sha|file:line|cmd>] [--result ...] [--step N]")
	}
	req := &proto.CkptReq{Phase: f.pos[0], Decision: strings.Join(f.pos[1:], " "),
		Why: f.str("why"), Evidence: f.str("evidence"), Result: f.str("result")}
	if req.Phase == "plan" {
		req.Steps = proto.SplitSteps(req.Decision)
	}
	if f.has("step") {
		n, err := strconv.Atoi(f.str("step"))
		if err != nil || n < 1 {
			return usage("--step 接第几步完成, 从 1 起")
		}
		req.Step = n
	}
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
	extra := ""
	if len(req.Steps) > 0 {
		extra += " (" + strconv.Itoa(len(req.Steps)) + " 步)"
	}
	if req.Step > 0 {
		extra += " 第 " + strconv.Itoa(req.Step) + " 步完成"
	}
	meta("ckpt %s 已记录 %s%s", req.Phase, r.TS.Local().Format("15:04:05"), extra)
	return nil
}
