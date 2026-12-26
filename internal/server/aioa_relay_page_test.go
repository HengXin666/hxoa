package server

import (
	"encoding/json"
	"os"
	"testing"
)

// HX-AIOA #1794: 对拍样本由 HX-AIOA server/test/ctx-relay.test.ts 生成 (RELAY_FIXTURE=...): Hub 的页模型, 之后每条新消息流里的 msg,
// 与 Hub 此刻的议题页 / 群尾巴文本; 副本按页补后的渲染要与 Hub 逐字节相同。
func TestRelayPageModelMatchesHub(t *testing.T) {
	raw, err := os.ReadFile("testdata/relay-model-1794.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Topic    *relayModel `json:"topic"`
		TopicID  int64       `json:"topicId"`
		Messages *relayModel `json:"messages"`
		Full     *relayModel `json:"full"`
		Room     string      `json:"room"`
		Steps    []struct {
			Msg      *ctxMsg `json:"msg"`
			InTopic  bool    `json:"inTopic"`
			Topic    string  `json:"topic"`
			Messages string  `json:"messages"`
			Full     string  `json:"full"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	fx.Topic.topic = fx.TopicID
	fx.Messages.room, fx.Full.room = fx.Room, fx.Room
	for name, m := range map[string]*relayModel{"topic": fx.Topic, "messages": fx.Messages, "full": fx.Full} {
		if !m.verified() {
			t.Fatalf("%s: 取回时本地渲染应与 Hub 文本一致", name)
		}
	}
	page := func(m *relayModel) string { text, _ := m.render(); return m.Prefix + text }
	for i, st := range fx.Steps {
		var topic *int64
		if st.InTopic {
			topic = &fx.TopicID
		}
		for name, c := range map[string]struct {
			m    *relayModel
			want string
		}{"topic": {fx.Topic, st.Topic}, "messages": {fx.Messages, st.Messages}, "full": {fx.Full, st.Full}} {
			if c.m.owns(st.Msg.Room, topic) && !c.m.push(st.Msg.Seq, st.Msg) {
				t.Fatalf("第 %d 条 %s: 应能补页", i, name)
			}
			if got := page(c.m); got != c.want {
				t.Fatalf("第 %d 条 %s 补页后与 Hub 不同:\n--- 副本\n%.400s\n--- Hub\n%.400s", i, name, got, c.want)
			}
		}
	}
}

func TestRelayRenderJSSemantics(t *testing.T) {
	if got := oneLine("\u3000 a \n\t b\u00a0 "); got != "a b" {
		t.Fatalf("oneLine: %q", got)
	}
	if got := ctxClip("一二三四", 2); got != "一二…" {
		t.Fatalf("ctxClip: %q", got)
	}
	if utf16Len("a😀") != 3 {
		t.Fatal("utf16Len 按 JS length")
	}
	n := &ctxNames{byFrom: map[string]string{}, count: map[string]int{}}
	if a, b, c := n.of("u1", "小明"), n.of("u2", "小明"), n.of("u1", "小明"); a != "小明" || b != "小明#2" || c != "小明" {
		t.Fatalf("同名去重: %s %s %s", a, b, c)
	}
}

// HX-AIOA #1794: 随机对拍 (HX-AIOA protocol renderCtx 跑 300 组: 同名去重, 引用, 转发, 附件, 撤回, 跨群跨天, 空白, emoji, 各种 maxChars 与 budget)
func TestRelayRenderMatchesProtocol(t *testing.T) {
	raw, err := os.ReadFile("testdata/relay-render-1794.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Msgs     []*ctxMsg `json:"msgs"`
		MaxChars int       `json:"maxChars"`
		Budget   int       `json:"budget"`
		Text     string    `json:"text"`
		Cursor   *int64    `json:"cursor"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		text, cur := renderCtx(c.Msgs, c.MaxChars, c.Budget, 480)
		if text != c.Text || (cur == nil) != (c.Cursor == nil) || (cur != nil && *cur != *c.Cursor) {
			t.Fatalf("第 %d 组不同:\n--- 副本\n%s\n--- protocol\n%s", i, text, c.Text)
		}
	}
}

// HX-AIOA #1794 端到端: 副本向 Hub 要页模型, 按文本回给 CLI; 群里新消息按流里的 msg 补页 (不回 Hub), 看不到的一行挪窗口, 原地改的旧条作废
func TestRelayPageModelPatchesWithoutHub(t *testing.T) {
	raw, _ := os.ReadFile("testdata/relay-model-1794.json")
	var fx struct {
		Messages json.RawMessage `json:"messages"`
		Room     string          `json:"room"`
		Steps    []struct {
			Msg      json.RawMessage `json:"msg"`
			InTopic  bool            `json:"inTopic"`
			Messages string          `json:"messages"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	k := newRelayKit(t)
	k.hub.matchCore, k.hub.model = true, true
	k.hub.pages = map[string]string{"/api/v1/ctx/messages": `{"room":"1001","messages":[],"relay":` + string(fx.Messages) + `}`}
	path := "/v1/aioa/ctx/messages?room=" + fx.Room + "&limit=4"
	ch := k.goGet(path)
	ws := k.hub.nextConn(t)
	var m relayModel
	_ = json.Unmarshal(fx.Messages, &m)
	w := recv(t, ch)
	if w.Header().Get(relayHeader) != "miss" || w.Body.String() != m.Text || w.Header().Get("Content-Type") != relayTextPlain {
		t.Fatalf("第一次应 miss 且按文本回: %v %q", w.Header(), w.Body.String())
	}
	if why := k.hub.whyOf("/api/v1/ctx/messages?format=json&limit=4&relay_model=2&room=" + fx.Room); why == "" {
		t.Fatalf("应向 Hub 要页模型: %v", k.hub.why)
	}
	base := k.hub.getCount()
	cursor := int64(1000)
	for i, st := range fx.Steps {
		var head struct {
			Seq  int64  `json:"seq"`
			Room string `json:"room"`
		}
		_ = json.Unmarshal(st.Msg, &head)
		cursor++
		ev := map[string]any{"cursor": cursor, "seq": head.Seq, "room": head.Room, "text": "x", "msg": json.RawMessage(st.Msg)}
		if st.InTopic {
			ev["topicId"] = 1
		}
		ws.send(t, map[string]any{"t": "ctx_stream", "cursor": cursor, "head": cursor, "events": []any{ev}})
		want := st.Messages
		waitFor(t, "补页", func() bool {
			u := k.up()
			u.mu.Lock()
			defer u.mu.Unlock()
			return u.evHead == cursor
		})
		if w := k.get(path); w.Header().Get(relayHeader) != "hit" || w.Body.String() != want {
			t.Fatalf("第 %d 条后应命中且与 Hub 文本相同: %s\n--- 副本\n%.300s\n--- Hub\n%.300s", i, w.Header().Get(relayHeader), w.Body.String(), want)
		}
	}
	if k.hub.getCount() != base {
		t.Fatalf("新消息补页不该回 Hub: %d -> %d", base, k.hub.getCount())
	}
	// 看不到的一行: 挪窗口, 仍命中
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "row", "room": fx.Room, "seq": 9000, "ts": 1})
	waitFor(t, "挪窗口", func() bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		c, ok := u.cache["/ctx/messages?room="+fx.Room+"&limit=4"]
		return ok && c.model != nil && c.model.Window[len(c.model.Window)-1].Seq == 9000
	})
	if w := k.get(path); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("看不到的一行只挪窗口")
	}
	// 原地改的旧条 (seq 不比窗口新): 作废
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "row", "room": fx.Room, "seq": 5, "ts": 2})
	waitFor(t, "作废", func() bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		_, ok := u.cache["/ctx/messages?room="+fx.Room+"&limit=4"]
		return !ok
	})
}
