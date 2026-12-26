package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 读副本按页增量第三片 (HX-AIOA #1794): 同一把令牌, 同一个群 (同 task) 的群尾巴页模型是这个群最新一段消息的窗口,
// 别的形状 (另一个 limit / before 条数 / max_chars, 带了 Hub 忽略的 after, 窗口里的 anchor=<seq> 前后) 从窗口里切出来本地渲染,
// 不再各自回主库 (原来每种查询串各算一个键, 每个都 miss_new 一次)。议题详情同理: 另一个 limit, 以及窗口里 before=<seq> 的更早一页。
// 切的规则照 Hub: server/src/ctx/read.ts messages, server/src/topic/api.ts get, topicMessages; 渲染同 renderCtx (已逐字节对拍)。
// 窗口不够 (要的比存的多, anchor 不在窗口里) 照旧回主库, 计量记 miss_new_wide; 同群有别的 task 的页记 miss_new_task。

const (
	ctxDefaultLimit   = 50   // protocol CTX_DEFAULT_LIMIT
	ctxMaxLimit       = 200  // protocol CTX_MAX_LIMIT
	ctxDefaultMax     = 500  // protocol CTX_DEFAULT_MAX_CHARS
	ctxMaxCharsCap    = 8000 // server CTX_MAX_CHARS_CAP
	topicPageDefault  = 30   // protocol TOPIC_PAGE_DEFAULT
	topicPageMax      = 200  // protocol TOPIC_PAGE_MAX
	jsMaxSafe         = int64(1<<53 - 1)
	ctxSeqAnchorFloor = int64(1e12) // server read.ts MS_FLOOR: 比它小的纯数字 anchor 是 seq
	relayGoneWide     = "new_wide"
	relayGoneTask     = "new_task"
)

// jsParseInt 同 JS Number.parseInt(raw, 10): 跳过开头空白, 可带正负号, 取开头的数字; 没有数字 ok=false。
// 位数太多 (JS 里会失精度) 也 ok=false, 让调用方当判不了。
func jsParseInt(raw string) (int64, bool) {
	s := strings.TrimLeftFunc(raw, jsSpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg, s = s[0] == '-', s[1:]
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i > 15 {
		return 0, false
	}
	n, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil {
		return 0, false
	}
	if neg {
		n = -n
	}
	return n, true
}

// jsClampInt 同 server http.ts clampInt: 解析不了或负数给 fallback, 否则不超过 max。big 为 true 时是位数太多判不了。
func jsClampInt(raw string, present bool, fallback, max int64) (n int64, big bool) {
	if !present {
		return fallback, false
	}
	v, ok := jsParseInt(raw)
	if !ok {
		s := strings.TrimLeft(strings.TrimLeftFunc(raw, jsSpace), "+-")
		if len(s) > 0 && s[0] >= '0' && s[0] <= '9' {
			return 0, true
		}
		return fallback, false
	}
	if v < 0 {
		return fallback, false
	}
	if v > max {
		return max, false
	}
	return v, false
}

// relayMaxChars 同 server view.ts outOf 的 maxChars。
func relayMaxChars(q url.Values) (int, bool) {
	raw, present := q["max_chars"]
	if !present {
		return ctxDefaultMax, true
	}
	n, ok := jsParseInt(raw[0])
	switch {
	case !ok:
		s := strings.TrimLeft(strings.TrimLeftFunc(raw[0], jsSpace), "+-")
		if len(s) > 0 && s[0] >= '0' && s[0] <= '9' {
			return 0, false // 位数太多, 判不了
		}
		return ctxDefaultMax, true
	case n == 0:
		return 0, true
	case n > 0:
		if n > ctxMaxCharsCap {
			n = ctxMaxCharsCap
		}
		return int(n), true
	}
	return ctxDefaultMax, true
}

// relayPageReq: 一次群尾巴 / 议题详情读要的那一段。
type relayPageReq struct {
	room     string // 群尾巴: 哪个群
	topic    int64  // 议题详情: 议题 id
	task     string // 查询里的 task (不同 task 的读防护不同, 不共用)
	newest   bool
	n        int   // 最新一页要几条 (群尾巴 before ?? limit, 议题 limit)
	anchor   int64 // 群尾巴 anchor=<seq>
	b, f     int   // 群尾巴 anchor 前后各几条
	tn       int   // 议题范围令牌的群尾巴 anchor 读: anchor 及之前最近几条 (Hub topicsBefore 的 before ?? limit)
	before   int64 // 议题 before=<seq> (更早的一页)
	maxChars int
}

var (
	relayMsgKeys   = map[string]bool{"room": true, "limit": true, "before": true, "after": true, "anchor": true, "max_chars": true, "task": true, "format": true}
	relayTopicKeys = map[string]bool{"limit": true, "before": true, "max_chars": true, "task": true, "format": true}
)

// relayTaskOf: 查询里的 task 原样 (带没带也区分)。
func relayTaskOf(q url.Values) string {
	if v, ok := q["task"]; ok {
		return "=" + strings.Join(v, ",")
	}
	return ""
}

// parseRelayPageReq: 这次读能不能从窗口切 (文本格式, 只认已知参数, 每个参数只给一次); 不能返回 false。
func parseRelayPageReq(sub string, q url.Values) (relayPageReq, bool) {
	var r relayPageReq
	keys := relayMsgKeys
	topicM := relayTopicPath.FindStringSubmatch(sub)
	if topicM != nil {
		keys = relayTopicKeys
	} else if sub != "/ctx/messages" {
		return r, false
	}
	for k, v := range q {
		if !keys[k] || len(v) != 1 {
			return r, false
		}
	}
	if q.Get("format") == "json" {
		return r, false
	}
	mc, ok := relayMaxChars(q)
	if !ok {
		return r, false
	}
	r.maxChars, r.task = mc, relayTaskOf(q)
	get := func(k string) (string, bool) {
		v, ok := q[k]
		if !ok {
			return "", false
		}
		return v[0], true
	}
	if topicM != nil {
		id, err := strconv.ParseInt(topicM[1], 10, 64)
		if err != nil || id <= 0 || id > jsMaxSafe {
			return r, false
		}
		r.topic = id
		raw, has := get("before")
		before, big := jsClampInt(raw, has, jsMaxSafe, jsMaxSafe)
		lraw, lhas := get("limit")
		limit, big2 := jsClampInt(lraw, lhas, topicPageDefault, topicPageMax)
		if big || big2 {
			return r, false
		}
		if before == 0 {
			before = jsMaxSafe
		}
		if limit == 0 {
			limit = topicPageDefault
		}
		r.before, r.n, r.newest = before, int(limit), before == jsMaxSafe
		return r, true
	}
	r.room = q.Get("room")
	if r.room == "" {
		return r, false
	}
	lraw, lhas := get("limit")
	limit, big := jsClampInt(lraw, lhas, ctxDefaultLimit, ctxMaxLimit)
	if big {
		return r, false
	}
	if limit == 0 {
		limit = ctxDefaultLimit
	}
	opt := func(k string) (*int64, bool) {
		raw, has := get(k)
		if !has {
			return nil, true
		}
		v, big := jsClampInt(raw, true, 0, ctxMaxLimit)
		return &v, !big
	}
	before, ok1 := opt("before")
	after, ok2 := opt("after")
	if !ok1 || !ok2 {
		return r, false
	}
	araw, ahas := get("anchor")
	if !ahas || araw == "newest" {
		// 最新一页: Hub 忽略 after
		r.newest, r.n = true, int(limit)
		if before != nil {
			r.n = int(*before)
		}
		return r, r.n > 0
	}
	if !relayDigits.MatchString(araw) || len(araw) > 15 {
		return r, false // 时间 anchor 要问库
	}
	a, _ := strconv.ParseInt(araw, 10, 64)
	if a <= 0 || a >= ctxSeqAnchorFloor {
		return r, false
	}
	r.anchor = a
	r.tn = int(limit)
	if before != nil {
		r.tn = int(*before)
	}
	if before == nil && after == nil {
		half := limit / 2
		r.b, r.f = int(half), int(limit-half-1)
	} else {
		if before != nil {
			r.b = int(*before)
		}
		if after != nil {
			r.f = int(*after)
		}
	}
	return r, true
}

// slice 从页模型的窗口里切出这次要的一段; 窗口不够返回 false。
func (m *relayModel) slice(r relayPageReq) ([]relayWin, bool) {
	w := m.Window
	if r.topic > 0 {
		// 议题: before 之前最近 n 条 (topicMessages), 窗口里够 n 条才切 (撤回的不进窗口, 不够时判不了是不是到头)
		end := len(w)
		for end > 0 && w[end-1].Seq >= r.before {
			end--
		}
		if end < r.n {
			return nil, false
		}
		return w[end-r.n : end], true
	}
	// 群尾巴的窗口比 limit 短说明群里只有这些 (groupBefore 读满 limit 才停), 要多少都切得出
	whole := m.Limit > 0 && len(w) < m.Limit
	if len(m.Topics) > 0 && !r.newest {
		// 议题范围令牌 (HX-AIOA #1794 第四片): Hub 读的是这些议题里 seq <= anchor 最近 tn 条 (不要求 anchor 在窗口, 不判可见)
		if r.tn <= 0 {
			return nil, false
		}
		end := 0
		for end < len(w) && w[end].Seq <= r.anchor {
			end++
		}
		if end >= r.tn {
			return w[end-r.tn : end], true
		}
		return w[:end], whole
	}
	if r.newest {
		if len(w) >= r.n {
			return w[len(w)-r.n:], true
		}
		return w, whole
	}
	i := -1
	for j := range w {
		if w[j].Seq == r.anchor {
			i = j
			break
		}
	}
	if i < 0 || w[i].M == nil {
		return nil, false // 不在窗口, 或令牌看不到 (Hub 回 404)
	}
	start := i - r.b
	if start < 0 {
		if !whole {
			return nil, false
		}
		start = 0
	}
	// 窗口一直补到群里最新一条, anchor 之后不够 f 条就是只有这些
	end := i + 1 + r.f
	if end > len(w) {
		end = len(w)
	}
	return w[start:end], true
}

// deriveLocked: 缓存里同一把令牌同一页 (同群或同议题, 同 task) 的页模型能切出这次读就给回应 (不存); why 是切不出时细分的回落原因。
func (u *relayUp) deriveLocked(sub string, q url.Values, now time.Time) (relayCached, string, bool) {
	if q.Get("format") == "json" && relayTopicPath.MatchString(sub) {
		return u.deriveTopicJSONLocked(sub, q, now)
	}
	r, ok := parseRelayPageReq(sub, q)
	if !ok {
		return relayCached{}, "", false
	}
	why := ""
	for k, c := range u.cache {
		m := c.model
		if m == nil || c.status != http.StatusOK || !relayFresh(c, now) {
			continue
		}
		if r.topic > 0 && m.topic != r.topic || r.topic == 0 && (m.topic > 0 || m.room != r.room) {
			continue
		}
		if p, _, _ := strings.Cut(k, "?"); p != sub {
			continue
		}
		if c.task != r.task {
			if why == "" {
				why = relayGoneTask
			}
			continue
		}
		win, ok := m.slice(r)
		if !ok {
			why = relayGoneWide
			continue
		}
		msgs := make([]*ctxMsg, 0, len(win))
		for _, x := range win {
			if x.M != nil {
				msgs = append(msgs, x.M)
			}
		}
		tz := 480
		if m.Tz != nil {
			tz = *m.Tz
		}
		text, cur := renderCtx(msgs, r.maxChars, m.Budget, tz)
		out := relayCached{status: http.StatusOK, at: c.at, room: c.room, topic: c.topic, until: c.until, notes: c.notes, what: c.what, task: c.task, hdr: c.hdr.Clone(), model: &relayModel{Prefix: m.Prefix}}
		relayPageBody(&out, text, cur)
		out.model = nil
		return out, "", true
	}
	return relayCached{}, why, false
}

// relayFresh: 缓存条目还没过期 (同 relayRead 的判法)。
func relayFresh(c relayCached, now time.Time) bool {
	return now.Sub(c.at) <= relayCacheAge && (c.search == nil || c.search.fresh(now)) && (c.until <= 0 || now.UnixMilli() < c.until)
}

// touches: 群里这条 (seq) 原地改了会不会改这一页: 在窗口里, 或 (不是快照页时) 窗口里有引用它的, 或有合并转发 (摘要可能按原消息重算) 才会。
func (m *relayModel) touches(seq int64) bool {
	for _, w := range m.Window {
		if w.Seq == seq {
			return true
		}
		// 快照页 (Hub 给 snap): 引用与转发摘要不随原消息变, 只看窗口成员 (改卡 / 改消息不再让引用它的页作废)
		if !m.Snap && w.M != nil && (w.M.Bundle != nil || (w.M.Quote != nil && w.M.Quote.Seq == seq)) {
			return true
		}
	}
	return false
}

// deriveTopicJSONLocked: 议题详情的 json 读 (HX-AIOA #1794 第四片) 从同一议题, 同 task, 同 limit 同 max_chars 的最新一页答: 那一页取回后没补过页
// (议题里没来新消息) 时 Hub 的 json 回应就是它取回时去掉 relay 的那份; 补过页或形状不同切不了 (json 里的条数与参与者副本算不了)。
func (u *relayUp) deriveTopicJSONLocked(sub string, q url.Values, now time.Time) (relayCached, string, bool) {
	tq := url.Values{}
	for k, v := range q {
		if k != "format" {
			tq[k] = v
		}
	}
	if len(q["format"]) != 1 {
		return relayCached{}, "", false
	}
	r, ok := parseRelayPageReq(sub, tq)
	if !ok || !r.newest {
		return relayCached{}, "", false
	}
	why := ""
	for k, c := range u.cache {
		m := c.model
		if m == nil || m.topic != r.topic || c.status != http.StatusOK || !relayFresh(c, now) {
			continue
		}
		if p, _, _ := strings.Cut(k, "?"); p != sub {
			continue
		}
		if c.task != r.task {
			if why == "" {
				why = relayGoneTask
			}
			continue
		}
		if c.json == nil || m.Limit != r.n || m.MaxChars != r.maxChars {
			why = relayGoneWide
			continue
		}
		return relayCached{status: http.StatusOK, at: c.at, room: c.room, topic: c.topic, until: c.until, notes: c.notes, what: c.what, task: c.task, hdr: c.jsonHdr.Clone(), body: c.json, ctype: c.jsonType}, "", true
	}
	return relayCached{}, why, false
}
