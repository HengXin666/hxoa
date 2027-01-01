package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// The events, with fields in the order claude -p prints them.
type (
	evInit struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		SessionID string `json:"session_id"`
		MessageID string `json:"message_id"`
		Agent     string `json:"agent"`
	}
	evText struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	evAssistant struct {
		Type    string `json:"type"`
		Message struct {
			Content []evText `json:"content"`
		} `json:"message"`
		SessionID string `json:"session_id"`
	}
	evTool struct {
		Type      string `json:"type"`
		Name      string `json:"name"`
		Status    string `json:"status"`
		Summary   string `json:"summary,omitempty"`
		SessionID string `json:"session_id"`
	}
	evProgress struct {
		Type      string            `json:"type"`
		Plan      []proto.CloudStep `json:"plan"`
		Current   string            `json:"current,omitempty"`
		LastOp    string            `json:"last_op,omitempty"`
		Stalled   bool              `json:"stalled,omitempty"`
		SessionID string            `json:"session_id"`
	}
	evResult struct {
		Type       string `json:"type"`
		Subtype    string `json:"subtype"`
		IsError    bool   `json:"is_error"`
		Result     string `json:"result"`
		SessionID  string `json:"session_id"`
		MessageID  string `json:"message_id"`
		DurationMS int64  `json:"duration_ms"`
		Error      string `json:"error,omitempty"`
	}
)

// execOut prints one exec run in its format: text (the reply), json (one
// result object like claude -p) or stream-json (JSONL events, then the result).
type execOut struct {
	format, sid, mid string
}

func (e *execOut) put(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func (e *execOut) stream() bool { return e.format == "stream-json" }

func (e *execOut) init(agent string) {
	if e.stream() {
		e.put(evInit{"system", "init", e.sid, e.mid, agent})
	}
}

// step reports what changed between two reads: the reply text, each tool,
// and the dispatched agent's plan and steps.
func (e *execOut) step(prev, next proto.CloudReply) {
	var pt, nt string
	var ptools, ntools []proto.CloudTool
	if prev.Reply != nil {
		pt, ptools = prev.Reply.Text, prev.Reply.Tools
	}
	if next.Reply != nil {
		nt, ntools = next.Reply.Text, next.Reply.Tools
	}
	for i, t := range ntools {
		if i < len(ptools) && ptools[i] == t {
			continue
		}
		if e.stream() {
			e.put(evTool{"tool", t.Name, t.Status, t.Summary, e.sid})
		} else {
			meta("工具 %s %s %s", t.Name, t.Status, t.Summary)
		}
	}
	if e.stream() && nt != "" && nt != pt {
		ev := evAssistant{Type: "assistant", SessionID: e.sid}
		ev.Message.Content = []evText{{"text", nt}}
		e.put(ev)
	}
	if p := next.Progress; e.stream() && p != nil && (len(p.Plan) > 0 || p.LastOp != "") && !sameProgress(prev.Progress, p) {
		e.put(evProgress{"progress", p.Plan, p.Current, p.LastOp, p.Stalled, e.sid})
	}
}

func sameProgress(a, b *proto.CloudProgress) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, _ := json.Marshal(proto.CloudProgress{Plan: a.Plan, Current: a.Current, LastOp: a.LastOp, Stalled: a.Stalled})
	y, _ := json.Marshal(proto.CloudProgress{Plan: b.Plan, Current: b.Current, LastOp: b.LastOp, Stalled: b.Stalled})
	return string(x) == string(y)
}

// result ends the run; why is "" for a finished turn, else what stopped the wait.
func (e *execOut) result(r proto.CloudReply, took time.Duration, why string) {
	text := ""
	if r.Reply != nil {
		text = r.Reply.Text
	}
	failed := why != "" || r.Error != ""
	if e.format == "text" {
		if !failed {
			fmt.Println(text)
		}
		return
	}
	v := evResult{"result", "success", failed, text, e.sid, e.mid, took.Milliseconds(), ""}
	if failed {
		v.Subtype, v.Error = "error", firstNonEmpty(r.Error, why)
	}
	e.put(v)
}
