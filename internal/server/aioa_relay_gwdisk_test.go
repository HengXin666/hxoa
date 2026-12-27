package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// HX-AIOA #2019: 镜像帧落盘; hxoad 重启后 Hub 还没推镜像时照落盘的直连网关答, 不回 agents_wait; ws=0 只给镜像不取网关; 吊销连落盘一起删。
func TestRelayAgentsDiskServesWithoutHubMirror(t *testing.T) {
	var wsHits atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/workspace" && r.Header.Get("Authorization") == "Bearer gwtok" {
			wsHits.Add(1)
			w.Write([]byte(`{"ok":true,"workspace":{"bots":[]}}`))
			return
		}
		w.WriteHeader(404)
	}))
	t.Cleanup(gw.Close)
	k := newRelayKit(t)
	ch := k.goGet("/v1/aioa/ctx/agents/src?ws=0")
	ws := k.hub.nextConn(t)
	mirror := map[string]any{"gateways": []any{map[string]any{"id": "g1", "name": "VPS"}}, "bridges": []any{}}
	ws.send(t, map[string]any{"t": "ctx_relay_agents", "mirror": mirror, "gw": []any{map[string]any{"id": "g1", "base": gw.URL + "/api/v1", "token": "gwtok"}}, "ts": 1})
	w := recv(t, ch)
	if w.Code != 200 || wsHits.Load() != 0 || !strings.Contains(w.Body.String(), `"gateways"`) {
		t.Fatalf("ws=0 应只给镜像, 不取网关: %d hits=%d %s", w.Code, wsHits.Load(), w.Body.String())
	}
	path := filepath.Join(k.s.Store.DataDir(), relayDiskFile)
	waitFor(t, "镜像落盘", func() bool { b, _ := os.ReadFile(path); return strings.Contains(string(b), "gwtok") })
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("落盘应是 0600: %v", st.Mode().Perm())
	}
	// 模拟 hxoad 重启: 内存副本与落盘缓存都清掉, 重新读文件; Hub 这次不推镜像
	k.s.aioa.mu.Lock()
	ups := k.s.aioa.ups
	k.s.aioa.mu.Unlock()
	for _, u := range ups {
		k.s.aioa.drop(u, false)
	}
	k.s.aioa.disk.mu.Lock()
	k.s.aioa.disk.m = nil
	k.s.aioa.disk.mu.Unlock()
	ch = k.goGet("/v1/aioa/ctx/agents/src")
	k.hub.nextConn(t)
	w = recv(t, ch)
	var src struct {
		Mirror map[string]any            `json:"mirror"`
		Gw     map[string]map[string]any `json:"gw"`
		DiskAt int64                     `json:"diskAt"`
	}
	if json.Unmarshal(w.Body.Bytes(), &src); w.Code != 200 || w.Header().Get(relayHeader) != "disk" || src.DiskAt == 0 || src.Gw["g1"]["ws"] == nil {
		t.Fatalf("Hub 没推镜像时应照落盘的直连网关答: %d %s %s", w.Code, w.Header().Get(relayHeader), w.Body.String())
	}
	if strings.Contains(w.Body.String(), "gwtok") {
		t.Fatal("网关令牌不该给 CLI")
	}
	// 太旧的镜像不用 (调度状态按时刻判), 照旧回 agents_wait
	old := relayDiskNow
	relayDiskNow = func() time.Time { return time.Now().Add(relayDiskAge + time.Minute) }
	t.Cleanup(func() { relayDiskNow = old })
	if w = k.get("/v1/aioa/ctx/agents/src"); w.Code != 409 || !strings.Contains(w.Body.String(), relayCodeAgents) {
		t.Fatalf("过期的落盘镜像不该用: %d %s", w.Code, w.Body.String())
	}
	relayDiskNow = old
	// 吊销: 连落盘一起删
	k.s.aioa.mu.Lock()
	ups = k.s.aioa.ups
	k.s.aioa.mu.Unlock()
	for _, u := range ups {
		k.s.aioa.drop(u, true)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "gwtok") {
		t.Fatalf("吊销后落盘应删掉: %s", b)
	}
}
