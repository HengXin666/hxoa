package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func relayEv(cursor int64, room, text string) map[string]any {
	return map[string]any{"cursor": cursor, "seq": cursor, "room": room, "kind": "text", "text": text, "from": "u1", "fromName": "甲"}
}

func streamFrame(cursor int64, evs ...map[string]any) map[string]any {
	list := make([]any, len(evs))
	for i, e := range evs {
		list[i] = e
	}
	return map[string]any{"t": "ctx_stream", "cursor": cursor, "head": cursor, "events": list}
}

// 搜索 (HX-AIOA #21337): 第一次去 Hub 取并带原因; 进来不含搜索词的纯文本消息仍命中, 含搜索词的作废; 文本游标头原样给回。
func TestRelaySearchKeepsUntilMatch(t *testing.T) {
	k := newRelayKit(t)
	k.hub.searchScan = "end=limit; read=300; oldest=0; scoped=0"
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=10")
	ws := k.hub.nextConn(t)
	ws.send(t, streamFrame(6, relayEv(6, "1001", "hi")))
	recv(t, ch)

	p := "/v1/aioa/ctx/search?q=Deploy+CF&format=text"
	w := k.get(p)
	if w.Code != 200 || w.Header().Get(relayHeader) != "miss" || w.Header().Get("X-Ctx-Cursor") != "42" {
		t.Fatalf("第一次应 miss 并带游标头: %d %v", w.Code, w.Header())
	}
	if why := k.hub.whyOf("/api/v1/ctx/search?q=Deploy+CF&format=text"); why != "miss_new" || !strings.HasPrefix(k.hub.ua, "hxoad-relay/") {
		t.Fatalf("取数应带 miss_new 与副本 UA: %q %q", why, k.hub.ua)
	}
	ws.send(t, streamFrame(7, relayEv(7, "1001", "deploy 完成"), relayEv(8, "2002", "其他")))
	waitFor(t, "收到 7", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead >= 7 })
	if w := k.get(p); w.Header().Get(relayHeader) != "hit" || w.Header().Get("X-Ctx-Cursor") != "42" {
		t.Fatalf("缺词的新消息不该作废: %v", w.Header())
	}
	base := k.hub.getCount()
	// 议题里的消息不在群流, 不作废
	topic := relayEv(9, "1001", "deploy cf")
	topic["topicId"] = 3
	ws.send(t, streamFrame(9, topic))
	waitFor(t, "收到 9", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead >= 9 })
	if w := k.get(p); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("议题里的消息不该作废搜索")
	}
	ws.send(t, streamFrame(10, relayEv(10, "1001", "CF deploy 好了")))
	waitFor(t, "命中词作废", func() bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		_, ok := u.cache["/ctx/search?q=Deploy+CF&format=text"]
		return !ok
	})
	if w := k.get(p); w.Header().Get(relayHeader) != "miss" || k.hub.getCount() != base+1 {
		t.Fatal("含全部搜索词的新消息应作废并重取一次")
	}
	if why := k.hub.whyOf("/api/v1/ctx/search?q=Deploy+CF&format=text"); why != "miss_dirty" {
		t.Fatalf("重取原因应为 miss_dirty, 实际 %q", why)
	}
}

func TestRelaySearchNotKept(t *testing.T) {
	cases := []struct {
		name, scan, q string
		ev            map[string]any
	}{
		{"读满预算", "end=budget; read=2000; oldest=0; scoped=0", "x", relayEv(7, "1", "y")},
		{"接近预算", "end=floor; read=1500; oldest=0; scoped=0", "x", relayEv(7, "1", "y")},
		{"没有正向词", "end=floor; read=10; oldest=0; scoped=0", "-x", relayEv(7, "1", "y")},
		{"非文本", "end=floor; read=10; oldest=0; scoped=0", "x", map[string]any{"cursor": 7, "seq": 7, "room": "1", "kind": "image", "text": "y"}},
		{"原地落定", "end=floor; read=10; oldest=0; scoped=0", "x", map[string]any{"cursor": 9, "seq": 7, "room": "1", "kind": "text", "text": "y"}},
		{"分大小写的非 ASCII", "end=floor; read=10; oldest=0; scoped=0", "x", relayEv(7, "1", "Ärger")},
	}
	for _, c := range cases {
		s := parseRelaySearch(c.scan, c.q)
		b, _ := json.Marshal(c.ev)
		var h relayEventHead
		json.Unmarshal(b, &h)
		if s != nil && s.keep(relayEvent{relayEventHead: h}) {
			t.Fatalf("%s: 不该保留", c.name)
		}
	}
	if parseRelaySearch("end=limit; read=1; oldest=0; scoped=1", "x") != nil || parseRelaySearch("", "x") != nil {
		t.Fatal("scoped 或没有扫描头不该存")
	}
	if got := searchTerms("Foo  -bar\t中文 -"); strings.Join(got, "|") != "foo|中文|-" {
		t.Fatalf("切词不对: %q", got)
	}
}

// 搜索限速同 CF: 每分钟第 11 次起 429, 命中也计。
func TestRelaySearchRateLimit(t *testing.T) {
	k := newRelayKit(t)
	k.hub.searchScan = "end=limit; read=1; oldest=0; scoped=0"
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=0")
	k.hub.nextConn(t)
	recv(t, ch)
	for i := 1; i <= 11; i++ {
		w := k.get("/v1/aioa/ctx/search?q=x")
		if i <= 10 && w.Code != 200 {
			t.Fatalf("第 %d 次应 200, 实际 %d", i, w.Code)
		}
		if i == 11 && (w.Code != 429 || !strings.Contains(w.Body.String(), `"code":"rate_limited"`)) {
			t.Fatalf("第 11 次应 429: %d %s", w.Code, w.Body.String())
		}
	}
	if n := k.hub.getCount(); n != 1 {
		t.Fatalf("10 次同样的搜索只该打 Hub 1 次, 实际 %d", n)
	}
}

// 单个议题: 回应给了群才存; 别的议题与别的群的消息不作废, 自己的消息与群 dirty 作废; 没给群 (有任务群) 每次都取。
func TestRelayTopicOne(t *testing.T) {
	k := newRelayKit(t)
	k.hub.topicRoom = "1001"
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	recv(t, ch)
	p := "/v1/aioa/ctx/topics/12?format=json"
	if w := k.get(p); w.Header().Get(relayHeader) != "miss" || w.Header().Get("X-Ctx-Room") != "1001" {
		t.Fatalf("第一次应 miss: %v", w.Header())
	}
	other := relayEv(6, "1001", "x")
	other["topicId"] = 13
	ws.send(t, streamFrame(7, other, relayEv(7, "1001", "群里")))
	waitFor(t, "收到 7", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead >= 7 })
	if w := k.get(p); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("别的议题与群流消息不该作废")
	}
	mine := relayEv(8, "1001", "y")
	mine["topicId"] = 12
	ws.send(t, streamFrame(8, mine))
	waitFor(t, "自己的消息作废", func() bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		_, ok := u.cache["/ctx/topics/12?format=json"]
		return !ok
	})
	k.get(p)
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "topics", "room": "1001", "ts": 1})
	waitFor(t, "dirty topics 作废", func() bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		_, ok := u.cache["/ctx/topics/12?format=json"]
		return !ok
	})
	k.hub.mu.Lock()
	k.hub.topicRoom = ""
	k.hub.mu.Unlock()
	k.get("/v1/aioa/ctx/topics/14")
	k.get("/v1/aioa/ctx/topics/14")
	if why := k.hub.whyOf("/api/v1/ctx/topics/14?"); why != "miss_scoped" {
		t.Fatalf("没给群的第二次应 miss_scoped, 实际 %q", why)
	}
}

// 带过滤的流: hello 说只有 core 时照 ctxStreamMatches 过滤, 游标跟上扫过的; 否则 409 relay_cut。
func TestRelayStreamFilter(t *testing.T) {
	k := newRelayKit(t)
	k.hub.matchCore = true
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	recv(t, ch)
	a := relayEv(6, "1001", "a")
	b := relayEv(7, "2002", "b")
	b["mentionsMe"] = true
	ws.send(t, streamFrame(7, a, b))
	waitFor(t, "收到 7", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead >= 7 })
	var batch struct {
		Events []map[string]any `json:"events"`
		Cursor int64            `json:"cursor"`
	}
	for q, want := range map[string]string{"room=2002": "b", "mention=1": "b", "from=%E7%94%B2&room=1001": "a", "kind=image": ""} {
		w := k.get("/v1/aioa/ctx/stream?cursor=5&wait=0&" + q)
		batch.Events = nil
		json.Unmarshal(w.Body.Bytes(), &batch)
		got := ""
		for _, e := range batch.Events {
			got += e["text"].(string)
		}
		if w.Code != 200 || got != want || batch.Cursor != 7 {
			t.Fatalf("%s: 应 %q 游标 7, 实际 %d %s", q, want, w.Code, w.Body.String())
		}
	}
	k.up().mu.Lock()
	k.up().matchCore = false
	k.up().mu.Unlock()
	if w := k.get("/v1/aioa/ctx/stream?cursor=5&wait=0&room=1001"); w.Code != 409 || !strings.Contains(w.Body.String(), relayCodeCut) {
		t.Fatalf("有切面时应 409 relay_cut: %d %s", w.Code, w.Body.String())
	}
}
