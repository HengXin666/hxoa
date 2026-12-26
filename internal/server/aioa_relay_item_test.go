package server

import "testing"

// HX-AIOA #1744: 回合结果, 引用链, 合并转发第一次去 Hub 取, 回应头给群才存, 之后命中; 各按自己的来源作废。
func TestRelayItemsCacheAndInvalidate(t *testing.T) {
	k := newRelayKit(t)
	k.hub.mu.Lock()
	k.hub.topicRoom = "1001"
	k.hub.mu.Unlock()
	const turn, thread, bundle = "/v1/aioa/ctx/turn/50", "/v1/aioa/ctx/thread/60?format=json", "/v1/aioa/ctx/bundle/70"
	ch := k.goGet(turn)
	ws := k.hub.nextConn(t)
	if w := recv(t, ch); w.Code != 200 || w.Header().Get(relayHeader) != "miss" || w.Header().Get("X-Ctx-Room") != "1001" {
		t.Fatalf("第一次应 miss 原样转 Hub: %d %v", w.Code, w.Header())
	}
	for _, p := range []string{thread, bundle} {
		if w := k.get(p); w.Header().Get(relayHeader) != "miss" {
			t.Fatalf("%s 第一次应 miss", p)
		}
	}
	base := k.hub.getCount()
	for _, p := range []string{turn, thread, bundle} {
		if w := k.get(p); w.Header().Get(relayHeader) != "hit" || w.Header().Get("X-Ctx-Room") != "1001" {
			t.Fatalf("%s 第二次应命中并带回群头: %v", p, w.Header())
		}
	}
	if k.hub.getCount() != base {
		t.Fatal("命中时不该打 Hub")
	}
	cached := func(p string) bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		_, ok := u.cache[p[len("/v1/aioa"):]+map[bool]string{true: "", false: "?"}[contains(p, "?")]]
		return ok
	}
	gone := func(what, p string) {
		t.Helper()
		waitFor(t, what+" 作废 "+p, func() bool { return !cached(p) })
	}
	keep := func(what string, ps ...string) {
		t.Helper()
		for _, p := range ps {
			if !cached(p) {
				t.Fatalf("%s 不该作废 %s", what, p)
			}
		}
	}
	refill := func(ps ...string) {
		t.Helper()
		for _, p := range ps {
			k.get(p)
			if !cached(p) {
				t.Fatalf("%s 应重新存上", p)
			}
		}
	}
	// 群里新消息: 只作废引用链
	ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 9, "head": 9, "events": []any{map[string]any{"cursor": 9, "room": "1001", "text": "hi"}}})
	gone("新消息", thread)
	keep("新消息", turn, bundle)
	refill(thread)
	if k.hub.whyOf("/api/v1/ctx/thread/60?format=json") != "miss_dirty_msg" {
		t.Fatal("新消息作废后重取应带 miss_dirty_msg")
	}
	// 回复: 只作废它回复的那条的回合结果与引用链
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "turn", "room": "1001", "seq": 50, "ts": 1})
	gone("dirty turn 50", turn)
	keep("dirty turn 50", thread, bundle)
	refill(turn)
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "turn", "room": "1001", "seq": 60, "ts": 1})
	gone("dirty turn 60", thread)
	keep("dirty turn 60", turn, bundle)
	refill(thread)
	// 操作状态: 只作废那个群的回合结果
	ws.send(t, map[string]any{"t": "ctx_op", "event": map[string]any{"room": "2002", "seq": 1}})
	ws.send(t, map[string]any{"t": "ctx_op", "event": map[string]any{"room": "1001", "seq": 50}})
	gone("ctx_op 1001", turn)
	keep("ctx_op", thread, bundle)
	refill(turn)
	// 别的群改正文: 只作废合并转发 (原消息可在别的群)
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "room", "room": "2002", "seq": 7, "ts": 1})
	gone("别的群 room", bundle)
	keep("别的群 room", turn, thread)
	refill(bundle)
	// 本群改正文 (精确与整群都算): 三者都作废
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "room", "room": "1001", "seq": 99, "topic": 3, "ts": 1})
	for _, p := range []string{turn, thread, bundle} {
		gone("本群议题里改正文", p)
	}
	refill(turn, thread, bundle)
	// 看不到的群消息: 引用链的前后窗口要重算
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "row", "room": "1001", "ts": 1})
	gone("row", thread)
	keep("row", turn, bundle)
	refill(thread)
	for _, what := range []string{"tasks", "me", "scope"} {
		ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": what, "ts": 1})
		for _, p := range []string{turn, thread, bundle} {
			gone(what, p)
		}
		refill(turn, thread, bundle)
	}
}

// 回应没带群头 (有任务群, 或旧 Hub): 不存, 每次回 Hub, 原因 miss_scoped。
func TestRelayItemsWithoutRoomNotCached(t *testing.T) {
	k := newRelayKit(t)
	const p = "/v1/aioa/ctx/turn/50"
	ch := k.goGet(p)
	k.hub.nextConn(t)
	recv(t, ch)
	if w := k.get(p); w.Header().Get(relayHeader) != "miss" || k.hub.whyOf("/api/v1/ctx/turn/50?") != "miss_scoped" {
		t.Fatalf("没群头不存, 再读照问 Hub: %v why=%s", w.Header(), k.hub.whyOf("/api/v1/ctx/turn/50?"))
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
