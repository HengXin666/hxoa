package cloudagent

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// summaryMax keeps a tool summary to its start; it may be a whole output.
const summaryMax = 200

var (
	runningRe = regexp.MustCompile(`(?i)^(running|pending|active|started|working|queued|waiting_for_input|awaiting_input)$`)
	doneRe    = regexp.MustCompile(`(?i)^(completed?|done|succeeded|success|finished|ok)$`)
	errorRe   = regexp.MustCompile(`(?i)^(failed|errored|error)$`)
)

// entry is a normalized message plus what matching needs beyond the wire shape.
type entry struct {
	msg    proto.CloudMessage
	busy   bool   // a tool or the job is still running
	failed string // the error BotArk recorded on it
}

func toolStatus(s string) string {
	switch {
	case runningRe.MatchString(s):
		return "running"
	case errorRe.MatchString(s):
		return "error"
	}
	return "done"
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func firstStr(o obj, keys ...string) string {
	for _, k := range keys {
		if s := str(o[k]); s != "" {
			return s
		}
	}
	return ""
}

func millis(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		if t, err := time.Parse(time.RFC3339, x); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

// normalize turns one BotArk message (role user or bot / assistant) into an entry.
func normalize(m obj) entry {
	e := entry{msg: proto.CloudMessage{ID: str(m["id"]), Role: "assistant", CreatedAt: millis(m["createdAt"])}}
	if strings.EqualFold(str(m["role"]), "user") {
		e.msg.Role = "user"
	}
	text, _ := m["text"].(string)
	if text == "" {
		text, _ = m["content"].(string)
	}
	for _, t := range objs(m["toolCalls"]) {
		tool := proto.CloudTool{Name: firstStr(t, "name", "title"), Status: toolStatus(str(t["status"])),
			Summary: clip(firstStr(t, "summary", "url", "command", "result"), summaryMax)}
		if tool.Name == "" {
			tool.Name = "tool"
		}
		e.busy = e.busy || tool.Status == "running"
		e.msg.Tools = append(e.msg.Tools, tool)
	}
	if js := str(m["jobStatus"]); js != "" && !doneRe.MatchString(js) {
		e.busy = e.busy || runningRe.MatchString(js)
	}
	e.failed = str(m["error"])
	if js := str(m["jobStatus"]); e.failed == "" && errorRe.MatchString(js) {
		e.failed = "云 Agent 这一回合出错 (" + js + ")"
	}
	if text == "" {
		text = e.failed
	}
	e.msg.Text = text
	return e
}

// order keeps BotArk's order unless every message has a time to sort by.
func order(list []entry) []entry {
	for _, e := range list {
		if e.msg.CreatedAt == 0 {
			return list
		}
	}
	out := append([]entry(nil), list...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].msg.CreatedAt < out[j].msg.CreatedAt })
	return out
}

// match finds the reply to messageID: the id itself when it is a reply, else
// the assistant message right after it; another user message in between means none yet.
func match(list []entry, messageID string) (entry, bool) {
	list = order(list)
	for i, e := range list {
		if e.msg.ID != messageID {
			continue
		}
		if e.msg.Role == "assistant" {
			return e, true
		}
		if i+1 < len(list) && list[i+1].msg.Role == "assistant" {
			return list[i+1], true
		}
		return entry{}, false
	}
	return entry{}, false
}

// Outcome is where the reply to one message stands.
type Outcome struct {
	Reply   *proto.CloudMessage
	Pending bool
	Failed  string // BotArk's error on a finished reply
}

// Wire is the outcome as agents get it.
func (o Outcome) Wire() proto.CloudReply { return proto.CloudReply{Pending: o.Pending, Reply: o.Reply} }

func outcomeOf(list []entry, messageID string) Outcome {
	e, ok := match(list, messageID)
	if !ok {
		return Outcome{Pending: true}
	}
	m := e.msg
	o := Outcome{Reply: &m, Pending: e.busy}
	if !e.busy {
		o.Failed = e.failed
	}
	return o
}

// same reports two outcomes that look alike to a watcher.
func same(a, b Outcome) bool {
	if a.Pending != b.Pending || (a.Reply == nil) != (b.Reply == nil) {
		return false
	}
	if a.Reply == nil {
		return true
	}
	if a.Reply.ID != b.Reply.ID || a.Reply.Text != b.Reply.Text || len(a.Reply.Tools) != len(b.Reply.Tools) {
		return false
	}
	for i := range a.Reply.Tools {
		if a.Reply.Tools[i] != b.Reply.Tools[i] {
			return false
		}
	}
	return true
}
