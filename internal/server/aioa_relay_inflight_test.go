package server

import "testing"

// HX-AIOA #1794: 去 Hub 取数期间来的帧, 只有命中这条键的才让结果不存 (原来任何帧都让结果白取, 下次还 miss)。
func TestRelayInflightOnlyMatchingDropBlocksStore(t *testing.T) {
	k := newRelayKit(t)
	k.hub.topicRoom = "1001"
	const topic = "/v1/aioa/ctx/topics/100"
	ch := k.goGet("/v1/aioa/ctx/board")
	ws := k.hub.nextConn(t)
	recv(t, ch)

	k.hub.mu.Lock()
	k.hub.held, k.hub.hold = make(chan struct{}, 1), make(chan struct{})
	k.hub.mu.Unlock()
	ch = k.goGet(topic)
	<-k.hub.held
	// 别的议题与别的群的消息, 桥接状态: 不该挡住议题 100 的结果
	ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 9, "head": 9, "events": []any{map[string]any{"cursor": 9, "room": "1002", "text": "x"}, map[string]any{"cursor": 9, "room": "1001", "topicId": 200, "text": "y"}}})
	ws.send(t, map[string]any{"t": "ctx_op", "event": map[string]any{"room": "1001"}})
	waitFor(t, "帧到", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead == 9 && u.dropSeq >= 2 })
	k.hub.mu.Lock()
	k.hub.held = nil
	k.hub.mu.Unlock()
	close(k.hub.hold)
	if w := recv(t, ch); w.Header().Get(relayHeader) != "miss" {
		t.Fatal("第一次应 miss")
	}
	if w := k.get(topic); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("在途期间来的无关帧不该让结果不存")
	}

	// 命中这条的帧: 结果不存, 下次带 miss_lost
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "topics", "room": "1001", "topic": 100, "ts": 1})
	waitFor(t, "作废", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); _, ok := u.cache["/ctx/topics/100?"]; return !ok })
	k.hub.mu.Lock()
	k.hub.held, k.hub.hold = make(chan struct{}, 1), make(chan struct{})
	k.hub.mu.Unlock()
	ch = k.goGet(topic)
	<-k.hub.held
	ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 10, "head": 10, "events": []any{map[string]any{"cursor": 10, "room": "1001", "topicId": 100, "text": "z"}}})
	waitFor(t, "帧到", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead == 10 })
	k.hub.mu.Lock()
	k.hub.held = nil
	k.hub.mu.Unlock()
	close(k.hub.hold)
	recv(t, ch)
	if why := k.hub.whyOf("/api/v1/ctx/topics/100?"); why != "miss_dirty_topics" {
		t.Fatalf("精确 topics 作废后重取应带 miss_dirty_topics, 实际 %q", why)
	}
	if w := k.get(topic); w.Header().Get(relayHeader) != "miss" || k.hub.whyOf("/api/v1/ctx/topics/100?") != "miss_lost" {
		t.Fatalf("在途期间这个议题来了新消息, 结果不该存, 下次带 miss_lost: %v %q", w.Header(), k.hub.whyOf("/api/v1/ctx/topics/100?"))
	}
	if u := k.up(); u.inflight != 0 || u.drops != nil {
		t.Fatalf("取完应清空在途记录: %d %d", u.inflight, len(u.drops))
	}
}

// HX-AIOA #1794: Hub 回的不是 200 不存, 下次带 miss_err; 副本刚建时第一次读带 miss_boot, 过了窗口带 miss_new。
func TestRelayMissReasonsErrBootNew(t *testing.T) {
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/topics?room=1001")
	k.hub.nextConn(t)
	recv(t, ch)
	if why := k.hub.whyOf("/api/v1/ctx/topics?room=1001"); why != "miss_boot" {
		t.Fatalf("副本刚建的第一次读应带 miss_boot, 实际 %q", why)
	}
	k.hub.mu.Lock()
	k.hub.status = 404
	k.hub.mu.Unlock()
	k.get("/v1/aioa/ctx/topics/7")
	k.hub.mu.Lock()
	k.hub.status = 0
	k.hub.mu.Unlock()
	k.get("/v1/aioa/ctx/topics/7")
	if why := k.hub.whyOf("/api/v1/ctx/topics/7?"); why != "miss_err" {
		t.Fatalf("上次不是 200 应带 miss_err, 实际 %q", why)
	}
	u := k.up()
	u.mu.Lock()
	u.born = u.born.Add(-relayBootWindow)
	u.mu.Unlock()
	k.get("/v1/aioa/ctx/bridges")
	if why := k.hub.whyOf("/api/v1/ctx/bridges?"); why != "miss_new" {
		t.Fatalf("过了窗口第一次读应带 miss_new, 实际 %q", why)
	}
}
