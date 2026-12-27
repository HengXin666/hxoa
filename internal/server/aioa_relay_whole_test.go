package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// HX-AIOA #1766: CLI 带 quota=1 取副本包时 hxoad 直取整份 /quota (30 秒内只取一次), 原样给 CLI; 整份连同 额度用完 分组的 Agent 攒进下一批交回 Hub, 同一份只交一次; 不打 Hub 的 GET。
func TestRelayAgentsWholeQuota(t *testing.T) {
	old := relayQuotaDelay
	relayQuotaDelay = 50 * time.Millisecond
	t.Cleanup(func() { relayQuotaDelay = old })
	var quotaHits atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/workspace":
			w.Write([]byte(`{"ok":true,"workspace":{"groups":[{"id":"q","name":"额度用完"},{"id":"i","name":"待命"}],"bots":[{"id":"b1","groupId":"q"},{"id":"b2","groupId":"i"}]}}`))
		case "/api/v1/quota":
			quotaHits.Add(1)
			w.Write([]byte(`{"ok":true,"accounts":[{"accountId":"a1","quota":{"dailyUsed":1,"dailyLimit":10}}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(gw.Close)
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/agents/src?quota=1")
	ws := k.hub.nextConn(t)
	ws.send(t, map[string]any{"t": "ctx_relay_agents", "mirror": map[string]any{"gateways": []any{map[string]any{"id": "g1", "name": "VPS"}}}, "gw": []any{map[string]any{"id": "g1", "base": gw.URL + "/api/v1", "token": "wholetok"}}, "ts": 1})
	w := recv(t, ch)
	var src struct {
		Gw map[string]map[string]json.RawMessage `json:"gw"`
	}
	if json.Unmarshal(w.Body.Bytes(), &src); w.Code != 200 || !strings.Contains(string(src.Gw["g1"]["quota"]), `"a1"`) || src.Gw["g1"]["quotaAt"] == nil || src.Gw["g1"]["ws"] == nil {
		t.Fatalf("副本包应带整份额度: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "slot") {
		t.Fatalf("内部字段不该给 CLI: %s", w.Body.String())
	}
	// 30 秒内再取: 用缓存, 网关整份只打一次; 不带 quota=1 的不取整份
	k.get("/v1/aioa/ctx/agents/src?quota=1")
	if w = k.get("/v1/aioa/ctx/agents/src"); strings.Contains(w.Body.String(), `"quota"`) {
		t.Fatalf("不带 quota=1 不该有整份: %s", w.Body.String())
	}
	if n := quotaHits.Load(); n != 1 {
		t.Fatalf("整份应只取一次, 实际 %d", n)
	}
	waitFor(t, "整份交回 Hub", func() bool {
		k.hub.mu.Lock()
		defer k.hub.mu.Unlock()
		for _, up := range k.hub.ups {
			if strings.Contains(up, `"whole"`) && strings.Contains(up, `"a1"`) && strings.Contains(up, `"out":["b1"]`) {
				return true
			}
		}
		return false
	})
	time.Sleep(150 * time.Millisecond)
	k.hub.mu.Lock()
	n := 0
	for _, up := range k.hub.ups {
		if strings.Contains(up, `"whole"`) {
			n++
		}
	}
	k.hub.mu.Unlock()
	if n != 1 {
		t.Fatalf("同一份整份只交回一次, 实际 %d", n)
	}
	if k.hub.getCount() != 0 {
		t.Fatalf("不该打 Hub 的 GET, 实际 %d", k.hub.getCount())
	}
}

func TestRelayOutOf(t *testing.T) {
	got := relayOutOf(json.RawMessage(`{"groups":[{"id":"q","name":"额度用完"}],"bots":[{"id":"b1","groupId":"q"},{"id":"b2","groupId":"x"}]}`))
	if len(got) != 1 || got[0] != "b1" {
		t.Fatalf("%v", got)
	}
}
