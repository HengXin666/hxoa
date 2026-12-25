package server

import (
	"encoding/json"
	"sort"
	"strings"
)

// rev, 永久 ns 与按段匹配 (HX-AIOA #1441)。

const pstoreSegSep = "\x1f"

// fillRevs 给没有 rev 的旧记录按 at 升序补发, 并把 last 推到最大 rev。
func (n *pstoreNS) fillRevs() bool {
	var miss []PRecord
	for _, r := range n.recs {
		if r.Rev > n.last {
			n.last = r.Rev
		}
		if r.Rev <= 0 {
			miss = append(miss, r)
		}
	}
	sort.Slice(miss, func(i, j int) bool {
		if miss[i].At != miss[j].At {
			return miss[i].At < miss[j].At
		}
		return miss[i].Key < miss[j].Key
	})
	for _, r := range miss {
		r.Rev = max(r.At, n.last+1)
		n.last = r.Rev
		n.recs[r.Key] = r
	}
	return len(miss) > 0
}

// issueRevs 按批内顺序发 rev: 不带的取 max(现在毫秒, last+1), 带的原样并推高 last。
func (n *pstoreNS) issueRevs(recs []PRecord, nowMs int64) []int64 {
	revs := make([]int64, len(recs))
	for i := range recs {
		if recs[i].Rev > 0 {
			n.last = max(n.last, recs[i].Rev)
		} else {
			recs[i].Rev = max(nowMs, n.last+1)
			n.last = recs[i].Rev
		}
		revs[i] = recs[i].Rev
	}
	return revs
}

// fits 判断这批写进去后是否仍在条数与字节上限内 (永久 ns 用)。
func (n *pstoreNS) fits(recs []PRecord) bool {
	count, bytes := len(n.recs), n.bytes
	seen := map[string]int{} // 批内已写的键 -> 其 value 长度
	for _, r := range recs {
		old, inBatch := seen[r.Key]
		if !inBatch {
			if o, ok := n.recs[r.Key]; ok {
				old, inBatch = len(o.Value), true
			}
		}
		if inBatch {
			bytes -= old
		} else {
			count++
		}
		bytes += len(r.Value)
		seen[r.Key] = len(r.Value)
	}
	return count <= pstoreMaxRecs && bytes <= pstoreMaxBytes
}

// segMatch: 模式按 \x1f 分段逐段比, 空段通配, 段数少于键时只比前几段。
func segMatch(key, pat string) bool {
	if pat == "" {
		return true
	}
	ks, ps := strings.Split(key, pstoreSegSep), strings.Split(pat, pstoreSegSep)
	if len(ps) > len(ks) {
		return false
	}
	for i, p := range ps {
		if p != "" && p != ks[i] {
			return false
		}
	}
	return true
}

// byRev 回 rev > since 且匹配 seg 的记录, rev 升序 (同 rev 按 key), 最多 limit 条。
func (n *pstoreNS) byRev(since int64, seg, prefix string, limit int) ([]PRecord, bool) {
	all := []PRecord{}
	for _, r := range n.recs {
		if r.Rev > since && segMatch(r.Key, seg) && strings.HasPrefix(r.Key, prefix) {
			all = append(all, r)
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Rev != all[j].Rev {
			return all[i].Rev < all[j].Rev
		}
		return all[i].Key < all[j].Key
	})
	if len(all) > limit {
		return all[:limit], true
	}
	return all, false
}

// normValue 把缺省 value 记为 null, 与 set 一致, 上限按它算。
func normValue(recs []PRecord) {
	for i := range recs {
		if len(recs[i].Value) == 0 {
			recs[i].Value = json.RawMessage("null")
		}
	}
}
