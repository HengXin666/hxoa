package server

import (
	"bytes"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 读副本按页增量 (HX-AIOA #1794): 议题详情与群尾巴的最新一页存窗口, 新消息按流里的 msg 补进页尾, 照 HX-AIOA protocol
// ctx-render.ts 的 renderCtx 渲染; 取回时与 Hub 给的 text 逐字节核对过才按页补, 对不上照旧整份作废。

// ctxMsg: HX-AIOA protocol CtxMsg 里渲染要用的字段 (读接口归一后的原始消息, 未去重名未截断)。
type ctxMsg struct {
	Seq      int64   `json:"seq"`
	Ts       int64   `json:"ts"`
	Room     string  `json:"room"`
	RoomName *string `json:"roomName"`
	From     string  `json:"from"`
	Name     string  `json:"name"`
	Text     string  `json:"text"`
	Bot      bool    `json:"bot"`
	Gone     bool    `json:"gone"`
	Quote    *struct {
		Seq  int64  `json:"seq"`
		From string `json:"from"`
		Name string `json:"name"`
		Text string `json:"text"`
	} `json:"quote"`
	Attach *struct {
		Type    string `json:"type"`
		Summary string `json:"summary"`
		Handle  string `json:"handle"`
	} `json:"attach"`
	Bundle *struct {
		Count int `json:"count"`
		Head  []struct {
			From string `json:"from"`
			Name string `json:"name"`
			Text string `json:"text"`
		} `json:"head"`
	} `json:"bundle"`
}

type relayWin struct {
	Seq int64   `json:"seq"`
	M   *ctxMsg `json:"m,omitempty"`
}

// relayModel: Hub 回应里的 relay (CtxRelayModel) 加上这页是谁的 (群流的群, 或议题 id)。
type relayModel struct {
	Window   []relayWin `json:"window"`
	Limit    int        `json:"limit"`
	MaxChars int        `json:"maxChars"`
	Budget   int        `json:"budget"`
	Tz       *int       `json:"tz"` // 不给是 renderCtx 默认的 480
	Prefix   string     `json:"prefix"`
	Text     string     `json:"text"`
	Cursor   *int64     `json:"cursor"`
	Topics   []int64    `json:"topics"` // 议题范围令牌的群尾巴 (HX-AIOA #1794 第四片): 窗口是这些议题里最近 limit 条, 只按这些议题补页
	Snap     bool       `json:"snap"`   // 引用与合并转发摘要是快照 (HX-AIOA #1794: 令牌没有过滤规则), 原消息改了不改这一页
	room     string     // 群尾巴: 哪个群 (议题页为空)
	topic    int64      // 议题页: 议题 id
}

const (
	ctxQuoteChars = 20
	ctxEllipsis   = "…"
	ctxIndent     = "\n  "
)

// jsSpace: JS 正则 \s 与 String.prototype.trim 认的空白。
func jsSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

func jsTrim(s string) string { return strings.TrimFunc(s, jsSpace) }

func oneLine(s string) string {
	var b strings.Builder
	sp := false
	for _, r := range s {
		if jsSpace(r) {
			sp = true
			continue
		}
		if sp && b.Len() > 0 {
			b.WriteByte(' ')
		}
		sp = false
		b.WriteRune(r)
	}
	return b.String()
}

func ctxClip(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	n := 0
	for i := range s {
		if n == max {
			return s[:i] + ctxEllipsis
		}
		n++
	}
	return s
}

// utf16Len: JS 字符串的 length。
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// ctxNames 同 CtxNames: 不同发送人同名时后来者加 #2, #3。
type ctxNames struct {
	byFrom map[string]string
	count  map[string]int
}

func (n *ctxNames) of(from, name string) string {
	k := from + "\x00" + name
	if hit, ok := n.byFrom[k]; ok {
		return hit
	}
	n.count[name]++
	out := name
	if c := n.count[name]; c > 1 {
		out = name + "#" + strconv.Itoa(c)
	}
	n.byFrom[k] = out
	return out
}

func ctxBody(m *ctxMsg, maxChars int) string {
	var parts []string
	if m.Bundle != nil {
		head := ""
		if len(m.Bundle.Head) > 0 {
			head = `, 首条 "` + ctxClip(oneLine(m.Bundle.Head[0].Text), ctxQuoteChars) + `"`
		}
		parts = append(parts, "[聊天记录 "+strconv.Itoa(m.Bundle.Count)+" 条"+head+" bundle:"+strconv.FormatInt(m.Seq, 10)+"]")
	} else if m.Attach != nil {
		s := "[" + m.Attach.Type + " " + oneLine(m.Attach.Summary) + " " + m.Attach.Handle + "]"
		if strings.HasPrefix(m.Attach.Handle, "file:") {
			s += " (取回: hxaioa ctx file " + strconv.FormatInt(m.Seq, 10) + ")"
		}
		parts = append(parts, s)
	}
	if m.Text != "" {
		parts = append(parts, strings.ReplaceAll(ctxClip(jsTrim(m.Text), maxChars), "\n", ctxIndent))
	}
	return strings.Join(parts, " ")
}

func ctxLocal(ts int64, tz int) (day, hm string) {
	t := time.UnixMilli(ts + int64(tz)*60_000).UTC()
	return t.Format("2006-01-02"), t.Format("15:04")
}

func ctxLine(m *ctxMsg, maxChars, tz int) string {
	_, hm := ctxLocal(m.Ts, tz)
	bot, quote := "", ""
	if m.Bot {
		bot = " [bot]"
	}
	if m.Quote != nil {
		quote = " ↩#" + strconv.FormatInt(m.Quote.Seq, 10) + "「" + ctxClip(oneLine(m.Quote.Text), ctxQuoteChars) + "」"
	}
	return "#" + strconv.FormatInt(m.Seq, 10) + " " + hm + " " + m.Name + bot + quote + ": " + ctxBody(m, maxChars)
}

func ctxLines(msgs []*ctxMsg, maxChars, tz int) string {
	rank := map[string]int{}
	for _, m := range msgs {
		if _, ok := rank[m.Room]; !ok {
			rank[m.Room] = len(rank)
		}
	}
	ord := append([]*ctxMsg(nil), msgs...)
	sort.SliceStable(ord, func(i, j int) bool {
		if rank[ord[i].Room] != rank[ord[j].Room] {
			return rank[ord[i].Room] < rank[ord[j].Room]
		}
		return ord[i].Seq < ord[j].Seq
	})
	out := make([]string, 0, len(ord)*2)
	room, day, first := "", "", true
	for _, m := range ord {
		d, _ := ctxLocal(m.Ts, tz)
		if first || m.Room != room || d != day {
			name := m.Room
			if m.RoomName != nil {
				name = *m.RoomName
			}
			out = append(out, "# "+name+" · "+d)
		}
		first, room, day = false, m.Room, d
		out = append(out, ctxLine(m, maxChars, tz))
	}
	return strings.Join(out, "\n")
}

// renderCtx 同 protocol renderCtx: 略去撤回的; 超出 budget 省略最早的, cursor 为保留部分最早一条的 seq。
func renderCtx(src []*ctxMsg, maxChars, budget, tz int) (string, *int64) {
	names := &ctxNames{byFrom: map[string]string{}, count: map[string]int{}}
	var shown []*ctxMsg
	for _, m := range src {
		if m.Gone {
			continue
		}
		c := *m
		c.Name = names.of(m.From, m.Name)
		if m.Quote != nil {
			q := *m.Quote
			q.Name = names.of(q.From, q.Name)
			c.Quote = &q
		}
		if m.Bundle != nil {
			b := *m.Bundle
			b.Head = append(b.Head[:0:0], m.Bundle.Head...)
			for i := range b.Head {
				b.Head[i].Name = names.of(b.Head[i].From, b.Head[i].Name)
			}
			c.Bundle = &b
		}
		shown = append(shown, &c)
	}
	sort.SliceStable(shown, func(i, j int) bool {
		if shown[i].Ts != shown[j].Ts {
			return shown[i].Ts < shown[j].Ts
		}
		return shown[i].Seq < shown[j].Seq
	})
	start := 0
	text := ctxLines(shown, maxChars, tz)
	for utf16Len(text) > budget && start < len(shown)-1 {
		start++
		text = ctxLines(shown[start:], maxChars, tz)
	}
	if start == 0 {
		return text, nil
	}
	cur := shown[start].Seq
	for _, m := range shown[start:] {
		if m.Seq < cur {
			cur = m.Seq
		}
	}
	n := strconv.Itoa(start)
	return ctxEllipsis + " 省略更早的 " + n + " 条, 续读 anchor=" + strconv.FormatInt(cur, 10) + "&before=" + n + "\n" + text, &cur
}

// render 按窗口渲染这一页的正文 (不含前缀)。
func (m *relayModel) render() (string, *int64) {
	msgs := make([]*ctxMsg, 0, len(m.Window))
	for _, w := range m.Window {
		if w.M != nil {
			msgs = append(msgs, w.M)
		}
	}
	tz := 480
	if m.Tz != nil {
		tz = *m.Tz
	}
	return renderCtx(msgs, m.MaxChars, m.Budget, tz)
}

func (m *relayModel) clone() *relayModel {
	c := *m
	c.Window = append([]relayWin(nil), m.Window...)
	c.Topics = append([]int64(nil), m.Topics...)
	return &c
}

// push 把一条新的 (seq 比窗口里的都大) 补进窗口, 满了去掉最早的一条; msg 为 nil 是令牌看不到的一行。
func (m *relayModel) push(seq int64, msg *ctxMsg) bool {
	if n := len(m.Window); n > 0 && seq <= m.Window[n-1].Seq {
		return false // 原地改的旧条 (卡片落定等) 不补, 作废
	}
	if msg != nil && msg.Seq != seq {
		return false
	}
	m.Window = append(m.Window, relayWin{Seq: seq, M: msg})
	if m.Limit > 0 && len(m.Window) > m.Limit {
		m.Window = append([]relayWin(nil), m.Window[len(m.Window)-m.Limit:]...)
	}
	return true
}

// owns: 这条消息落在这一页 (议题页按议题, 群尾巴按群且不在议题里; 议题范围令牌的群尾巴按群且在它读得到的议题里)。
func (m *relayModel) owns(room string, topic *int64) bool {
	if m.topic > 0 {
		return topic != nil && *topic == m.topic
	}
	if len(m.Topics) > 0 {
		return room == m.room && topic != nil && m.hasTopic(*topic)
	}
	return topic == nil && room == m.room
}

// hasTopic: 议题范围令牌的群尾巴页读得到这个议题。
func (m *relayModel) hasTopic(id int64) bool {
	for _, t := range m.Topics {
		if t == id {
			return true
		}
	}
	return false
}

// relayModelQuery: 这次读能不能按页增量 (议题详情与群尾巴的最新一页, 文本格式); 能就给去 Hub 取数的查询串。
func relayModelQuery(sub string, q map[string][]string) (string, bool) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if f := get("format"); f != "" && f != "text" && (f != "json" || !relayTopicPath.MatchString(sub)) {
		return "", false
	}
	drop, set := map[string]bool{}, map[string]string{}
	switch {
	case sub == "/ctx/messages":
		if get("room") == "" || (get("anchor") != "" && get("anchor") != "newest") {
			return "", false
		}
		// 最新一页 Hub 忽略 after, before 是条数 (同 limit): 换成 Hub 给页模型的形状, 回应不变 (HX-AIOA #1794 第三片)
		if _, ok := q["before"]; ok {
			n, big := jsClampInt(get("before"), true, 0, ctxMaxLimit)
			if big || n <= 0 {
				return "", false
			}
			drop["before"], drop["limit"] = true, true
			set["limit"] = strconv.FormatInt(n, 10)
		}
		drop["after"] = true
	case relayTopicPath.MatchString(sub):
		if get("before") != "" {
			return "", false
		}
		// 议题详情的 json 读 (HX-AIOA #1794 第四片) 也要页模型: 去掉 relay 原样回给 CLI, 窗口留着给别的形状切
	default:
		return "", false
	}
	out := url.Values{}
	for k, v := range q {
		if k != "format" && k != "relay_model" && !drop[k] {
			out[k] = v
		}
	}
	for k, v := range set {
		out.Set(k, v)
	}
	out.Set("format", "json")
	// 2: 议题范围令牌的群尾巴也要页模型 (HX-AIOA #1794 第四片, Hub 给 relay.topics); 旧 Hub 不认照文本格式回
	out.Set("relay_model", "2")
	return out.Encode(), true
}

// relayModelOf 解析 Hub 的 json 回应里的 relay, 本地渲染与它的 text 一致才给。
func relayModelOf(body []byte) (*relayModel, bool) {
	var r struct {
		Relay *relayModel `json:"relay"`
	}
	if json.Unmarshal(body, &r) != nil || r.Relay == nil {
		return nil, false
	}
	return r.Relay, true
}

// relayStripRelay: 去掉 Hub json 回应顶层最后一个键 relay, 其余字节原样 (= 不带 relay_model 时 Hub 的 json 回应, HX-AIOA #1794 第四片);
// relay 不在或不是最后一个键给 false。
func relayStripRelay(body []byte) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	for dec.More() {
		start := dec.InputOffset()
		k, err := dec.Token()
		if err != nil {
			return nil, false
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, false
		}
		if k != "relay" {
			continue
		}
		if dec.More() {
			return nil, false
		}
		if t, err := dec.Token(); err != nil || t != json.Delim('}') {
			return nil, false
		}
		end := dec.InputOffset()
		head := body[:start]
		if bytes.HasSuffix(head, []byte("{")) {
			return nil, false // 只有 relay 一个键: 不是页回应
		}
		out := append(append([]byte(nil), head...), '}')
		return append(out, body[end:]...), true
	}
	return nil, false
}

// verified: 本地按窗口渲染与 Hub 文本逐字节相同。
func (m *relayModel) verified() bool {
	text, cur := m.render()
	if text != m.Text || (cur == nil) != (m.Cursor == nil) || (cur != nil && *cur != *m.Cursor) {
		return false
	}
	m.Text = ""
	return true
}

// relayPageBody: 页模型的文本回应 (同 Hub 文本格式: 正文与续读头 X-Ctx-Cursor)。
func relayPageBody(c *relayCached, text string, cur *int64) {
	c.body = []byte(c.model.Prefix + text)
	c.ctype = relayTextPlain
	if c.hdr == nil {
		c.hdr = map[string][]string{}
	}
	if cur != nil {
		c.hdr.Set("X-Ctx-Cursor", strconv.FormatInt(*cur, 10))
	} else {
		c.hdr.Del("X-Ctx-Cursor")
	}
}

const relayTextPlain = "text/plain; charset=utf-8"
