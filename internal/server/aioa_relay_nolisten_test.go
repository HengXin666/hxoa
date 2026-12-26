package server

import (
	"strings"
	"testing"
)

// HX-AIOA #1730: 拨号带 ro=1; hello 说 listen: false 时 listen 回带副本头的 404 relay_not_found (CLI 当次回落 Hub), 读接口照样走副本。
func TestRelayNoListenReadsOnly(t *testing.T) {
	k := newRelayKit(t)
	k.hub.noListen = true
	ch := k.goGet("/v1/aioa/ctx/board")
	ws := k.hub.nextConn(t)
	if !strings.Contains(ws.query, "relay=1&ro=1") {
		t.Fatalf("拨号应带 ro=1: %s", ws.query)
	}
	if w := recv(t, ch); w.Code != 200 || w.Header().Get(relayHeader) != "miss" {
		t.Fatalf("读接口应照样去 Hub 取: %d %v", w.Code, w.Header())
	}
	if w := k.get("/v1/aioa/ctx/board"); w.Header().Get(relayHeader) != "hit" {
		t.Fatalf("第二次应命中: %v", w.Header())
	}
	w := k.get("/v1/aioa/ctx/listen?wait=0")
	if w.Code != 404 || w.Header().Get(relayHeader) == "" || !strings.Contains(w.Body.String(), relayCodeNoPath) {
		t.Fatalf("没有 listen 应 404 relay_not_found 带副本头: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	ws.send(t, trigFrame(7, "1001", "不该收到"))
	if w := k.get("/v1/aioa/ctx/listen?wait=0"); w.Code != 404 {
		t.Fatalf("Hub 误推触发也不从副本答: %d", w.Code)
	}
}
