package server

import (
	"regexp"
	"time"
)

// 读副本按 seq 读的单条 (HX-AIOA #1744): 回合结果, 引用链, 合并转发; 回应头 X-Ctx-Room 给群才存, 作废规则见 onFrame 与 dropExactLocked。
const (
	relayTurn   = "turn"
	relayThread = "thread"
	relayBundle = "bundle"
)

var relayItemPath = regexp.MustCompile(`^/ctx/(turn|thread|bundle)/([0-9]+)$`)

// relayItemHit: 这条单条缓存在不在 room 群 (合并转发的原消息可在别的群, 都算)。
func relayItemHit(c *relayCached, room string) bool {
	return c.item == relayBundle || (c.item != "" && (room == "" || c.room == room))
}

// capLocked 存新条目前: 满了先清过期的, 还满整份清 (被清的下次读按 miss_expired 记)。
func (u *relayUp) capLocked(now time.Time) {
	if len(u.cache) < relayCacheCap {
		return
	}
	for k, c := range u.cache {
		if now.Sub(c.at) > relayCacheAge {
			delete(u.cache, k)
			u.goneLocked(k, relayGoneExpired)
		}
	}
	if len(u.cache) < relayCacheCap {
		return
	}
	for k := range u.cache {
		delete(u.cache, k)
		u.goneLocked(k, relayGoneExpired)
	}
}
