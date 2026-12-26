package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// HX-AIOA #1803: Hub 推人员池镜像, CLI 从副本取镜像 + 现取的网关工作区, 补读单账号额度, 结果攒一批经 relay 连接交回 Hub; 一次都不打 Hub 的 GET。
func TestRelayAgentsSrcFillAndReport(t *testing.T) {
	old := relayQuotaDelay
	relayQuotaDelay = 50 * time.Millisecond
	t.Cleanup(func() { relayQuotaDelay = old })
	var wsHits, slow atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gwtok" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/workspace":
			wsHits.Add(1)
			w.Write([]byte(`{"ok":true,"workspace":{"bots":[]}}`))
		case "/api/v1/accounts/a1/quota":
			w.Write([]byte(`{"ok":true,"accountId":"a1","quota":{"dailyUsed":1,"dailyLimit":10}}`))
		case "/api/v1/accounts/a2/quota":
			w.WriteHeader(403)
			w.Write([]byte(`{"ok":false,"error":{"message":"要开网页端"}}`))
		case "/api/v1/accounts/a3/quota":
			slow.Add(1)
			time.Sleep(300 * time.Millisecond)
			w.Write([]byte(`{"ok":true,"accountId":"a3","quota":{"dailyUsed":5,"dailyLimit":10}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(gw.Close)
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/agents/src")
	ws := k.hub.nextConn(t)
	if q, _ := url.ParseQuery(ws.query); q.Get("agents") != "1" {
		t.Fatalf("relay 连接应带 agents=1: %q", ws.query)
	}
	ws.send(t, map[string]any{"t": "ctx_relay_agents", "mirror": map[string]any{"gateways": []any{map[string]any{"id": "g1", "name": "VPS"}}}, "gw": []any{map[string]any{"id": "g1", "base": gw.URL + "/api/v1", "token": "gwtok"}}, "ts": 1})
	w := recv(t, ch)
	var src struct {
		Mirror map[string]any            `json:"mirror"`
		Gw     map[string]map[string]any `json:"gw"`
		Reads  []relayRead               `json:"reads"`
	}
	if json.Unmarshal(w.Body.Bytes(), &src); w.Code != 200 || src.Mirror["gateways"] == nil || src.Gw["g1"]["ws"] == nil || len(src.Reads) != 0 {
		t.Fatalf("副本包不对: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "gwtok") {
		t.Fatal("网关令牌不该给 CLI")
	}
	w = k.get("/v1/aioa/ctx/agents/fill?wait=150&id=g1:a1&id=g1:a2&id=g1:a3")
	var fill struct {
		Reads []relayRead `json:"reads"`
	}
	if json.Unmarshal(w.Body.Bytes(), &fill); w.Code != 200 || len(fill.Reads) != 2 {
		t.Fatalf("等到的应是 a1 a2 两个: %d %s", w.Code, w.Body.String())
	}
	for _, x := range fill.Reads {
		if x.AccountID == "a1" && (len(x.Q) == 0 || x.Error != nil) {
			t.Fatalf("a1 应原样给读数: %+v", x)
		}
		if x.AccountID == "a2" && (x.Error == nil || *x.Error != "要开网页端") {
			t.Fatalf("a2 应给网关的错误原文: %+v", x)
		}
	}
	// 晚到的 a3 记着, 一批交回 Hub
	waitFor(t, "补读交回 Hub", func() bool {
		k.hub.mu.Lock()
		defer k.hub.mu.Unlock()
		for _, up := range k.hub.ups {
			if strings.Contains(up, `"ctx_relay_quota"`) && strings.Contains(up, `"a3"`) {
				return true
			}
		}
		return false
	})
	w = k.get("/v1/aioa/ctx/agents/src")
	if json.Unmarshal(w.Body.Bytes(), &src); len(src.Reads) != 3 {
		t.Fatalf("副本包应带上三个补读: %s", w.Body.String())
	}
	if k.hub.getCount() != 0 {
		t.Fatalf("不该打 Hub 的 GET, 实际 %d", k.hub.getCount())
	}
	// 镜像为 null: 这把令牌不能调度, 回落
	ws.send(t, map[string]any{"t": "ctx_relay_agents", "mirror": nil, "ts": 2})
	waitFor(t, "镜像置空", func() bool { w = k.get("/v1/aioa/ctx/agents/src"); return w.Code == 409 })
	if !strings.Contains(w.Body.String(), relayCodeNoAgents) {
		t.Fatalf("应回 %s: %s", relayCodeNoAgents, w.Body.String())
	}
}
