package server

import (
	"net/url"
	"testing"
	"time"
)

// HX-AIOA #1867: Hub 部署断了 relay 流, 挂着的 listen 不当次回 503 (命令行会把副本 skip 10 分钟全走 CF), 等重连后照常交出触发。
func TestRelayParkRidesOverReconnect(t *testing.T) {
	k := newRelayKit(t)
	k.get("/v1/aioa/ctx/listen?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5&wait=10")
	time.Sleep(50 * time.Millisecond)
	ws.close(1012)
	ws2 := k.hub.nextConn(t)
	if q, _ := url.ParseQuery(ws2.query); q.Get("cursor") != "5" {
		t.Fatalf("重连应从游标 5 续: %q", ws2.query)
	}
	select {
	case w := <-ch:
		t.Fatalf("重连期间挂着的 listen 不该先回: %d %s", w.Code, w.Body.String())
	default:
	}
	ws2.send(t, trigFrame(7, "1001", "AFTER RECONNECT"))
	w := recv(t, ch)
	if w.Code != 200 || w.Body.String() != "AFTER RECONNECT" || w.Header().Get("X-Ctx-Cursor") != "7" || w.Header().Get(relayHeader) != "hit" {
		t.Fatalf("重连后应照常交出触发: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
}

// 窗口到了上游还没连回来: 照旧 503 relay_down 回落一次, 不说没有触发 (断线期间 Hub 可能有触发)。
func TestRelayParkDeadline503WhileDown(t *testing.T) {
	old := relayRideWait
	relayRideWait = 300 * time.Millisecond
	defer func() { relayRideWait = old }()
	k := newRelayKit(t)
	k.get("/v1/aioa/ctx/listen?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5&wait=1")
	time.Sleep(50 * time.Millisecond)
	k.hub.mu.Lock()
	k.hub.reject = 502
	k.hub.mu.Unlock()
	start := time.Now()
	ws.close(1012)
	w := recv(t, ch)
	if el := time.Since(start); w.Code != 503 || el < 700*time.Millisecond {
		t.Fatalf("挂着的 listen 应到窗口末才 503: %d 用了 %v %s", w.Code, el, w.Body.String())
	}
	// 新请求: 连上过的上游在重连, 等到自己的窗口 (至少 relayRideWait) 再 503
	start = time.Now()
	w = k.get("/v1/aioa/ctx/listen?cursor=5&wait=1")
	if el := time.Since(start); w.Code != 503 || el < 700*time.Millisecond || el > 3*time.Second {
		t.Fatalf("重连中的 listen 应等约 1 秒再 503: %d 用了 %v", w.Code, el)
	}
	start = time.Now()
	w = k.get("/v1/aioa/ctx/board")
	if el := time.Since(start); w.Code != 503 || el < 200*time.Millisecond || el > 2*time.Second {
		t.Fatalf("重连中的普通读应等 relayRideWait 再 503: %d 用了 %v", w.Code, el)
	}
	// Hub 回来后照常答
	k.hub.mu.Lock()
	k.hub.reject = 0
	k.hub.mu.Unlock()
	ws2 := k.hub.nextConn(t)
	ws2.send(t, trigFrame(8, "1001", "BACK"))
	if w := k.get("/v1/aioa/ctx/listen?cursor=5&wait=5"); w.Code != 200 || w.Body.String() != "BACK" {
		t.Fatalf("Hub 回来后应照常交出: %d %q", w.Code, w.Body.String())
	}
}
