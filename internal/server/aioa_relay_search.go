package server

import (
	"strconv"
	"strings"
	"time"
	"unicode"
)

// 搜索读副本 (HX-AIOA #21337): 副本不自己搜, 存 CF 的回应; CF 在回应头 X-Ctx-Search-Scan 写这次扫了什么,
// 副本据此判一条新消息会不会改结果, 不会就一直命中。规则与常量来自 HX-AIOA server/src/ctx/search.ts:
//   最近 30 天从新往旧扫群消息 (议题里的不在群流), 每群分页 10 起翻倍到 200, 合计最多读 2000 行; 凑满 limit 条就停
//   q 按空白切词并转小写, 每个正向词都要出现在 (过滤脱敏后的) 正文里
// 判不了的一律当会改 (作废后下一次去 Hub 取), 宁可少命中不答错。

const (
	relaySearchPath   = "/ctx/search"
	relaySearchHeader = "X-Ctx-Search-Scan"
	relaySearchDays   = 30
	relaySearchScan   = 2000
	relaySearchPage   = 200
	// 副本看不到的行 (令牌读不到的消息) 也占 CF 的读行预算; 留出余量, 缓存最长 relayCacheAge 内够用
	relaySearchSlack  = 400
	relaySearchPerMin = 10
	relaySearchNeg    = "-"

	relayGoneDirty   = "dirty"
	relayGoneScoped  = "scoped"
	relayGoneNew     = "new"
	relayGoneExpired = "expired"
)

// relaySearch 是一条搜索缓存的扫描记录。terms 为 nil 时任何新的群消息都当会改。
type relaySearch struct {
	end    string // limit | floor | budget
	read   int
	oldest int64 // 最早一条命中的毫秒, 0 = 没有命中
	terms  []string
	added  int             // 之后进来的 (判过不会命中的) 群消息条数
	rooms  map[string]bool // 之后进来消息的群 (每群多读最多一页)
}

// parseRelaySearch 读 CF 的扫描头; scoped (有任务群或只读议题) 与旧服务端 (没有头) 返回 nil, 不存。
func parseRelaySearch(head, q string) *relaySearch {
	if head == "" {
		return nil
	}
	s := &relaySearch{rooms: map[string]bool{}}
	for _, part := range strings.Split(head, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "end":
			s.end = v
		case "read":
			s.read, _ = strconv.Atoi(v)
		case "oldest":
			s.oldest, _ = strconv.ParseInt(v, 10, 64)
		case "scoped":
			if v != "0" {
				return nil
			}
		}
	}
	if s.end != "limit" && s.end != "floor" && s.end != "budget" {
		return nil
	}
	s.terms = searchTerms(q)
	return s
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
// 议题里的消息不在群流, 不读也不占预算; 群消息要是纯文本, 且缺了某个正向词 (一定不命中), 且多读的行不会顶到预算。
func (s *relaySearch) keep(e relayEvent) bool {
	if e.TopicID != nil {
		return true
	}
	// 原地落定的旧消息 (游标是 rev 不是 seq): 可能就是一条命中, 正文变了
	if s.end == "budget" || s.terms == nil || len(s.terms) == 0 || e.Kind != "text" || e.Seq != e.Cursor || !caseSafe(e.Text) {
		return false
	}
	text := strings.ToLower(e.Text)
	miss := false
	for _, t := range s.terms {
		if !strings.Contains(text, t) {
			miss = true
			break
		}
	}
	if !miss {
		return false
	}
	rooms := len(s.rooms)
	if !s.rooms[e.Room] {
		rooms++
	}
	// 每个多了消息的群最多多读一页, 再加上多出来的行
	if s.read+relaySearchPage*rooms+s.added+1+relaySearchSlack > relaySearchScan {
		return false
	}
	s.rooms[e.Room] = true
	s.added++
	return true
}

// fresh: 最早的命中还在 30 天内 (过了就该从结果里掉出去)。
func (s *relaySearch) fresh(now time.Time) bool {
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
