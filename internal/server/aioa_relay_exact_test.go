package server

import (
	"encoding/json"
	"sort"
	"testing"
)

func exactUp(cache map[string]relayCached) *relayUp {
	return &relayUp{state: linkUp, cache: cache, gone: map[string]string{}, wake: make(chan struct{})}
}

func exactCache() map[string]relayCached {
	return map[string]relayCached{
		"/ctx/messages?room=g1": {room: "g1"},
		"/ctx/messages?room=g2": {room: "g2"},
		"/ctx/topics?room=g1":   {room: "g1"},
		"/ctx/topics/100":       {room: "g1", topic: 100},
		"/ctx/topics/200":       {room: "g1", topic: 200},
		"/ctx/search?q=a":       {search: &relaySearch{lanes: map[string]*relayLane{"g1": {}}}},
		"/ctx/search?q=b":       {search: &relaySearch{lanes: map[string]*relayLane{"g2": {}}}},
		"/ctx/search?q=nolanes": {search: &relaySearch{}},
		"/ctx/bridges":          {},
	}
}

func left(u *relayUp) []string {
	var ks []string
	for k := range u.cache {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func dirty(t *testing.T, u *relayUp, f map[string]any) {
	t.Helper()
	f["t"] = "ctx_relay_dirty"
	b, _ := json.Marshal(f)
	u.onFrame(b)
}

func same(t *testing.T, name string, got, want []string) {
	t.Helper()
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("%s: 剩 %v, 应剩 %v", name, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s: 剩 %v, 应剩 %v", name, got, want)
		}
	}
}

func TestRelayExactRoomInTopic(t *testing.T) {
	u := exactUp(exactCache())
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": 150, "topic": 100})
	same(t, "议题里改了一条只作废那个议题的页", left(u), []string{"/ctx/bridges", "/ctx/messages?room=g1", "/ctx/messages?room=g2", "/ctx/search?q=a", "/ctx/search?q=b", "/ctx/search?q=nolanes", "/ctx/topics/200", "/ctx/topics?room=g1"})
	if u.gone["/ctx/topics/100"] != relayGoneDirty+"_room" {
		t.Fatalf("作废原因应记 dirty: %v", u.gone)
	}
}

func TestRelayExactRoomStream(t *testing.T) {
	u := exactUp(exactCache())
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": 200})
	same(t, "群流里改了议题卡 200: 群尾巴, 那张卡的页, 扫过 g1 与没给扫描的搜索", left(u), []string{"/ctx/bridges", "/ctx/messages?room=g2", "/ctx/search?q=b", "/ctx/topics/100", "/ctx/topics?room=g1"})
}

func TestRelayExactTopics(t *testing.T) {
	u := exactUp(exactCache())
	dirty(t, u, map[string]any{"what": "topics", "room": "g1", "topic": 100})
	same(t, "改议题 100 只作废议题列表与它的页", left(u), []string{"/ctx/bridges", "/ctx/messages?room=g1", "/ctx/messages?room=g2", "/ctx/search?q=a", "/ctx/search?q=b", "/ctx/search?q=nolanes", "/ctx/topics/200"})
}

func TestRelayExactFallbacks(t *testing.T) {
	u := exactUp(exactCache())
	dirty(t, u, map[string]any{"what": "room", "room": "g1"})
	same(t, "不带 seq 照旧整群", left(u), []string{"/ctx/bridges", "/ctx/messages?room=g2", "/ctx/topics?room=g1"})
	u = exactUp(exactCache())
	dirty(t, u, map[string]any{"what": "topics", "room": "g1"})
	same(t, "开议题不带 topic 照旧", left(u), []string{"/ctx/bridges", "/ctx/messages?room=g1", "/ctx/messages?room=g2", "/ctx/search?q=a", "/ctx/search?q=b", "/ctx/search?q=nolanes"})
	u = exactUp(exactCache())
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": "x"})
	same(t, "精确字段解析不了照整群", left(u), []string{"/ctx/bridges", "/ctx/messages?room=g2", "/ctx/topics?room=g1"})
	relayPrecise = false
	defer func() { relayPrecise = true }()
	u = exactUp(exactCache())
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": 150, "topic": 100})
	same(t, "开关关掉照整群", left(u), []string{"/ctx/bridges", "/ctx/messages?room=g2", "/ctx/topics?room=g1"})
}
