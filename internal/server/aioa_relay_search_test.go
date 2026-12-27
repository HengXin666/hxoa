package server

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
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
	k.hub.searchScan = "end=limit; read=300; oldest=0; scoped=0; until=0"
	k.hub.searchLanes = "1001:5:150:l,2002:0:150:-"
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=10")
	ws := k.hub.nextConn(t)
	ws.send(t, streamFrame(6, relayEv(6, "1001", "hi")))
	recv(t, ch)

	p := "/v1/aioa/ctx/search?q=Deploy+CF&format=text"
	w := k.get(p)
	if w.Code != 200 || w.Header().Get(relayHeader) != "miss" || w.Header().Get("X-Ctx-Cursor") != "42" {
		t.Fatalf("第一次应 miss 并带游标头: %d %v", w.Code, w.Header())
	}
	if why := k.hub.whyOf("/api/v1/ctx/search?q=Deploy+CF&format=text"); why != "miss_boot" || !strings.HasPrefix(k.hub.ua, "hxoad-relay/") {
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
	if why := k.hub.whyOf("/api/v1/ctx/search?q=Deploy+CF&format=text"); why != "miss_dirty_msg" {
		t.Fatalf("重取原因应为 miss_dirty_msg, 实际 %q", why)
	}
}

func TestRelaySearchNotKept(t *testing.T) {
	lanes := "1:3:10:-"
	cases := []struct {
		name, scan, lanes, q string
		ev                   map[string]any
	}{
		{"读满预算", "end=budget; read=2000; oldest=0; scoped=0; until=0", lanes, "x", relayEv(7, "1", "y")},
		{"没给每群明细", "end=floor; read=10; oldest=0; scoped=0; until=0", "", "x", relayEv(7, "1", "y")},
		{"没有正向词", "end=floor; read=10; oldest=0; scoped=0; until=0", lanes, "-x", relayEv(7, "1", "y")},
		{"命中", "end=floor; read=10; oldest=0; scoped=0; until=0", lanes, "x", relayEv(7, "1", "a x b")},
		{"非文本", "end=floor; read=10; oldest=0; scoped=0; until=0", lanes, "x", map[string]any{"cursor": 7, "seq": 7, "room": "1", "kind": "image", "text": "y"}},
		{"原地落定", "end=floor; read=10; oldest=0; scoped=0; until=0", lanes, "x", map[string]any{"cursor": 9, "seq": 7, "room": "1", "kind": "text", "text": "y"}},
		{"分大小写的非 ASCII", "end=floor; read=10; oldest=0; scoped=0; until=0", lanes, "x", relayEv(7, "1", "Ärger")},
		{"多读一页顶到预算", "end=floor; read=1995; oldest=0; scoped=0; until=0", "1:10:10:-,2:0:1985:x", "x", relayEv(7, "1", "y")},
	}
	for _, c := range cases {
		s := parseRelaySearch(c.scan, c.lanes, "", url.Values{"q": {c.q}})
		b, _ := json.Marshal(c.ev)
		var h relayEventHead
		json.Unmarshal(b, &h)
		if s != nil && s.keep(relayEvent{relayEventHead: h}) {
			t.Fatalf("%s: 不该保留", c.name)
		}
	}
	if parseRelaySearch("end=limit; read=1; oldest=0; scoped=1; until=0", lanes, "", url.Values{"q": {"x"}}) != nil || parseRelaySearch("", lanes, "", url.Values{"q": {"x"}}) != nil {
		t.Fatal("scoped 或没有扫描头不该存")
	}
	if got := searchTerms("Foo  -bar\t中文 -"); strings.Join(got, "|") != "foo|中文|-" {
		t.Fatalf("切词不对: %q", got)
	}
}

// 每群分页的读行算法 (同 search.ts newest): 页 10, 20, 40, 80, 160, 200...; 页里还有空位时新消息不多读一行。
func TestRelaySearchPages(t *testing.T) {
	for _, c := range []struct {
		p      int
		strict bool
		want   int
	}{{0, true, 10}, {1, false, 10}, {10, false, 10}, {10, true, 30}, {11, false, 30}, {150, false, 150}, {151, false, 310}, {311, false, 510}} {
		if got := relayPages(c.p, c.strict); got != c.want {
			t.Fatalf("relayPages(%d, %v) = %d, 应 %d", c.p, c.strict, got, c.want)
		}
	}
	// 读了 1,619 行 (Heng_Xin 实测), 群 a 取出 25 条 (读 30 行, 还空 5 行), 群 b 读完: 进 5 条不多读, 第 6 条多读一页 40 行仍在预算内
	s := parseRelaySearch("end=floor; read=1619; oldest=0; scoped=0; until=0", "a:25:30:f,b:0:1589:x", "", url.Values{"q": {"部署"}})
	for i := 0; i < 5; i++ {
		if !s.keep(relayEvent{relayEventHead: relayEventHead{Cursor: int64(100 + i), Seq: int64(100 + i), Room: "a", Kind: "text", Text: "别的"}}) || s.readAfter() != 1619 {
			t.Fatalf("第 %d 条: 页里有空位不该多读, 实际 %d", i+1, s.readAfter())
		}
	}
	if !s.keep(relayEvent{relayEventHead: relayEventHead{Cursor: 200, Seq: 200, Room: "a", Kind: "text", Text: "别的"}}) || s.readAfter() != 1619+40 {
		t.Fatalf("第 6 条应多读 40 行, 实际 %d", s.readAfter())
	}
	// 看不到的消息 (row 帧) 在读完的群 b: 多读 1 行
	if !s.row("b") || s.readAfter() != 1619+40+1 {
		t.Fatalf("row 应多 1 行, 实际 %d", s.readAfter())
	}
	// 不在扫描范围的群不算
	if !s.row("c") || s.readAfter() != 1660 {
		t.Fatal("范围外的群不该算")
	}
}

// 搜索限速同 CF: 每分钟第 11 次起 429, 命中也计。
func TestRelaySearchRateLimit(t *testing.T) {
	k := newRelayKit(t)
	k.hub.searchScan = "end=limit; read=1; oldest=0; scoped=0; until=0"
	k.hub.searchLanes = "1001:1:10:l"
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

// 有任务群 (HX-AIOA #1529, Heng_Xin 实测的 miss_scoped): 照存; 命中经 relay WS 上行读记账让 CF 记跨群读 (#2109 起攒进 ctx_relay_quota); tasks 帧作废, until 到期作废; 看不到的消息 row 帧按群计
func TestRelaySearchWithTasks(t *testing.T) {
	old := relayQuotaDelay
	relayQuotaDelay = 20 * time.Millisecond // HX-AIOA #2109: 读记账攒进每分钟一帧的 ctx_relay_quota
	t.Cleanup(func() { relayQuotaDelay = old })
	k := newRelayKit(t)
	until := time.Now().Add(time.Hour).UnixMilli()
	k.hub.searchScan = "end=floor; read=1619; oldest=0; scoped=0; until=" + strconv.FormatInt(until, 10)
	k.hub.searchLanes = "1001:25:30:f,2002:0:1589:x"
	k.hub.searchNotes = "2002"
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	recv(t, ch)
	p := "/v1/aioa/ctx/search?q=Heng_Xin&format=text"
	if w := k.get(p); w.Header().Get(relayHeader) != "miss" {
		t.Fatal("第一次应 miss")
	}
	if w := k.get(p); w.Header().Get(relayHeader) != "hit" || w.Header().Get("X-Ctx-Search-Notes") != "2002" {
		t.Fatalf("第二次应命中: %v", w.Header())
	}
	waitFor(t, "上行读记账 (攒进 ctx_relay_quota.notes)", func() bool {
		k.hub.mu.Lock()
		defer k.hub.mu.Unlock()
		return len(k.hub.ups) == 1 && strings.Contains(k.hub.ups[0], `"t":"ctx_relay_quota"`) && strings.Contains(k.hub.ups[0], `"notes":[{"what":"search","q":"Heng_Xin","rooms":["2002"],"at":`)
	})
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "row", "room": "2002", "ts": 1})
	ws.send(t, streamFrame(6, relayEv(6, "1001", "别的")))
	waitFor(t, "收到 6", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead >= 6 })
	if w := k.get(p); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("不命中的新消息与看不到的一行不该作废")
	}
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "tasks", "ts": 2})
	waitFor(t, "tasks 作废", func() bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		return len(u.cache) == 0 || u.gone["/ctx/search?q=Heng_Xin&format=text"] == relayGoneDirty+"_tasks"
	})
	if w := k.get(p); w.Header().Get(relayHeader) != "miss" {
		t.Fatal("任务群变了应重取")
	}
	k.hub.mu.Lock()
	k.hub.searchScan = "end=floor; read=1; oldest=0; scoped=0; until=" + strconv.FormatInt(time.Now().Add(-time.Second).UnixMilli(), 10)
	k.hub.mu.Unlock()
	k.get("/v1/aioa/ctx/search?q=y")
	if w := k.get("/v1/aioa/ctx/search?q=y"); w.Header().Get(relayHeader) != "miss" || k.hub.whyOf("/api/v1/ctx/search?q=y") != "miss_expired" {
		t.Fatal("任务群到期应过期重取")
	}
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "scope", "ts": 3})
	waitFor(t, "scope 全部作废", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return len(u.cache) == 0 })
}

// 有任务群的单个议题 (HX-AIOA #1557, 计量里的 topics/:n miss_scoped): 照存; 命中上行 ctx_relay_read what=topic; tasks 帧与 until 到期作废
func TestRelayTopicWithTasks(t *testing.T) {
	old := relayQuotaDelay
	relayQuotaDelay = 20 * time.Millisecond // HX-AIOA #2109: 读记账攒进每分钟一帧的 ctx_relay_quota
	t.Cleanup(func() { relayQuotaDelay = old })
	k := newRelayKit(t)
	k.hub.topicRoom = "1001"
	k.hub.readUntil = strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)
	k.hub.readNotes = "1001"
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=0")
	ws := k.hub.nextConn(t)
	recv(t, ch)
	p := "/v1/aioa/ctx/topics/12?format=text"
	if w := k.get(p); w.Header().Get(relayHeader) != "miss" {
		t.Fatal("第一次应 miss")
	}
	if w := k.get(p); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("有任务群的议题第二次应命中")
	}
	waitFor(t, "上行 topic", func() bool {
		k.hub.mu.Lock()
		defer k.hub.mu.Unlock()
		return len(k.hub.ups) == 1 && strings.Contains(k.hub.ups[0], `"what":"topic"`) && strings.Contains(k.hub.ups[0], `"rooms":["1001"]`)
	})
	// 群尾巴一样
	k.get("/v1/aioa/ctx/messages?room=1001")
	if w := k.get("/v1/aioa/ctx/messages?room=1001"); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("群尾巴第二次应命中")
	}
	waitFor(t, "上行 messages", func() bool {
		k.hub.mu.Lock()
		defer k.hub.mu.Unlock()
		return len(k.hub.ups) == 2 && strings.Contains(k.hub.ups[1], `"what":"messages"`)
	})
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "tasks", "ts": 1})
	waitFor(t, "tasks 作废议题与群尾巴", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return len(u.cache) == 0 })
	k.hub.mu.Lock()
	k.hub.readUntil = strconv.FormatInt(time.Now().Add(-time.Second).UnixMilli(), 10)
	k.hub.mu.Unlock()
	k.get(p)
	k.get(p)
	if why := k.hub.whyOf("/api/v1/ctx/topics/12?format=text"); why != "miss_expired" {
		t.Fatalf("任务群到期应 miss_expired, 实际 %q", why)
	}
}

// HX-AIOA #2109: 一分钟内的几次命中只上行一帧 (读记账与补读同帧), 每条带读的时刻; 断线时攒着, 重连后再交, 不丢
func TestRelayReadNotesBatched(t *testing.T) {
	old := relayQuotaDelay
	relayQuotaDelay = 300 * time.Millisecond
	t.Cleanup(func() { relayQuotaDelay = old })
	k := newRelayKit(t)
	k.hub.topicRoom = "1001"
	k.hub.readUntil = strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)
	k.hub.readNotes = "1001"
	ch := k.goGet("/v1/aioa/ctx/stream?cursor=5&wait=0")
	k.hub.nextConn(t)
	recv(t, ch)
	p := "/v1/aioa/ctx/topics/12?format=text"
	k.get(p)
	before := time.Now().UnixMilli()
	for i := 0; i < 3; i++ {
		if w := k.get(p); w.Header().Get(relayHeader) != "hit" {
			t.Fatal("应命中")
		}
	}
	waitFor(t, "三次命中合成一帧", func() bool {
		k.hub.mu.Lock()
		defer k.hub.mu.Unlock()
		return len(k.hub.ups) == 1 && strings.Count(k.hub.ups[0], `"what":"topic"`) == 3
	})
	time.Sleep(2 * relayQuotaDelay)
	k.hub.mu.Lock()
	up := k.hub.ups[0]
	n := len(k.hub.ups)
	k.hub.mu.Unlock()
	if n != 1 {
		t.Fatalf("不该再多帧: %d", n)
	}
	var f struct {
		T     string      `json:"t"`
		Notes []relayNote `json:"notes"`
		Reads []relayRead `json:"reads"`
	}
	if err := json.Unmarshal([]byte(up), &f); err != nil || f.T != "ctx_relay_quota" || len(f.Notes) != 3 || f.Reads == nil {
		t.Fatalf("帧不对: %s", up)
	}
	for _, x := range f.Notes {
		if x.At < before || x.At > time.Now().UnixMilli() || len(x.Rooms) != 1 || x.Rooms[0] != "1001" {
			t.Fatalf("记账不对: %+v", x)
		}
	}
}
