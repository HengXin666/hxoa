package server

import (
	"encoding/json"
	"os"
)

// relayDirtyExact: ctx_relay_dirty 的精确失效字段 (HX-AIOA #1680): room 带 seq (正文改了的那条) 与 topic (它所在的议题), topics 带 topic。
type relayDirtyExact struct {
	Seq   int64 `json:"seq"`
	Topic int64 `json:"topic"`
}

// relayPrecise: HXOAD_RELAY_PRECISE=0 回到整群作废。
var relayPrecise = os.Getenv("HXOAD_RELAY_PRECISE") != "0"

// relayExact 单独解析精确字段, 解析不了 (别的帧同名键换了类型) 当没带, 照整群作废。
func relayExact(data []byte) (relayDirtyExact, bool) {
	var x relayDirtyExact
	if !relayPrecise || json.Unmarshal(data, &x) != nil {
		return x, false
	}
	return x, x.Seq > 0 || x.Topic > 0
}

// dropExactLocked 按精确字段只作废装着它的缓存, 处理了返回 true; 不认的组合返回 false 照整群作废。
// room+seq: 议题里的消息只作废那个议题的页; 群流里的作废那个群的群尾巴, 议题卡 (seq 等于议题 id) 的页, 扫过这个群的搜索。
// topics+topic: 只作废那个群的议题列表与这个议题的页。
func (u *relayUp) dropExactLocked(what, room string, x relayDirtyExact) bool {
	in := func(c *relayCached) bool { return room == "" || c.room == room }
	switch {
	case what == "room" && x.Seq > 0 && x.Topic > 0:
		// 议题范围令牌的群尾巴页 (HX-AIOA #1794 第四片) 装着这个议题的消息: 窗口里有这条 (或引用它) 才作废
		u.dropLocked(relayGoneDirty+"_"+what, func(_ string, c *relayCached) bool {
			// 议题页有页模型时同样只在窗口里有这条 (或非快照页里引用它) 才作废 (HX-AIOA #1794)
			if c.topic == x.Topic {
				return c.model == nil || c.model.touches(x.Seq)
			}
			return relayItemHit(c, room) || (c.model != nil && c.model.hasTopic(x.Topic) && in(c) && c.model.touches(x.Seq))
		})
	case what == "room" && x.Seq > 0:
		u.dropLocked(relayGoneDirty+"_"+what, func(p string, c *relayCached) bool {
			switch {
			case c.search != nil:
				return c.search.lanes == nil || c.search.lanes[room] != nil
			case c.topic > 0:
				return c.topic == x.Seq
			case c.item != "":
				return relayItemHit(c, room)
			case c.model != nil:
				// 群尾巴页模型 (HX-AIOA #1794 第三片): 改的那条不在窗口里 (常见: 议题卡留在原位, 早已翻出最新一页) 不作废
				return p == "/ctx/messages" && in(c) && c.model.touches(x.Seq)
			}
			return p == "/ctx/messages" && in(c)
		})
	case what == "topics" && x.Topic > 0:
		u.dropLocked(relayGoneDirty+"_"+what, func(p string, c *relayCached) bool {
			return (p == "/ctx/topics" && in(c)) || c.topic == x.Topic
		})
	default:
		return false
	}
	return true
}
