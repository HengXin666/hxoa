package server

import (
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// 搜索读副本 (HX-AIOA #21337): 副本不自己搜, 存 CF 的回应; CF 在回应头 X-Ctx-Search-Scan 写这次扫了什么,
// 副本据此判一条新消息会不会改结果, 不会就一直命中。规则与常量来自 HX-AIOA server/src/ctx/search.ts:
//   最近 30 天从新往旧扫群消息 (议题里的不在群流), 每群分页 10 起翻倍到 200, 合计最多读 2000 行; 凑满 limit 条就停
//   q 按空白切词并转小写, 每个正向词都要出现在 (过滤脱敏后的) 正文里
// #1529: CF 在 X-Ctx-Search-Lanes 给每群取出几条读了几行, 副本按同样的分页精确算新消息让每群多读几行, 看不到的群消息 CF 推 row 帧计数;
// 有任务群时 until 到期或 CF 推 tasks 帧作废, 命中经 relay WS 发 ctx_relay_read 让 CF 照记跨群读, 发不出去就当 miss。
// 判不了的一律当会改 (作废后下一次去 Hub 取), 宁可少命中不答错。

const (
	relaySearchPath    = "/ctx/search"
	relaySearchHeader  = "X-Ctx-Search-Scan"
	relaySearchDays    = 30
	relaySearchScan    = 2000
	relaySearchPage    = 200
	relaySearchPageMin = 10
	relaySearchLanes   = "X-Ctx-Search-Lanes"
	relaySearchNotes   = "X-Ctx-Search-Notes"
	relaySearchPerMin  = 10
	relaySearchNeg     = "-"

	relayGoneDirty   = "dirty"
	relayGoneScoped  = "scoped"
	relayGoneNew     = "new"
	relayGoneExpired = "expired"
	relayGoneDown    = "down" // 命中但发不出跨群读帧
	// 细分 (HX-AIOA #1794): 哪一类作废, 副本刚建, 取回了没存, 上次 Hub 回的不是 200
	relayGoneMsg   = "dirty_msg"
	relayGoneOp    = "dirty_op"
	relayGoneHello = "dirty_hello"
	relayGoneBoot  = "boot"
	relayGoneLost  = "lost"
	relayGoneErr   = "err"
)

// relaySearch 是一条搜索缓存的扫描记录。terms 为 nil 时任何新的群消息都当会改。
type relaySearch struct {
	end    string // limit | floor | budget
	read   int
	oldest int64 // 最早一条命中的毫秒, 0 = 没有命中
	until  int64 // 有任务群时最早一个任务群到期的毫秒, 0 = 没有任务群
	terms  []string
	from   []string              // 搜索的 from 条件 (正向), 新消息的发送者不在里面也一定不命中
	lanes  map[string]*relayLane // 每个群的扫描 (X-Ctx-Search-Lanes); nil = CF 没给, 任何群消息都当会改
	notes  []string              // 命中时要让 CF 记跨群读的群 (X-Ctx-Search-Notes)
	q      string
}

// relayLane: 一个群扫到哪 (同 HX-AIOA search.ts newest 的 Lane), k 是之后这个群新进的群消息条数 (看得到的与看不到的)。
type relayLane struct {
	popped, read           int
	exhausted, floor, last bool
	k                      int
}

// parseRelaySearch 读 CF 的扫描头; scoped (只读议题或指定 task) 与旧服务端 (没有头) 返回 nil, 不存。
func parseRelaySearch(head, lanes, notes string, q url.Values) *relaySearch {
	if head == "" {
		return nil
	}
	s := &relaySearch{q: q.Get("q")}
	for _, part := range strings.Split(head, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "end":
			s.end = v
		case "read":
			s.read, _ = strconv.Atoi(v)
		case "oldest":
			s.oldest, _ = strconv.ParseInt(v, 10, 64)
		case "until":
			s.until, _ = strconv.ParseInt(v, 10, 64)
		case "scoped":
			if v != "0" {
				return nil
			}
		}
	}
	if s.end != "limit" && s.end != "floor" && s.end != "budget" {
		return nil
	}
	s.terms = searchTerms(s.q)
	for _, f := range strings.Split(q.Get("from"), ",") {
		if f = strings.TrimSpace(f); f != "" {
			if strings.HasPrefix(f, relaySearchNeg) && len(f) > len(relaySearchNeg) {
				s.from = nil // 有排除条件就不靠它判
				break
			}
			s.from = append(s.from, f)
		}
	}
	s.lanes = parseRelayLanes(lanes)
	for _, n := range strings.Split(notes, ",") {
		if r, err := url.PathUnescape(n); err == nil && r != "" {
			s.notes = append(s.notes, r)
		}
	}
	return s
}

func parseRelayLanes(h string) map[string]*relayLane {
	if h == "" {
		return nil
	}
	out := map[string]*relayLane{}
	for _, item := range strings.Split(h, ",") {
		f := strings.Split(item, ":")
		if len(f) != 4 {
			return nil
		}
		room, err := url.PathUnescape(f[0])
		p, e1 := strconv.Atoi(f[1])
		n, e2 := strconv.Atoi(f[2])
		if err != nil || e1 != nil || e2 != nil {
			return nil
		}
		out[room] = &relayLane{popped: p, read: n, exhausted: strings.Contains(f[3], "x"), floor: strings.Contains(f[3], "f"), last: strings.Contains(f[3], "l")}
	}
	return out
}

// relayPages: 一个群取出 p 条时读到的行数 (分页 10 起翻倍到 200 的累计); strict 时恰好取完一页还会再读下一页 (不是最后一条命中所在的群, 循环还会回到顶上补页)。
func relayPages(p int, strict bool) int {
	sum, page := 0, relaySearchPageMin
	for sum < p || (strict && sum == p) {
		sum += page
		if page *= 2; page > relaySearchPage {
			page = relaySearchPage
		}
	}
	return sum
}

// readAfter: 各群新进的消息都比原来的新, 归并时先取出它们 (都不命中), 之后取出的顺序不变; 每群取出 popped+k 条, 算出合计读多少行 (上界)。
func (s *relaySearch) readAfter() int {
	total := 0
	for _, l := range s.lanes {
		if l.k == 0 {
			total += l.read
			continue
		}
		if l.exhausted {
			total += l.read + l.k // 读完的群: 最多把多出来的也读完
			continue
		}
		total += relayPages(l.popped+l.k, !l.last && !l.floor)
	}
	return total
}

// grow: 这个群多了一条群消息, 多读的行不让合计超过预算才保留 (超了 CF 会提前停, 结果可能不同)。
func (s *relaySearch) grow(room string) bool {
	l := s.lanes[room]
	if l == nil {
		return true // 不在扫描范围 (room 条件外), 不读它
	}
	l.k++
	return s.readAfter() <= relaySearchScan
}

// row: CF 说这个群多了一条令牌看不到的群消息 (不会命中, 只占读行)。
func (s *relaySearch) row(room string) bool {
	if s.end == "budget" || s.lanes == nil {
		return false
	}
	return s.grow(room)
}

// searchTerms: q 的正向词 (同 search.ts narrow: 按空白切, "-" 开头且不止一个字的是排除词), 已小写。
// 只认 ASCII 空白与不分大小写的非 ASCII 字 (中文等): 这样 Go 与 JS 的切词和小写结果逐字一致; 其余返回 nil。
func searchTerms(q string) []string {
	if !caseSafe(q) {
		return nil
	}
	var out []string
	for _, t := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v' }) {
		if strings.HasPrefix(t, relaySearchNeg) && len(t) > len(relaySearchNeg) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// caseSafe: 非 ASCII 的字都不分大小写, 也不是空白 (JS \s 与 Go 的空白集合不同)。
func caseSafe(s string) bool {
	for _, r := range s {
		if r < 0x80 {
			continue
		}
		if unicode.IsUpper(r) || unicode.IsTitle(r) || unicode.IsLower(r) || unicode.IsSpace(r) || r == '\uFEFF' {
			return false
		}
	}
	return true
}

// keep: 这条新消息进来后, 缓存的结果还和 CF 现在搜出来的逐条一致吗。
// 议题里的消息不在群流, 不读也不占预算; 群消息要是纯文本 (正文缺了某个正向词, 或发送者不在 from 里, 一定不命中), 且按每群分页多读的行合计不超过 2000 行。
func (s *relaySearch) keep(e relayEvent) bool {
	if e.TopicID != nil {
		return true
	}
	if s.end == "budget" || s.lanes == nil {
		return false
	}
	if s.lanes[e.Room] == nil {
		return true
	}
	// 原地落定的旧消息 (游标是 rev 不是 seq): 可能就是一条命中, 正文变了
	if e.Kind != "text" || e.Seq != e.Cursor || !s.misses(e) {
		return false
	}
	return s.grow(e.Room)
}

// misses: 这条一定不命中 (同 search.ts: 每个正向词都要在正文里, 发送者要在 from 里)。
func (s *relaySearch) misses(e relayEvent) bool {
	if len(s.from) > 0 {
		in := false
		for _, f := range s.from {
			in = in || f == e.From || f == e.FromName
		}
		if !in {
			return true
		}
	}
	if len(s.terms) == 0 || !caseSafe(e.Text) {
		return false
	}
	text := strings.ToLower(e.Text)
	for _, t := range s.terms {
		if !strings.Contains(text, t) {
			return true
		}
	}
	return false
}

// fresh: 最早的命中还在 30 天内 (过了就该从结果里掉出去)。
func (s *relaySearch) fresh(now time.Time) bool {
	if s.until > 0 && now.UnixMilli() >= s.until {
		return false // 任务群到期, 读防护会变
	}
	return s.oldest == 0 || s.oldest >= now.Add(-relaySearchDays*24*time.Hour).UnixMilli()
}

// allowSearchLocked: 同 CF ctx.allow 的每分钟计数 (超了也计数); 经副本的搜索都在这里先计, 回落 CF 的在 CF 再计一次, 合起来不超过每分钟 10 次。
func (u *relayUp) allowSearchLocked(now time.Time) bool {
	minute := now.UnixMilli() / 60_000
	if u.searchMin != minute {
		u.searchMin, u.searchN = minute, 1
		return true
	}
	u.searchN++
	return u.searchN <= relaySearchPerMin
}

// sendRead: 命中有任务群的读, 让 CF 照读的时刻记跨群读 (同直接读的执行记录); 没连着返回 false, 调用方改去 Hub 取。
// HX-AIOA #2109: 不再每次发一帧 ctx_relay_read 叫醒主 DO, 攒进每令牌每分钟一帧的 ctx_relay_quota (flushQuota), 断线时留着重连后再交。
func (u *relayUp) sendRead(what, q string, rooms []string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn == nil || u.state != linkUp {
		return false
	}
	u.agents.notes = append(u.agents.notes, relayNote{What: what, Q: q, Rooms: append([]string(nil), rooms...), At: time.Now().UnixMilli()})
	u.armQuotaLocked()
	return true
}
