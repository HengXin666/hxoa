package server

import (
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 读副本回落诊断 (HX-AIOA #1794): 每次去 Hub 取数在 hxoad 日志里记一行, 查 miss_new / miss_boot 从哪来。
// 只记令牌哈希前 8 位, 路径, 参数形状 (搜索词只记长度), 原因, 副本年龄, 条目数, 以及别的令牌副本里有没有同一把键 (可共用的上限);
// 不记令牌, 不记正文。副本建起与丢掉也各记一行 (上一份为什么没了)。

// relayDiagLog 可在测试里换掉
var relayDiagLog = log.Printf

// relayKeyShape: 参数按名排序; room / topic / task / format / limit / max_chars / before / after / anchor 记值, q 只记长度, 其余只记名。
func relayKeyShape(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k)
		v := q.Get(k)
		switch k {
		case "room", "topic", "task", "format", "limit", "max_chars", "before", "after", "anchor", "around", "relay_model":
			if len(v) > 24 {
				v = v[:24]
			}
			b.WriteString("=" + v)
		case "q":
			b.WriteString("=#" + strconv.Itoa(len([]rune(v))))
		}
	}
	return b.String()
}

// relayShared: 别的令牌副本里同一把键有几份 (新鲜的); 只用来估能共用多少, 不读内容。
func (a *aioaRelay) relayShared(self *relayUp, key string, now time.Time) (n, total int) {
	a.mu.Lock()
	ups := make([]*relayUp, 0, len(a.ups))
	for _, u := range a.ups {
		if u != self {
			ups = append(ups, u)
		}
	}
	a.mu.Unlock()
	for _, u := range ups {
		u.mu.Lock()
		if c, ok := u.cache[key]; ok && now.Sub(c.at) <= relayCacheAge {
			n++
		}
		u.mu.Unlock()
	}
	return n, len(ups) + 1
}

// relayDiagMiss 记一次回落取数。
func (s *Server) relayDiagMiss(u *relayUp, key string, sub string, q url.Values, why string, now time.Time, entryAge time.Duration) {
	u.mu.Lock()
	tok, born, n, g := u.key[:8], u.born, len(u.cache), len(u.gone)
	u.mu.Unlock()
	shared, ups := s.aioa.relayShared(u, key, now)
	age := "-"
	if entryAge > 0 {
		age = entryAge.Round(time.Second).String()
	}
	relayDiagLog("aioa relay miss tok=%s sub=%s q=%s why=%s up=%s entry=%s cache=%d gone=%d same_key_other_ups=%d ups=%d",
		tok, sub, relayKeyShape(q), why, now.Sub(born).Round(time.Second), age, n, g, shared, ups)
}

// relayDiagUp 记副本建起; prev 是这把令牌上一份副本为什么没了 (这次 hxoad 进程里), 没有记 none。
func (a *aioaRelay) relayDiagUp(key string, now time.Time) {
	a.mu.Lock()
	prev, at := "none", time.Time{}
	if d, ok := a.died[key]; ok {
		prev, at = d.why, d.at
	}
	n := len(a.ups)
	a.mu.Unlock()
	ago := "-"
	if !at.IsZero() {
		ago = now.Sub(at).Round(time.Second).String()
	}
	relayDiagLog("aioa relay up tok=%s prev=%s ago=%s ups=%d", key[:8], prev, ago, n)
}

type relayDied struct {
	why string
	at  time.Time
}

// relayDiagDrop 记副本丢掉 (auth / idle / hub), 留给下一份副本建起时说上一份为什么没了。
func (a *aioaRelay) relayDiagDropLocked(key, why string, now time.Time) {
	if a.died == nil {
		a.died = map[string]relayDied{}
	}
	if len(a.died) >= relayGoneCap {
		for k := range a.died {
			delete(a.died, k)
			break
		}
	}
	a.died[key] = relayDied{why, now}
	relayDiagLog("aioa relay drop tok=%s why=%s", key[:8], why)
}
