package server

import (
	"encoding/json"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
)

type relayFixture1794 struct {
	Topic    json.RawMessage `json:"topic"`
	TopicID  int64           `json:"topicId"`
	Messages json.RawMessage `json:"messages"`
	Full     json.RawMessage `json:"full"`
	Room     string          `json:"room"`
	Steps    []struct {
		Msg      json.RawMessage `json:"msg"`
		InTopic  bool            `json:"inTopic"`
		Topic    string          `json:"topic"`
		Messages string          `json:"messages"`
		Full     string          `json:"full"`
	} `json:"steps"`
}

func loadFixture1794(t *testing.T) relayFixture1794 {
	t.Helper()
	raw, err := os.ReadFile("testdata/relay-model-1794.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx relayFixture1794
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func modelOf(t *testing.T, raw json.RawMessage) *relayModel {
	t.Helper()
	var m relayModel
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return &m
}

func derivePage(t *testing.T, m *relayModel, sub, query string) (string, bool) {
	t.Helper()
	q, _ := url.ParseQuery(query)
	r, ok := parseRelayPageReq(sub, q)
	if !ok {
		t.Fatalf("%s?%s 应能解析", sub, query)
	}
	win, ok := m.slice(r)
	if !ok {
		return "", false
	}
	var msgs []*ctxMsg
	for _, w := range win {
		if w.M != nil {
			msgs = append(msgs, w.M)
		}
	}
	tz := 480
	if m.Tz != nil {
		tz = *m.Tz
	}
	text, _ := renderCtx(msgs, r.maxChars, m.Budget, tz)
	return m.Prefix + text, true
}

// HX-AIOA #1794 第三片 对拍: 群尾巴 limit=6 全文 (max_chars=0) 的页模型切出 limit=4 默认截断 (500) 的一页, 每条新消息后都与 Hub 的 limit=4 页逐字节相同。
func TestRelayDeriveMatchesHubPage(t *testing.T) {
	fx := loadFixture1794(t)
	full := modelOf(t, fx.Full)
	full.room = fx.Room
	if !full.verified() {
		t.Fatal("取回时应一致")
	}
	var m4 relayModel
	_ = json.Unmarshal(fx.Messages, &m4)
	if got, ok := derivePage(t, full, "/ctx/messages", "room="+fx.Room+"&limit=4"); !ok || got != m4.Text {
		t.Fatalf("开头切出的 limit=4 应同 Hub: %v\n%q\n%q", ok, got, m4.Text)
	}
	for i, st := range fx.Steps {
		var msg ctxMsg
		_ = json.Unmarshal(st.Msg, &msg)
		if !st.InTopic && !full.push(msg.Seq, &msg) {
			t.Fatalf("第 %d 条应补进", i)
		}
		got, ok := derivePage(t, full, "/ctx/messages", "room="+fx.Room+"&limit=4&after=99")
		if !ok || got != st.Messages {
			t.Fatalf("第 %d 条后切出的 limit=4 应同 Hub: %v\n--- 副本\n%.300s\n--- Hub\n%.300s", i, ok, got, st.Messages)
		}
		// before=4 (条数) 同 limit=4
		if got, ok := derivePage(t, full, "/ctx/messages", "room="+fx.Room+"&before=4"); !ok || got != st.Messages {
			t.Fatalf("第 %d 条后 before=4 应同 limit=4", i)
		}
		if got, ok := derivePage(t, full, "/ctx/messages", "room="+fx.Room+"&limit=6&max_chars=0"); !ok || got != st.Full {
			t.Fatalf("第 %d 条后同形状应同 Hub", i)
		}
	}
	// 窗口满了 (6 条) 就不再是整群: 要 10 条切不出
	if _, ok := derivePage(t, full, "/ctx/messages", "room="+fx.Room+"&limit=10"); ok {
		t.Fatal("窗口满了还要更多, 应切不出")
	}
}

// 议题详情: 窗口里够数才切 (另一个 limit, 窗口里 before=<seq> 的更早一页)
func TestRelayDeriveTopicPage(t *testing.T) {
	fx := loadFixture1794(t)
	tm := modelOf(t, fx.Topic)
	tm.topic = fx.TopicID
	if !tm.verified() {
		t.Fatal("取回时应一致")
	}
	sub := "/ctx/topics/1"
	page := func(msgs ...*ctxMsg) string {
		text, _ := renderCtx(msgs, 500, tm.Budget, 480)
		return tm.Prefix + text
	}
	w := tm.Window
	if got, ok := derivePage(t, tm, sub, "limit=1"); !ok || got != page(w[len(w)-1].M) {
		t.Fatalf("limit=1 应切出最后一条: %v %q", ok, got)
	}
	if got, ok := derivePage(t, tm, sub, "before=3&limit=1"); !ok || got != page(w[0].M) {
		t.Fatalf("before=3 应切出 #2: %v %q", ok, got)
	}
	if _, ok := derivePage(t, tm, sub, "limit=3"); ok {
		t.Fatal("议题窗口不够数 (撤回的不进窗口, 判不了到头) 应切不出")
	}
	if got, ok := derivePage(t, tm, sub, "limit=2"); !ok || got != page(w[0].M, w[1].M) {
		t.Fatal("limit=2 正好够")
	}
}

func TestRelayDeriveParse(t *testing.T) {
	for _, c := range []struct {
		raw string
		n   int64
		ok  bool
	}{{"12", 12, true}, {" 7x", 7, true}, {"+5", 5, true}, {"-3", -3, true}, {"", 0, false}, {"abc", 0, false}, {"1e3", 1, true}, {"1234567890123456", 0, false}} {
		if n, ok := jsParseInt(c.raw); n != c.n || ok != c.ok {
			t.Fatalf("jsParseInt(%q) = %d %v", c.raw, n, ok)
		}
	}
	bad := []string{"room=1&format=json", "room=1&x=1", "room=1&anchor=2026-12-26", "room=1&anchor=", "room=1&limit=1&limit=2", "limit=3", "room=1&before=0", "room=1&max_chars=99999999999999999"}
	for _, s := range bad {
		q, _ := url.ParseQuery(s)
		if _, ok := parseRelayPageReq("/ctx/messages", q); ok {
			t.Fatalf("%s 不该能切", s)
		}
	}
	q, _ := url.ParseQuery("room=1&anchor=10&limit=7&max_chars=-1&format=text")
	r, ok := parseRelayPageReq("/ctx/messages", q)
	if !ok || r.newest || r.anchor != 10 || r.b != 3 || r.f != 3 || r.maxChars != ctxDefaultMax {
		t.Fatalf("anchor 默认前后各半: %+v", r)
	}
	q, _ = url.ParseQuery("room=1&anchor=10&before=2")
	if r, _ := parseRelayPageReq("/ctx/messages", q); r.b != 2 || r.f != 0 {
		t.Fatalf("给了 before 没给 after: after 是 0: %+v", r)
	}
	q, _ = url.ParseQuery("room=1&limit=999&max_chars=9000")
	if r, _ := parseRelayPageReq("/ctx/messages", q); r.n != ctxMaxLimit || r.maxChars != ctxMaxCharsCap {
		t.Fatalf("上限: %+v", r)
	}
	q, _ = url.ParseQuery("before=0&limit=0")
	if r, ok := parseRelayPageReq("/ctx/topics/5", q); !ok || !r.newest || r.n != topicPageDefault || r.topic != 5 {
		t.Fatalf("议题 before=0 是最新一页, limit=0 是默认: %+v", r)
	}
	// Hub 忽略最新一页的 after, before 是条数: 换成给页模型的形状
	mq, ok := relayModelQuery("/ctx/messages", map[string][]string{"room": {"1"}, "before": {"20"}, "after": {"9"}, "limit": {"5"}, "format": {"text"}})
	if !ok || mq != "format=json&limit=20&relay_model=1&room=1" {
		t.Fatalf("before/after 换形状: %v %s", ok, mq)
	}
	if _, ok := relayModelQuery("/ctx/messages", map[string][]string{"room": {"1"}, "before": {"0"}}); ok {
		t.Fatal("before=0 是 0 条, 不换")
	}
}

// 端到端: 存了一页群尾巴页模型后, 别的形状不再回 Hub; 窗口不够或 task 不同照旧回 Hub 并细分原因; 改的旧条不在窗口里不作废
func TestRelayDeriveWithoutHub(t *testing.T) {
	fx := loadFixture1794(t)
	k := newRelayKit(t)
	k.hub.matchCore, k.hub.model = true, true
	k.hub.pages = map[string]string{"/api/v1/ctx/messages": `{"room":"1001","messages":[],"relay":` + string(fx.Full) + `}`}
	src := "/v1/aioa/ctx/messages?room=" + fx.Room + "&limit=6&max_chars=0"
	ch := k.goGet(src)
	ws := k.hub.nextConn(t)
	if w := recv(t, ch); w.Header().Get(relayHeader) != "miss" {
		t.Fatal("第一次应 miss")
	}
	base := k.hub.getCount()
	m4 := modelOf(t, fx.Messages)
	for _, p := range []string{"&limit=4", "&limit=4&after=123", "&before=4", "&limit=4&format=text"} {
		w := k.get("/v1/aioa/ctx/messages?room=" + fx.Room + p)
		if w.Header().Get(relayHeader) != "hit" || w.Body.String() != m4.Text || w.Header().Get("Content-Type") != relayTextPlain {
			t.Fatalf("%s 应从窗口切出且同 Hub: %s %q", p, w.Header().Get(relayHeader), w.Body.String())
		}
	}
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
		waitFor(t, "补页", func() bool {
			u := k.up()
			u.mu.Lock()
			defer u.mu.Unlock()
			return u.evHead == cursor
		})
		w := k.get("/v1/aioa/ctx/messages?room=" + fx.Room + "&limit=4")
		if w.Header().Get(relayHeader) != "hit" || w.Body.String() != st.Messages {
			t.Fatalf("第 %d 条后 limit=4 应切出且同 Hub:\n%.300s\n%.300s", i, w.Body.String(), st.Messages)
		}
		if c := w.Header().Get("X-Ctx-Cursor"); strings.HasPrefix(st.Messages, ctxEllipsis) == (c == "") {
			t.Fatalf("第 %d 条后续读头: %q", i, c)
		}
	}
	// anchor=<seq> 在窗口里: 前 1 条与它
	u := k.up()
	u.mu.Lock()
	var win []relayWin
	for key, c := range u.cache {
		if strings.HasPrefix(key, "/ctx/messages?") {
			win = c.model.Window
		}
	}
	u.mu.Unlock()
	a := win[len(win)-2]
	w := k.get("/v1/aioa/ctx/messages?room=" + fx.Room + "&anchor=" + strconv.FormatInt(a.Seq, 10) + "&before=1&after=0")
	want, _ := renderCtx([]*ctxMsg{win[len(win)-3].M, a.M}, 500, 24000, 480)
	if w.Header().Get(relayHeader) != "hit" || w.Body.String() != want {
		t.Fatalf("anchor 前后应切出: %s %q", w.Header().Get(relayHeader), w.Body.String())
	}
	if k.hub.getCount() != base {
		t.Fatalf("切得出的都不该回 Hub: %d -> %d", base, k.hub.getCount())
	}
	// 窗口满了要更多: 回 Hub, 记 new_wide; 别的 task: 记 new_task
	k.get("/v1/aioa/ctx/messages?room=" + fx.Room + "&limit=10")
	if why := k.hub.whyOf("/api/v1/ctx/messages?format=json&limit=10&relay_model=1&room=" + fx.Room); why != "miss_new_wide" {
		t.Fatalf("窗口不够应记 miss_new_wide: %q %v", why, k.hub.why)
	}
	k.get("/v1/aioa/ctx/messages?room=" + fx.Room + "&limit=3&task=9")
	if why := k.hub.whyOf("/api/v1/ctx/messages?format=json&limit=3&relay_model=1&room=" + fx.Room + "&task=9"); why != "miss_new_task" {
		t.Fatalf("别的 task 应记 miss_new_task: %q %v", why, k.hub.why)
	}
	// 群里窗口外的旧条原地改 (议题卡等): 不作废; 窗口里的: 作废
	for _, w := range win {
		if w.Seq == 3 {
			t.Fatal("#3 (议题里的旧条) 不该在群尾巴窗口里")
		}
	}
	u.mu.Lock()
	seq0 := u.dropSeq
	u.mu.Unlock()
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "room", "room": fx.Room, "seq": 3, "ts": 3})
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "row", "room": "other", "ts": 4})
	waitFor(t, "帧处理完", func() bool {
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.dropSeq >= seq0+2
	})
	if w := k.get(src); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("窗口外的旧条改了不该作废")
	}
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "room", "room": fx.Room, "seq": a.Seq, "ts": 5})
	waitFor(t, "作废", func() bool {
		u := k.up()
		u.mu.Lock()
		defer u.mu.Unlock()
		_, ok := u.cache["/ctx/messages?room="+fx.Room+"&limit=6&max_chars=0"]
		return !ok
	})
}
