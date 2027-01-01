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
	loginRe   = regexp.MustCompile(`(--login[=\s]+)\S+`)
	secretRe  = regexp.MustCompile(`hx_[0-9A-Fa-f]{8,}`)
)

// Redact hides hxoa connection secrets: hx_ tokens and the --login argument.
func Redact(s string) string {
	return secretRe.ReplaceAllString(loginRe.ReplaceAllString(s, "${1}***"), "hx_***")
}

// entry is a normalized message plus what matching needs beyond the wire shape.
type entry struct {
	msg    proto.CloudMessage
	busy   bool      // a tool or the job is still running
	failed string    // the error BotArk recorded on it
	delta  bool      // from a message_delta event
	local  bool      // stands in for a sent message whose id BotArk gave to the reply (Hark: responseMessageId)
	seen   time.Time // when hxoad last saw it change; zero for an old message read from upstream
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
	e := entry{msg: proto.CloudMessage{ID: canon(str(m["id"])), Role: "assistant", CreatedAt: millis(m["createdAt"])}}
	if strings.EqualFold(str(m["role"]), "user") {
		e.msg.Role = "user"
	}
	text, _ := m["text"].(string)
	if text == "" {
		text, _ = m["content"].(string)
	}
	for _, t := range objs(m["toolCalls"]) {
		tool := proto.CloudTool{Name: firstStr(t, "name", "title"), Status: toolStatus(str(t["status"])),
			Summary: clip(Redact(firstStr(t, "summary", "url", "command", "result")), summaryMax)}
		if tool.Name == "" {
			tool.Name = "tool"
		}
		e.busy = e.busy || tool.Status == "running"
		e.msg.Tools = append(e.msg.Tools, tool)
	}
	if js := str(m["jobStatus"]); js != "" && !doneRe.MatchString(js) {
		e.busy = e.busy || runningRe.MatchString(js)
	}
	e.failed = Redact(str(m["error"]))
	if js := str(m["jobStatus"]); e.failed == "" && errorRe.MatchString(js) {
		e.failed = "云 Agent 这一回合出错 (" + js + ")"
	}
	if text == "" {
		text = e.failed
	}
	e.msg.Text = Redact(text)
	return e
}

func normalizeAll(rows []obj) []entry {
	out := make([]entry, 0, len(rows))
	for _, r := range rows {
		out = append(out, normalize(r))
	}
	return out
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

// Turn-end knobs; tests shorten them. BotArk may answer one send with
// several assistant messages (Hark: an empty placeholder, a short conclusion,
// then a long report), so a turn nothing has ended yet is done only when it
// is quiet: no running tool or stream, the agent not reported busy, and no
// change for TurnQuiet (EmptyQuiet when it has no text at all).
var (
	TurnQuiet     = 10 * time.Second
	EmptyQuiet    = 2 * time.Minute
	ActivityStale = 10 * time.Minute // a busy activity report older than this no longer holds a turn open
)

// turn is the assistant messages answering one send, in order.
type turn struct {
	list   []entry
	closed bool // a later message (a user message or another send's reply) ends it
}

// match finds the turn answering messageID in an ordered list. BotArk's send
// answers with the id of the reply's first assistant message on Hark and of
// the sent message elsewhere: an assistant message with the id starts the
// turn; else the sent message does, and pairing by order, the turn is the
// next run of assistant messages no earlier tracked send has claimed
// (untracked user messages in between do not count). Several tracked sends
// queued before one run take one message each, the last one the rest. after
// reports assistant messages after a sent message that all went to earlier
// sends, so a refused match can be told from none yet.
func match(list []entry, messageID string, tracked map[string]bool) (t turn, ok, after bool) {
	mid := canon(messageID)
	claims := func(id string) bool { return id == mid || tracked[id] }
	anchor := map[string]int{}
	for i, x := range list {
		if x.msg.Role == "assistant" && !x.local {
			if _, seen := anchor[x.msg.ID]; !seen {
				anchor[x.msg.ID] = i
			}
		}
	}
	starts := func(j int) bool { // another tracked send's reply starts at j
		id := list[j].msg.ID
		return claims(id) && anchor[id] == j
	}
	runEnd := func(i int) int {
		j := i
		for j < len(list) && list[j].msg.Role == "assistant" && (j == i || !starts(j)) {
			j++
		}
		return j
	}
	if i, found := anchor[mid]; found {
		j := runEnd(i)
		return turn{list: list[i:j], closed: j < len(list)}, true, true
	}
	var queue []string
	for i := 0; i < len(list); {
		x := list[i]
		if x.msg.Role == "user" {
			if _, hasReply := anchor[x.msg.ID]; claims(x.msg.ID) && !hasReply {
				queue = append(queue, x.msg.ID)
			}
			i++
			continue
		}
		j := runEnd(i)
		if starts(i) { // that send's own reply
			i = j
			continue
		}
		run := list[i:j]
		for k, id := range queue {
			var part turn
			switch {
			case k >= len(run):
			case k < len(queue)-1:
				part = turn{list: run[k : k+1], closed: true}
			default:
				part = turn{list: run[k:], closed: j < len(list)}
			}
			if id == mid {
				return part, part.list != nil, true
			}
		}
		queue = nil
		i = j
	}
	return turn{}, false, false
}

// Outcome is where the reply to one message stands.
type Outcome struct {
	Reply   *proto.CloudMessage
	Pending bool
	Failed  string // BotArk's error on a finished reply
	After   bool   // no reply yet, though an assistant message follows (claimed by an earlier send)
	// MessageID is the task message a stand-in id names, once it went out;
	// Connecting is set while it waits for the agent to connect.
	MessageID  string
	Connecting int64
	until      time.Time // pending only until this, when nothing changes before
}

// Wire is the outcome as agents get it.
func (o Outcome) Wire() proto.CloudReply {
	return proto.CloudReply{Pending: o.Pending, Reply: o.Reply, Error: o.Failed, MessageID: o.MessageID, Connecting: o.Connecting}
}

// turnState is what the session says beyond its messages.
type turnState struct {
	now  time.Time
	busy bool // BotArk reports the agent busy in this session
}

// joined is a turn as one reply: its non-empty texts, a blank line apart, and
// all its tools; the id is its last message's.
func joined(t turn) proto.CloudMessage {
	last := t.list[len(t.list)-1]
	m := proto.CloudMessage{ID: last.msg.ID, Role: "assistant", CreatedAt: t.list[0].msg.CreatedAt}
	var texts []string
	for _, e := range t.list {
		if strings.TrimSpace(e.msg.Text) != "" {
			texts = append(texts, e.msg.Text)
		}
		m.Tools = append(m.Tools, e.msg.Tools...)
	}
	m.Text = strings.Join(texts, "\n\n")
	return m
}

func outcomeOf(list []entry, messageID string, tracked map[string]bool, st turnState) Outcome {
	t, ok, after := match(list, messageID, tracked)
	if !ok {
		return Outcome{Pending: true, After: after}
	}
	m := joined(t)
	o := Outcome{Reply: &m}
	var busy bool
	var changed time.Time
	for _, e := range t.list {
		busy = busy || e.busy
		if e.seen.After(changed) {
			changed = e.seen
		}
	}
	last := t.list[len(t.list)-1]
	switch {
	case busy:
		o.Pending = true
	case last.failed != "":
		o.Failed = last.failed
	case t.closed:
	case st.busy:
		o.Pending = true
	default:
		need := TurnQuiet
		if strings.TrimSpace(m.Text) == "" {
			need = EmptyQuiet
		}
		if st.now.IsZero() {
			st.now = time.Now()
		}
		o.Pending = !changed.IsZero() && st.now.Sub(changed) < need
		if o.Pending {
			o.until = changed.Add(need)
		}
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
