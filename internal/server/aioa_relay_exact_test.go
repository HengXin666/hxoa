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

// HX-AIOA #1794: 快照页 (Hub 给 snap) 里引用了改的那条或有合并转发不作废, 只看窗口成员; 非快照页照旧; 议题页有页模型时议题里窗口外的改动不作废
func TestRelayExactSnapPage(t *testing.T) {
	quote := func(snap bool) relayCached {
		m := &ctxMsg{Seq: 160, Room: "g1"}
		m.Quote = &struct {
			Seq  int64  `json:"seq"`
			From string `json:"from"`
			Name string `json:"name"`
			Text string `json:"text"`
		}{Seq: 150}
		return relayCached{room: "g1", model: &relayModel{Snap: snap, Window: []relayWin{{Seq: 155}, {Seq: 160, M: m}}}}
	}
	u := exactUp(map[string]relayCached{"/ctx/messages?room=g1&limit=2": quote(true), "/ctx/messages?room=g1&limit=3": quote(false)})
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": 150})
	same(t, "改了被引用的 150: 快照页留着, 非快照页作废", left(u), []string{"/ctx/messages?room=g1&limit=2"})
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": 155})
	same(t, "改了窗口里的 155: 快照页也作废", left(u), nil)

	topicPage := func(seqs ...int64) relayCached {
		var w []relayWin
		for _, s := range seqs {
			w = append(w, relayWin{Seq: s, M: &ctxMsg{Seq: s}})
		}
		return relayCached{room: "g1", topic: 100, model: &relayModel{Snap: true, Window: w}}
	}
	u = exactUp(map[string]relayCached{"/ctx/topics/100": topicPage(170, 180), "/ctx/topics/100?limit=1": {room: "g1", topic: 100}})
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": 150, "topic": 100})
	same(t, "议题里窗口外的 150 改了: 有页模型的议题页留着, 整份存的作废", left(u), []string{"/ctx/topics/100"})
	dirty(t, u, map[string]any{"what": "room", "room": "g1", "seq": 180, "topic": 100})
	same(t, "窗口里的 180 改了: 作废", left(u), nil)
}
