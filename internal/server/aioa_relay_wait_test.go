package server

import (
	"encoding/json"
	"testing"
)

// HX-AIOA #1837: 等待挂在副本上 (ctx/ops 与 ctx/dispatch/<id>)

func opEv(seq int64, state, agent, name, room string) map[string]any {
	return map[string]any{"kind": "op_state", "op": "dispatch", "seq": seq, "room": room, "agent": agent, "agentName": name, "state": state, "ts": seq, "text": "x"}
}

type opsReply struct {
	Snap   []relayOpHead `json:"snap"`
	Ops    []relayOpHead `json:"ops"`
	Cursor string        `json:"cursor"`
}

func opsOf(t *testing.T, w interface{ Bytes() []byte }) opsReply {
	t.Helper()
	var r opsReply
	if err := json.Unmarshal(w.Bytes(), &r); err != nil {
		t.Fatalf("回应不是 JSON: %s", w.Bytes())
	}
	return r
}

func waitKit(t *testing.T, core bool) (*relayKit, *fakeHubWS) {
	t.Helper()
	k := newRelayKit(t)
	k.hub.helloExtra = map[string]any{"ops": true, "opCore": core}
	ch := k.goGet("/v1/aioa/ctx/ops")
	ws := k.hub.nextConn(t)
	ws.send(t, map[string]any{"t": "ctx_op_snap", "ops": []any{opEv(7, "delivered", "a1", "白泽", "g1"), opEv(8, "forwarded", "a2", "小A", "g2")}, "ts": 1})
	w := recv(t, ch)
	if w.Code != 200 || w.Header().Get(relayHeader) != "hit" {
		t.Fatalf("第一问: %d %s", w.Code, w.Body.String())
	}
	if r := opsOf(t, w.Body); len(r.Snap) != 2 || len(r.Ops) != 0 || r.Cursor != "1.0" {
		t.Fatalf("第一问应回快照与 cursor: %+v", r)
	}
	return k, ws
}

func TestRelayOpsSnapThenLiveFiltered(t *testing.T) {
	k, ws := waitKit(t, true)
	// 之后的帧改在跑回合表: 7 落定删掉, 9 新开
	ws.send(t, map[string]any{"t": "ctx_op", "event": opEv(7, "done", "a1", "白泽", "g1")})
	ws.send(t, map[string]any{"t": "ctx_op", "event": opEv(9, "queued", "a1", "白泽", "g1")})
	waitFor(t, "两帧进环", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.waits.n == 2 })
	r := opsOf(t, k.get("/v1/aioa/ctx/ops?agent=白泽").Body)
	if len(r.Snap) != 1 || r.Snap[0].Seq != 9 || r.Cursor != "1.2" {
		t.Fatalf("新来的问拿此刻在跑的 (按 agent 过滤): %+v", r)
	}
	// 带 cursor: 序号之后的帧; 过滤掉的也算扫过
	ch := k.goGet("/v1/aioa/ctx/ops?cursor=1.0&agent=a1&wait=10")
	w := recv(t, ch)
	r = opsOf(t, w.Body)
	if len(r.Ops) != 2 || r.Ops[0].State != "done" || r.Ops[1].Seq != 9 || r.Cursor != "1.2" || r.Snap != nil {
		t.Fatalf("cursor 之后的帧: %+v", r)
	}
	ch = k.goGet("/v1/aioa/ctx/ops?cursor=1.2&agent=a1&wait=10")
	ws.send(t, map[string]any{"t": "ctx_op", "event": opEv(11, "forwarded", "a2", "小A", "g2")})
	ws.send(t, map[string]any{"t": "ctx_op", "event": opEv(9, "failed", "a1", "白泽", "g1")})
	r = opsOf(t, recv(t, ch).Body)
	if len(r.Ops) != 1 || r.Ops[0].State != "failed" || r.Cursor != "1.4" {
		t.Fatalf("挂起到命中的帧: %+v", r)
	}
	if w := k.get("/v1/aioa/ctx/ops?cursor=1.4&wait=0"); w.Code != 200 || len(opsOf(t, w.Body).Ops) != 0 {
		t.Fatalf("到点回空: %d %s", w.Code, w.Body.String())
	}
}

func TestRelayOpsReconnectGivesSnapAndUnsent(t *testing.T) {
	k, ws := waitKit(t, true)
	ws.send(t, map[string]any{"t": "ctx_op", "event": opEv(7, "switching", "a1", "白泽", "g1")})
	waitFor(t, "帧进环", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.waits.n == 1 })
	ws.close(1006)
	ws2 := k.hub.nextConn(t)
	ws2.send(t, map[string]any{"t": "ctx_op_snap", "ops": []any{}, "ts": 2})
	waitFor(t, "重连后的快照", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.waits.gen == 2 && u.waits.synced })
	r := opsOf(t, k.get("/v1/aioa/ctx/ops?cursor=1.0&wait=10").Body)
	if r.Snap == nil || len(r.Snap) != 0 || len(r.Ops) != 1 || r.Ops[0].State != "switching" || r.Cursor != "2.1" {
		t.Fatalf("重连过: 先给没交出的帧, 再给重连时的快照: %+v", r)
	}
}

func TestRelayWaitFallbacks(t *testing.T) {
	k, _ := waitKit(t, false)
	if w := k.get("/v1/aioa/ctx/ops?room=g1"); w.Code != 409 || !json.Valid(w.Body.Bytes()) || opsCode(w.Body.Bytes()) != relayCodeFilter {
		t.Fatalf("opCore 为假带过滤应 409 relay_filter: %d %s", w.Code, w.Body.String())
	}
	if w := k.get("/v1/aioa/ctx/dispatch/hark_m1?wait=0"); w.Code != 409 || opsCode(w.Body.Bytes()) != relayCodeFilter {
		t.Fatalf("opCore 为假 ask 等待应 409: %d %s", w.Code, w.Body.String())
	}
	if w := k.get("/v1/aioa/ctx/ops"); w.Code != 200 {
		t.Fatalf("不带过滤照答: %d", w.Code)
	}
	old := newRelayKit(t)
	ch := old.goGet("/v1/aioa/ctx/ops")
	old.hub.nextConn(t)
	if w := recv(t, ch); w.Code != 404 || w.Header().Get(relayHeader) == "" || opsCode(w.Body.Bytes()) != relayCodeNoPath {
		t.Fatalf("旧 Hub (hello 没有 ops) 应带副本头 404 relay_not_found: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
}

func opsCode(b []byte) string {
	var x struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(b, &x)
	return x.Code
}

func TestRelayAskWait(t *testing.T) {
	k, ws := waitKit(t, true)
	ws.send(t, map[string]any{"t": "ctx_ask", "event": map[string]any{"kind": "ask_reply", "messageId": "m1", "gateway": "gw", "status": "done", "ts": 1}})
	waitFor(t, "ask 帧", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.waits.asks["m1"] == 1 })
	var r struct {
		Asked bool  `json:"asked"`
		N     int64 `json:"n"`
		Gen   int64 `json:"gen"`
	}
	json.Unmarshal(k.get("/v1/aioa/ctx/dispatch/hark_m1?wait=10").Body.Bytes(), &r)
	if !r.Asked || r.N != 1 || r.Gen != 1 {
		t.Fatalf("已到过的 (按 bareId 认) 马上回: %+v", r)
	}
	ch := k.goGet("/v1/aioa/ctx/dispatch/hark_m1?wait=10&n=1&gen=1")
	ws.send(t, map[string]any{"t": "ctx_ask", "event": map[string]any{"messageId": "hark_m2"}})
	ws.send(t, map[string]any{"t": "ctx_ask", "event": map[string]any{"messageId": "hark_m1"}})
	json.Unmarshal(recv(t, ch).Body.Bytes(), &r)
	if !r.Asked || r.N != 2 {
		t.Fatalf("挂起到这条的下一帧: %+v", r)
	}
	json.Unmarshal(k.get("/v1/aioa/ctx/dispatch/m1?wait=0&n=2&gen=1").Body.Bytes(), &r)
	if r.Asked {
		t.Fatalf("没有新帧到点回 asked: false: %+v", r)
	}
	json.Unmarshal(k.get("/v1/aioa/ctx/dispatch/m1?wait=0&n=2&gen=7").Body.Bytes(), &r)
	if !r.Asked {
		t.Fatalf("代号不对 (重连过) 让 CLI 去 Hub 对账: %+v", r)
	}
}
