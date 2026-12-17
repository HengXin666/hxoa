package main

import (
	"encoding/json"
	"io"
	"os"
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
	extra := ""
	if len(req.Steps) > 0 {
		extra += " (" + strconv.Itoa(len(req.Steps)) + " 步)"
	}
	if req.Step > 0 {
		extra += " 第 " + strconv.Itoa(req.Step) + " 步完成"
	}
	return sendCkpt(c, req, extra)
}

// cmdPlan declares or revises the structured plan, or reports a user input:
//
//	hxoa plan -f plan.txt [--input "<用户输入>"] [--reason ...]   (-f - reads stdin)
//	hxoa plan --nochange "<为什么>" --input "<用户输入>"
//	hxoa plan input "<用户输入>" | hxoa plan input --hook   (hook JSON with "prompt" on stdin)
func cmdPlan(c *config, args []string) error {
	f := parse(args, "f", "file", "input", "reason", "nochange")
	const use = `plan -f plan.txt [--input "<用户输入>"] [--reason ...] | plan --nochange "<为什么>" --input "<用户输入>" | plan input "<用户输入>"`
	if len(f.pos) > 0 && f.pos[0] == "input" {
		text := strings.Join(f.pos[1:], " ")
		if f.has("hook") {
			var h struct {
				Prompt string `json:"prompt"`
			}
			b, _ := io.ReadAll(os.Stdin)
			json.Unmarshal(b, &h)
			text = h.Prompt
		}
		if text = oneLine(text, 200); text == "" {
			return usage(use)
		}
		return sendCkpt(c, &proto.CkptReq{Phase: "input", Decision: text}, "")
	}
	req := &proto.CkptReq{Phase: "plan", Input: oneLine(f.str("input"), 200), Reason: f.str("reason")}
	switch file := firstNonEmpty(f.str("f"), f.str("file")); {
	case f.has("nochange"):
		req.NoChange, req.Reason = true, f.str("nochange")
		req.Decision = "计划不变: " + req.Reason
	case file != "":
		var b []byte
		var err error
		if file == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(file)
		}
		if err != nil {
			return err
		}
		p, err := proto.ParsePlan(string(b))
		if err != nil {
			return usage(err.Error())
		}
		req.Plan = p
		req.Decision = "计划 " + strconv.Itoa(len(p.Items)) + " 项"
		for _, it := range p.Items {
			req.Steps = append(req.Steps, it.Title)
		}
	default:
		return usage(use)
	}
	return sendCkpt(c, req, "")
}

// cmdStep moves a plan item: hxoa step <id> start|done|blocked ["<实际做了什么>"].
func cmdStep(c *config, args []string) error {
	f := parse(args)
	if len(f.pos) < 2 || !proto.StepStatus[f.pos[1]] || f.pos[1] != "start" && len(f.pos) < 3 {
		return usage(`step <id> start | step <id> done "<实际做了什么>" | step <id> blocked "<卡在哪>"`)
	}
	note := strings.Join(f.pos[2:], " ")
	if note == "" {
		note = f.pos[1]
	}
	return sendCkpt(c, &proto.CkptReq{Phase: "step", Item: f.pos[0], Status: f.pos[1], Decision: oneLine(note, 200)}, "")
}

func sendCkpt(c *config, req *proto.CkptReq, extra string) error {
	var r struct {
		TS     time.Time `json:"ts"`
		Logged bool      `json:"logged"`
		Plan   string    `json:"plan"`
		Warn   []string  `json:"warn"`
	}
	if err := call(c, "POST", "/v1/ckpt", nil, req, &r); err != nil {
		return err
	}
	for _, w := range r.Warn {
		meta("提醒: %s", w)
	}
	if !r.Logged {
		meta("ckpt 已收到, 但服务端没有开事件日志")
		return nil
	}
	if r.Plan != "" && (req.Phase == "plan" || req.Phase == "step") {
		extra += " " + r.Plan
	}
	meta("%s %s 已记录 %s%s", "ckpt", req.Phase, r.TS.Local().Format("15:04:05"), extra)
	return nil
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}
