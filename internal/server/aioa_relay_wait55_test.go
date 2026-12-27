package server

import (
	"net/url"
	"testing"
	"time"
)

// HX-AIOA #2003: 长轮询不给 wait 挂 55 秒 (同协议 CTX_DEFAULT_WAIT_S), 上限仍 55; 上游断着等重连最多 relayDownWait, 不随 wait 拉长。
func TestRelayWaitDefault55(t *testing.T) {
	for q, want := range map[string]time.Duration{"": 55 * time.Second, "wait=": 55 * time.Second, "wait=25": 25 * time.Second, "wait=0": 0, "wait=-3": 0, "wait=99": 55 * time.Second, "wait=x": 55 * time.Second} {
		v, _ := url.ParseQuery(q)
		if got := relayWait(v); got != want {
			t.Fatalf("relayWait(%q) = %v, 要 %v", q, got, want)
		}
	}
}

// 挂着 55 秒的 listen, 上游断了且连不回来: relayDownWait 到了就 503 relay_down (命令行当次回落), 不等满 wait。
func TestRelayParkDownCappedNotWait(t *testing.T) {
	old, oldRide := relayDownWait, relayRideWait
	relayDownWait, relayRideWait = 300*time.Millisecond, 200*time.Millisecond
	defer func() { relayDownWait, relayRideWait = old, oldRide }()
	k := newRelayKit(t)
	k.get("/v1/aioa/ctx/listen?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5")
	time.Sleep(50 * time.Millisecond)
	k.hub.mu.Lock()
	k.hub.reject = 502
	k.hub.mu.Unlock()
	start := time.Now()
	ws.close(1012)
	w := recv(t, ch)
	if el := time.Since(start); w.Code != 503 || el < 250*time.Millisecond || el > 3*time.Second {
		t.Fatalf("断着的上游应在 relayDownWait 后 503, 不等 55 秒: %d 用了 %v %s", w.Code, el, w.Body.String())
	}
	// 新请求进来时上游还在重连: 也只等 relayDownWait (wait 55 时不再跟着等 55 秒)
	start = time.Now()
	w = k.get("/v1/aioa/ctx/listen?cursor=5")
	if el := time.Since(start); w.Code != 503 || el < 250*time.Millisecond || el > 3*time.Second {
		t.Fatalf("重连中的新 listen 应约 relayDownWait 后 503: %d 用了 %v", w.Code, el)
	}
}

// 断了很快连回来 (Hub 部署): relayDownWait 之内连上, 照常交出触发, 不回 503。
func TestRelayParkDownRidesShortReconnect(t *testing.T) {
	old := relayDownWait
	relayDownWait = 2 * time.Second
	defer func() { relayDownWait = old }()
	k := newRelayKit(t)
	k.get("/v1/aioa/ctx/listen?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	ch := k.goGet("/v1/aioa/ctx/listen?cursor=5")
	time.Sleep(50 * time.Millisecond)
	ws.close(1012)
	ws2 := k.hub.nextConn(t)
	time.Sleep(50 * time.Millisecond)
	ws2.send(t, trigFrame(7, "1001", "AFTER RECONNECT"))
	if w := recv(t, ch); w.Code != 200 || w.Body.String() != "AFTER RECONNECT" {
		t.Fatalf("断线窗口内连回应照常交出: %d %q", w.Code, w.Body.String())
	}
}

func TestRelayUpWaitCapped(t *testing.T) {
	u := &relayUp{wasUp: true}
	if got := u.upWait(time.Now().Add(55 * time.Second)); got > relayDownWait+time.Second || got < relayDownWait-time.Second {
		t.Fatalf("wait 55 时等重连应封顶 relayDownWait: %v", got)
	}
	if got := u.upWait(time.Now().Add(time.Second)); got != relayRideWait {
		t.Fatalf("窗口短时至少 relayRideWait: %v", got)
	}
	if got := (&relayUp{}).upWait(time.Now().Add(55 * time.Second)); got != relayConnectWait {
		t.Fatalf("没连上过的照旧 relayConnectWait: %v", got)
	}
}
