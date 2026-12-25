package server

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

// 一轮巡检 = listen 一次 + board + topics?room=1001; 第一轮预热 miss, 第二轮同样的请求一个 GET 都不打 Hub。
func TestRelayPatrolRoundZeroHubGets(t *testing.T) {
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5&wait=10")
	ws := k.hub.nextConn(t)
	q, _ := url.ParseQuery(ws.query)
	if q.Get("relay") != "1" || q.Get("cursor") != "5" || ws.auth != "Bearer "+relayTestTok {
		t.Fatalf("relay 流连接不对: query=%q auth=%q", ws.query, ws.auth)
	}
	ws.send(t, trigFrame(7, "1001", "TRIGGER FULL TEXT"))
	w := recv(t, ch)
	if w.Code != 200 || w.Body.String() != "TRIGGER FULL TEXT" || w.Header().Get("X-Ctx-Cursor") != "7" ||
		w.Header().Get("X-Ctx-Room") != "1001" || w.Header().Get("X-Ctx-Gap") != "" || w.Header().Get(relayHeader) != "hit" {
		t.Fatalf("listen 回应不对: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("listen 头不对: %v", w.Header())
	}
	for _, p := range []string{"/v1/aioa/ctx/board", "/v1/aioa/ctx/topics?room=1001"} {
		if w := k.get(p); w.Code != 200 || w.Header().Get(relayHeader) != "miss" {
			t.Fatalf("%s 第一次应 miss: %d %v", p, w.Code, w.Header())
		}
	}
	warm := k.hub.getCount()
	if warm != 2 {
		t.Fatalf("预热轮应打 Hub 2 次, 实际 %d", warm)
	}

	// 第二轮
	w = k.get("/v1/aioa/ctx/listen?cursor=5&wait=10")
	if w.Code != 200 || w.Body.String() != "TRIGGER FULL TEXT" || w.Header().Get("X-Ctx-Cursor") != "7" || w.Header().Get(relayHeader) != "hit" {
		t.Fatalf("第二轮 listen 不对: %d %q", w.Code, w.Body.String())
	}
	for _, p := range []string{"/v1/aioa/ctx/board", "/v1/aioa/ctx/topics?room=1001"} {
		w := k.get(p)
		var body map[string]any
		json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != 200 || w.Header().Get(relayHeader) != "hit" || body["n"] != float64(1) {
			t.Fatalf("%s 第二次应命中: %d %v %s", p, w.Code, w.Header(), w.Body.String())
		}
	}
	if n := k.hub.getCount(); n != warm {
		t.Fatalf("第二轮打了 Hub %d 次, 应为 0", n-warm)
	}

	// JSON 格式回原包; 之后没有触发就挂起, 超时回 idle
	w = k.get("/v1/aioa/ctx/listen?cursor=5&format=json")
	var pk map[string]any
	if json.Unmarshal(w.Body.Bytes(), &pk); w.Code != 200 || pk["cursor"] != float64(7) {
		t.Fatalf("json listen 不对: %d %s", w.Code, w.Body.String())
	}
	w = k.get("/v1/aioa/ctx/listen?cursor=7&wait=0&format=json")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"idle":true,"cursor":7}` {
		t.Fatalf("idle json 不对: %d %s", w.Code, w.Body.String())
	}
	w = k.get("/v1/aioa/ctx/listen?cursor=7&wait=0")
	if w.Code != 204 || w.Header().Get("X-Ctx-Cursor") != "7" {
		t.Fatalf("idle 文本不对: %d %v", w.Code, w.Header())
	}
	// 挂起中的 listen 触发一到即醒, 带 gap 头
	ch = k.goGet("/v1/aioa/ctx/listen?cursor=7&wait=10")
	time.Sleep(50 * time.Millisecond)
	f := trigFrame(9, "2002", "SECOND")
	f["packet"].(map[string]any)["gap"] = true
	ws.send(t, f)
	w = recv(t, ch)
	if w.Code != 200 || w.Body.String() != "SECOND" || w.Header().Get("X-Ctx-Gap") != "1" || w.Header().Get("X-Ctx-Room") != "2002" {
		t.Fatalf("挂起的 listen 没被叫醒: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if k.hub.getCount() != warm {
		t.Fatal("listen 不该打 Hub 的 GET")
	}
}

func TestRelayInvalidation(t *testing.T) {
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=10")
	ws := k.hub.nextConn(t)
	ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 6, "head": 6, "events": []any{map[string]any{"cursor": 6, "room": "3003", "text": "hi"}}})
	w := recv(t, ch)
	var batch struct {
		Events []map[string]any `json:"events"`
		Cursor int64            `json:"cursor"`
		Head   int64            `json:"head"`
	}
	if json.Unmarshal(w.Body.Bytes(), &batch); w.Code != 200 || len(batch.Events) != 1 || batch.Cursor != 6 || batch.Head != 6 {
		t.Fatalf("stream 批不对: %d %s", w.Code, w.Body.String())
	}
	paths := []string{"/v1/aioa/ctx/board", "/v1/aioa/ctx/topics?room=1001", "/v1/aioa/ctx/topics?room=2002", "/v1/aioa/ctx/messages?room=1001", "/v1/aioa/ctx/bridges"}
	for _, p := range paths {
		k.get(p)
	}
	base := k.hub.getCount()
	hits := func(want map[string]string) {
		t.Helper()
		for _, p := range paths {
			exp := want[p]
			if exp == "" {
				exp = "hit"
			}
			if got := k.get(p).Header().Get(relayHeader); got != exp {
				t.Fatalf("%s 应 %s, 实际 %s", p, exp, got)
			}
		}
	}
	gone := func(p string) func() bool {
		return func() bool {
			u := k.up()
			u.mu.Lock()
			defer u.mu.Unlock()
			_, ok := u.cache[strings.TrimPrefix(p, "/v1/aioa")]
			if !strings.Contains(p, "?") {
				_, ok = u.cache[strings.TrimPrefix(p, "/v1/aioa")+"?"]
			}
			return !ok
		}
	}
	hits(nil)
	if k.hub.getCount() != base {
		t.Fatal("全命中时不该打 Hub")
	}

	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "pdata", "ts": 1})
	waitFor(t, "pdata 作废看板", gone("/v1/aioa/ctx/board"))
	hits(map[string]string{"/v1/aioa/ctx/board": "miss"})
	if n := k.hub.getCount() - base; n != 1 {
		t.Fatalf("pdata 后应只重取 1 次, 实际 %d", n)
	}

	base = k.hub.getCount()
	ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 8, "head": 8, "events": []any{map[string]any{"cursor": 8, "room": "1001", "text": "new"}}})
	waitFor(t, "群 1001 新消息作废议题", gone("/v1/aioa/ctx/topics?room=1001"))
	hits(map[string]string{"/v1/aioa/ctx/topics?room=1001": "miss", "/v1/aioa/ctx/messages?room=1001": "miss"})
	if n := k.hub.getCount() - base; n != 2 {
		t.Fatalf("群消息后应重取议题与消息各 1 次, 实际 %d", n)
	}

	base = k.hub.getCount()
	ws.send(t, map[string]any{"t": "ctx_op", "event": map[string]any{"kind": "op_state"}})
	waitFor(t, "ctx_op 作废 bridges", gone("/v1/aioa/ctx/bridges"))
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "topics", "room": "2002", "ts": 2})
	waitFor(t, "dirty topics 作废 2002", gone("/v1/aioa/ctx/topics?room=2002"))
	hits(map[string]string{"/v1/aioa/ctx/bridges": "miss", "/v1/aioa/ctx/topics?room=2002": "miss"})
	if n := k.hub.getCount() - base; n != 2 {
		t.Fatalf("op 与 dirty topics 后应各重取 1 次, 实际 %d", n)
	}

	// stream 从副本续读
	w = k.get("/v1/aioa/ctx/stream?cursor=6&wait=0")
	if json.Unmarshal(w.Body.Bytes(), &batch); len(batch.Events) != 1 || batch.Cursor != 8 {
		t.Fatalf("stream 续读不对: %s", w.Body.String())
	}
}

func TestRelayFallbackCodes(t *testing.T) {
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5&wait=0")
	k.hub.nextConn(t)
	recv(t, ch)
	cases := map[string]int{
		"/v1/aioa/ctx/listen?cursor=3":                    409,
		"/v1/aioa/ctx/listen?cursor=9&max_chars=500":      409,
		"/v1/aioa/ctx/stream?cursor=3":                    409,
		"/v1/aioa/ctx/stream?cursor=9&room=1001":          409,
		"/v1/aioa/ctx/file?seq=1":                         404,
		"/v1/aioa/ctx/stream?cursor=9&topic=abc":          409,
		"/v1/aioa/ctx/listen?cursor=5&max_chars=0&wait=0": 204,
	}
	for p, want := range cases {
		if w := k.get(p); w.Code != want {
			t.Fatalf("%s 应 %d, 实际 %d %s", p, want, w.Code, w.Body.String())
		}
	}
	for _, tok := range []string{"", "ovt_xxx", "hxc_"} {
		if w := k.getTok("/v1/aioa/ctx/board", tok); w.Code != 401 {
			t.Fatalf("令牌 %q 应 401, 实际 %d", tok, w.Code)
		}
	}
	if k.hub.getCount() != 0 {
		t.Fatal("回落的请求不该打 Hub")
	}
}

func TestRelayHubUnreachable503(t *testing.T) {
	s, _ := remoteServer(t)
	if _, err := s.Store.SetPush(PushConfig{URL: "http://127.0.0.1:1/api/v1/hxoa/c1/push", Secret: "0123456789abcdef-push"}); err != nil {
		t.Fatal(err)
	}
	k := &relayKit{s: s, h: s.AgentHandler()}
	t.Cleanup(func() {
		if u := k.up(); u != nil {
			s.aioa.drop(u, false)
		}
	})
	start := time.Now()
	w := k.get("/v1/aioa/ctx/listen?cursor=5")
	if el := time.Since(start); w.Code != 503 || el > relayConnectWait+time.Second {
		t.Fatalf("Hub 不通应 ~4 秒内 503: %d 用了 %v", w.Code, el)
	}
	if w := k.get("/v1/aioa/ctx/board"); w.Code != 503 {
		t.Fatalf("board 应 503, 实际 %d", w.Code)
	}
}

func TestRelayRevoked4401DropsState(t *testing.T) {
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5&wait=10")
	ws := k.hub.nextConn(t)
	ws.send(t, trigFrame(7, "1001", "T"))
	recv(t, ch)
	k.get("/v1/aioa/ctx/board")
	u := k.up()
	k.hub.mu.Lock()
	k.hub.reject = 401
	k.hub.mu.Unlock()
	ws.close(relayRevoked)
	waitFor(t, "4401 后副本丢掉", func() bool { return k.up() == nil })
	u.mu.Lock()
	if len(u.trigs) != 0 || len(u.cache) != 0 || u.state != linkDead || !u.authFail {
		t.Fatalf("4401 后状态没清: trigs=%d cache=%d state=%d", len(u.trigs), len(u.cache), u.state)
	}
	u.mu.Unlock()
	for _, p := range []string{"/v1/aioa/ctx/listen?cursor=5&wait=0", "/v1/aioa/ctx/board"} {
		if w := k.get(p); w.Code != 401 {
			t.Fatalf("%s 吊销后应 401, 实际 %d %s", p, w.Code, w.Body.String())
		}
	}
	if k.up() != nil {
		t.Fatal("握手 401 后不该留副本")
	}
}

func TestRelayReconnectResumesCursor(t *testing.T) {
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=10")
	ws := k.hub.nextConn(t)
	ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 12, "head": 12, "events": []any{map[string]any{"cursor": 11, "room": "1001"}}})
	recv(t, ch)
	k.get("/v1/aioa/ctx/board")
	ws.close(1001)
	ws2 := k.hub.nextConn(t)
	if q, _ := url.ParseQuery(ws2.query); q.Get("cursor") != "12" {
		t.Fatalf("重连应从见过的最大游标续: %q", ws2.query)
	}
	waitFor(t, "重连后上游可用", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.state == linkUp })
	if w := k.get("/v1/aioa/ctx/board"); w.Header().Get(relayHeader) != "miss" {
		t.Fatal("重连后缓存应作废 (断线期间的 dirty 不补)")
	}
	// 心跳: 客户端帧全带掩码
	k.hub.mu.Lock()
	defer k.hub.mu.Unlock()
	if k.hub.unmasked != 0 {
		t.Fatal("客户端帧必须带掩码")
	}
}

func TestRelayIdleDrop(t *testing.T) {
	old := relayIdle
	relayIdle = 200 * time.Millisecond
	defer func() { relayIdle = old }()
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5&wait=0")
	k.hub.nextConn(t)
	recv(t, ch)
	waitFor(t, "闲置后丢掉上游", func() bool { return k.up() == nil })
}

func TestRelayHeartbeatKeepsLink(t *testing.T) {
	k := newRelayKit(t)
	k.hub.heartbeatS = 1
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5&wait=0")
	k.hub.nextConn(t)
	recv(t, ch)
	time.Sleep(2500 * time.Millisecond)
	k.hub.mu.Lock()
	pings := k.hub.pings
	k.hub.mu.Unlock()
	if pings < 2 {
		t.Fatalf("心跳应每秒发 PING_TEXT, 只收到 %d", pings)
	}
	select {
	case <-k.hub.conns:
		t.Fatal("有 PONG_TEXT 回应时不该重连")
	default:
	}
	if w := k.get("/v1/aioa/ctx/listen?cursor=5&wait=0"); w.Code != 204 {
		t.Fatalf("心跳期间上游应可用: %d", w.Code)
	}
}
