package server

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// HX-AIOA #1794 第四片 对拍: 样本由 HX-AIOA server/test/ctx-relay.test.ts 生成 (RELAY_FIXTURE_TOPICS=...): 议题范围令牌的群尾巴页模型 (带 topics),
// 之后每条新消息这把令牌的 relay 连接收到的帧 (议题里的进流带 msg, 群流的只有 row 帧), 与 Hub 此刻的群尾巴文本; 按帧补页后与 Hub 逐字节相同。
func TestRelayTopicScopedTailMatchesHub(t *testing.T) {
	raw, err := os.ReadFile("testdata/relay-topics-1794.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Messages *relayModel `json:"messages"`
		Full     *relayModel `json:"full"`
		Room     string      `json:"room"`
		TopicID  int64       `json:"topicId"`
		Steps    []struct {
			Frames   []json.RawMessage `json:"frames"`
			Messages string            `json:"messages"`
			Full     string            `json:"full"`
			Anchor   string            `json:"anchor"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	fx.Messages.room, fx.Full.room = fx.Room, fx.Room
	for name, m := range map[string]*relayModel{"messages": fx.Messages, "full": fx.Full} {
		if len(m.Topics) != 1 || m.Topics[0] != fx.TopicID {
			t.Fatalf("%s: 页模型应带 topics [%d], 是 %v", name, fx.TopicID, m.Topics)
		}
		if !m.verified() {
			t.Fatalf("%s: 取回时本地渲染应与 Hub 文本一致", name)
		}
	}
	page := func(m *relayModel) string { text, _ := m.render(); return text }
	for i, st := range fx.Steps {
		last := int64(0)
		for _, f := range st.Frames {
			var h struct {
				T      string            `json:"t"`
				Events []json.RawMessage `json:"events"`
				What   string            `json:"what"`
				Room   string            `json:"room"`
				Seq    int64             `json:"seq"`
				Topic  int64             `json:"topic"`
			}
			if err := json.Unmarshal(f, &h); err != nil {
				t.Fatal(err)
			}
			for _, m := range []*relayModel{fx.Messages, fx.Full} {
				switch h.T {
				case "ctx_stream":
					for _, raw := range h.Events {
						var e relayEventHead
						_ = json.Unmarshal(raw, &e)
						var msg ctxMsg
						if len(e.Msg) == 0 || json.Unmarshal(e.Msg, &msg) != nil {
							t.Fatalf("第 %d 条: 流事件应带 msg", i)
						}
						last = e.Seq
						if !m.owns(e.Room, e.TopicID) || !m.push(e.Seq, &msg) {
							t.Fatalf("第 %d 条: 议题里的应能补页", i)
						}
					}
				case "ctx_relay_dirty":
					var topic *int64
					if h.Topic > 0 {
						topic = &h.Topic
					}
					last = h.Seq
					if m.owns(h.Room, topic) {
						t.Fatalf("第 %d 条: 群流的 row 帧不占议题范围的窗口", i)
					}
				}
			}
		}
		if got := page(fx.Messages); got != st.Messages {
			t.Fatalf("第 %d 条补页后 limit=4 与 Hub 不同:\n--- 副本\n%.400s\n--- Hub\n%.400s", i, got, st.Messages)
		}
		if got := page(fx.Full); got != st.Full {
			t.Fatalf("第 %d 条补页后 limit=6 全文与 Hub 不同", i)
		}
		// 从全文页切: 另一个 limit, before 条数, anchor=<这条 seq> (议题范围: anchor 及之前最近 limit 条, 群流的 anchor 也行)
		if got, ok := derivePage(t, fx.Full, "/ctx/messages", "room="+fx.Room+"&limit=4&after=9"); !ok || got != st.Messages {
			t.Fatalf("第 %d 条后切出的 limit=4 应同 Hub: %v\n--- 副本\n%.300s\n--- Hub\n%.300s", i, ok, got, st.Messages)
		}
		if got, ok := derivePage(t, fx.Full, "/ctx/messages", "room="+fx.Room+"&before=4"); !ok || got != st.Messages {
			t.Fatalf("第 %d 条后 before=4 应同 limit=4", i)
		}
		q := "room=" + fx.Room + "&anchor=" + strconv.FormatInt(last, 10) + "&limit=3&max_chars=0"
		if got, ok := derivePage(t, fx.Full, "/ctx/messages", q); !ok || got != st.Anchor {
			t.Fatalf("第 %d 条后 %s 应同 Hub: %v\n--- 副本\n%.300s\n--- Hub\n%.300s", i, q, ok, got, st.Anchor)
		}
	}
	// 窗口满了 (6 条) 要更多切不出; anchor 之前不够数也切不出
	if _, ok := derivePage(t, fx.Full, "/ctx/messages", "room="+fx.Room+"&limit=10"); ok {
		t.Fatal("窗口满了还要更多, 应切不出")
	}
	if _, ok := derivePage(t, fx.Full, "/ctx/messages", "room="+fx.Room+"&anchor="+strconv.FormatInt(fx.Full.Window[1].Seq, 10)+"&limit=3"); ok {
		t.Fatal("anchor 之前窗口里不够数, 应切不出")
	}
}

// 议题范围的页: 别的议题, 群流的 (不带 topic), 别的群的都不占窗口; room+seq+topic 只在窗口里有这条时作废
func TestRelayTopicScopedOwns(t *testing.T) {
	m := &relayModel{Topics: []int64{7, 9}, room: "g", Limit: 3, Window: []relayWin{{Seq: 10}, {Seq: 11}}}
	seven, eight := int64(7), int64(8)
	if !m.owns("g", &seven) || m.owns("g", &eight) || m.owns("g", nil) || m.owns("h", &seven) {
		t.Fatal("owns 只认这个群里读得到的议题")
	}
	u := &relayUp{cache: map[string]relayCached{}, gone: map[string]string{}}
	u.cache["/ctx/messages?room=g"] = relayCached{status: 200, room: "g", model: m}
	u.dropExactLocked("room", "g", relayDirtyExact{Seq: 5, Topic: 7})
	if _, ok := u.cache["/ctx/messages?room=g"]; !ok {
		t.Fatal("窗口外的改动不作废")
	}
	u.dropExactLocked("room", "g", relayDirtyExact{Seq: 11, Topic: 7})
	if _, ok := u.cache["/ctx/messages?room=g"]; ok {
		t.Fatal("窗口里的这条改了应作废")
	}
}

// 端到端 (第四片): 议题范围令牌的群尾巴向 Hub 要页模型 (relay_model=2, 回应带 topics), 议题里的新消息按流补页不回 Hub,
// 群流的 row 帧 (不带 topic) 不动窗口也不作废, 另一个 limit 与 anchor 从窗口切
func TestRelayTopicScopedTailWithoutHub(t *testing.T) {
	raw, _ := os.ReadFile("testdata/relay-topics-1794.json")
	var fx struct {
		Full  json.RawMessage `json:"full"`
		Room  string          `json:"room"`
		Steps []struct {
			Frames   []json.RawMessage `json:"frames"`
			Messages string            `json:"messages"`
			Full     string            `json:"full"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	k := newRelayKit(t)
	k.hub.matchCore, k.hub.model = true, true
	k.hub.pages = map[string]string{"/api/v1/ctx/messages": `{"room":"1001","messages":[],"relay":` + string(fx.Full) + `}`}
	path := "/v1/aioa/ctx/messages?room=" + fx.Room + "&limit=6&max_chars=0"
	ch := k.goGet(path)
	ws := k.hub.nextConn(t)
	var m relayModel
	_ = json.Unmarshal(fx.Full, &m)
	if w := recv(t, ch); w.Header().Get(relayHeader) != "miss" || w.Body.String() != m.Text {
		t.Fatalf("第一次应 miss 且按文本回: %q", w.Body.String())
	}
	if why := k.hub.whyOf("/api/v1/ctx/messages?format=json&limit=6&max_chars=0&relay_model=2&room=" + fx.Room); why == "" {
		t.Fatalf("应向 Hub 要页模型 (relay_model=2): %v", k.hub.why)
	}
	base := k.hub.getCount()
	cursor := int64(1000)
	for i, st := range fx.Steps {
		for _, f := range st.Frames {
			var h map[string]any
			_ = json.Unmarshal(f, &h)
			if h["t"] == "ctx_stream" {
				cursor++
				h["cursor"], h["head"] = cursor, cursor
				evs := h["events"].([]any)
				evs[0].(map[string]any)["cursor"] = cursor
			}
			ws.send(t, h)
		}
		c := cursor
		waitFor(t, "补页", func() bool {
			u := k.up()
			u.mu.Lock()
			defer u.mu.Unlock()
			return u.evHead == c
		})
		time.Sleep(20 * time.Millisecond) // row 帧在流帧之后排着
		if w := k.get(path); w.Header().Get(relayHeader) != "hit" || w.Body.String() != st.Full {
			t.Fatalf("第 %d 条后应命中且与 Hub 相同: %s\n--- 副本\n%.300s\n--- Hub\n%.300s", i, w.Header().Get(relayHeader), w.Body.String(), st.Full)
		}
		if w := k.get("/v1/aioa/ctx/messages?room=" + fx.Room + "&limit=4"); w.Header().Get(relayHeader) != "hit" || w.Body.String() != st.Messages {
			t.Fatalf("第 %d 条后 limit=4 应从窗口切出且同 Hub: %s", i, w.Header().Get(relayHeader))
		}
	}
	if k.hub.getCount() != base {
		t.Fatalf("议题里的新消息补页, 群流的 row 帧都不该回 Hub: %d -> %d", base, k.hub.getCount())
	}
}

// 议题详情 json (第四片): 页模型回应去掉 relay 与 Hub 不带 relay_model 的 json 回应逐字节相同 (样本由 Hub 测试断言过)
func TestRelayStripRelay(t *testing.T) {
	raw, _ := os.ReadFile("testdata/relay-topics-1794.json")
	var fx struct {
		TopicBody string `json:"topicBody"`
		TopicJSON string `json:"topicJson"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil || fx.TopicBody == "" {
		t.Fatal("样本缺 topicBody", err)
	}
	if got, ok := relayStripRelay([]byte(fx.TopicBody)); !ok || string(got) != fx.TopicJSON {
		t.Fatalf("去掉 relay 应同 Hub json: %v\n%.300s\n%.300s", ok, got, fx.TopicJSON)
	}
	for _, bad := range []string{`{"relay":{}}`, `{"relay":{},"messages":[]}`, `{"messages":[]}`, `[1]`, `{"a":1,"relay":`} {
		if _, ok := relayStripRelay([]byte(bad)); ok {
			t.Fatalf("%s 不该去", bad)
		}
	}
	if got, ok := relayStripRelay([]byte(`{"topic":{"a":"relay"},"messages":[1], "relay" : {"x":[1,2]} }`)); !ok || string(got) != `{"topic":{"a":"relay"},"messages":[1]}` {
		t.Fatalf("空白: %q", got)
	}
}

// 端到端: 议题详情先文本读, 同 limit 同 max_chars 的 json 读从没补过页的页模型答 (不回 Hub); 议题里来了新消息后 json 回 Hub, 文本照旧补页命中;
// 先 json 读的也存页模型, 文本读从它切, 补页后 json 键回 Hub
func TestRelayTopicJSONFromModel(t *testing.T) {
	raw, _ := os.ReadFile("testdata/relay-topics-1794.json")
	var fx struct {
		TopicBody string `json:"topicBody"`
		TopicJSON string `json:"topicJson"`
		TopicID   int64  `json:"topicId"`
		Room      string `json:"room"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Relay *relayModel `json:"relay"`
	}
	_ = json.Unmarshal([]byte(fx.TopicBody), &body)
	id := strconv.FormatInt(fx.TopicID, 10)
	text := body.Relay.Prefix + body.Relay.Text
	newMsg := func(seq int64) map[string]any {
		return map[string]any{"seq": seq, "ts": int64(1798315189103), "room": fx.Room, "from": "user:u_b", "name": "u_b", "text": "新的"}
	}
	for _, jsonFirst := range []bool{false, true} {
		k := newRelayKit(t)
		k.hub.matchCore, k.hub.model = true, true
		k.hub.topicRoom = fx.Room
		k.hub.pages = map[string]string{"/api/v1/ctx/topics/" + id: fx.TopicBody}
		tpath := "/v1/aioa/ctx/topics/" + id + "?limit=3&max_chars=0"
		jpath := tpath + "&format=json"
		first, second := tpath, jpath
		if jsonFirst {
			first, second = jpath, tpath
		}
		ch := k.goGet(first)
		ws := k.hub.nextConn(t)
		w := recv(t, ch)
		want := map[string]string{tpath: text, jpath: fx.TopicJSON}
		if w.Header().Get(relayHeader) != "miss" || w.Body.String() != want[first] {
			t.Fatalf("json 先=%v: 第一次应 miss 且回 %s 的形状: %.200q", jsonFirst, first, w.Body.String())
		}
		base := k.hub.getCount()
		if w := k.get(second); w.Header().Get(relayHeader) != "hit" || w.Body.String() != want[second] {
			t.Fatalf("json 先=%v: %s 应从页模型答: %s %.200q", jsonFirst, second, w.Header().Get(relayHeader), w.Body.String())
		}
		if strings.Contains(k.get(jpath).Header().Get("Content-Type"), "text/plain") {
			t.Fatal("json 读回 json")
		}
		if k.hub.getCount() != base {
			t.Fatal("不该回 Hub")
		}
		last := body.Relay.Window[len(body.Relay.Window)-1].Seq
		ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 5000, "head": 5000, "events": []any{map[string]any{"cursor": 5000, "seq": last + 100, "room": fx.Room, "topicId": fx.TopicID, "text": "新的", "msg": newMsg(last + 100)}}})
		waitFor(t, "补页", func() bool {
			u := k.up()
			u.mu.Lock()
			defer u.mu.Unlock()
			return u.evHead == 5000
		})
		if w := k.get(tpath); w.Header().Get(relayHeader) != "hit" || !strings.Contains(w.Body.String(), "新的") {
			t.Fatalf("json 先=%v: 补页后文本读照旧命中: %s", jsonFirst, w.Header().Get(relayHeader))
		}
		if k.hub.getCount() != base {
			t.Fatal("补页后文本读不该回 Hub")
		}
		if w := k.get(jpath); w.Header().Get(relayHeader) != "miss" {
			t.Fatalf("json 先=%v: 补过页的 json 读应回 Hub (条数与参与者变了)", jsonFirst)
		}
	}
}
