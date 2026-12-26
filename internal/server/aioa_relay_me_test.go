package server

import (
	"strings"
	"testing"
)

// HX-AIOA #1721: ctx/me 第一次去 Hub 取, 之后命中; 命中时顶层 head 补成副本见过的最新游标, 其余字节原样; dirty me 与 scope 作废。
func TestRelayMeHitPatchHeadAndDirty(t *testing.T) {
	k := newRelayKit(t)
	const path = "/v1/aioa/ctx/me"
	ch := k.goGet(path)
	ws := k.hub.nextConn(t)
	if w := recv(t, ch); w.Code != 200 || w.Header().Get(relayHeader) != "miss" || !strings.Contains(w.Body.String(), `"head": 5`) {
		t.Fatalf("第一次应 miss 原样转 Hub: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	base := k.hub.getCount()
	if w := k.get(path); w.Header().Get(relayHeader) != "hit" || w.Body.String() != `{"id":"ctx_t","scope":{"kind":"room","head":1},"head": 5,"n":1,"cli":"0.9.54"}` {
		t.Fatalf("第二次应命中且字节原样: %v %s", w.Header(), w.Body.String())
	}
	ws.send(t, map[string]any{"t": "ctx_stream", "cursor": 9, "head": 9, "events": []any{map[string]any{"cursor": 9, "room": "1001", "text": "hi"}}})
	waitFor(t, "流游标推到 9", func() bool { u := k.up(); u.mu.Lock(); defer u.mu.Unlock(); return u.evHead == 9 })
	if w := k.get(path); w.Header().Get(relayHeader) != "hit" || w.Body.String() != `{"id":"ctx_t","scope":{"kind":"room","head":1},"head": 9,"n":1,"cli":"0.9.54"}` {
		t.Fatalf("新消息不作废 ctx/me, 只补顶层 head: %s", w.Body.String())
	}
	ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": "topics", "room": "1001", "ts": 1})
	if w := k.get(path); w.Header().Get(relayHeader) != "hit" {
		t.Fatal("别的 dirty 不作废 ctx/me")
	}
	if k.hub.getCount() != base {
		t.Fatal("命中时不该打 Hub")
	}
	for i, what := range []string{"me", "scope"} {
		ws.send(t, map[string]any{"t": "ctx_relay_dirty", "what": what, "ts": 2})
		waitFor(t, "dirty "+what+" 作废 ctx/me", func() bool {
			u := k.up()
			u.mu.Lock()
			defer u.mu.Unlock()
			_, ok := u.cache[relayMePath+"?"]
			return !ok
		})
		w := k.get(path)
		if w.Header().Get(relayHeader) != "miss" || !strings.HasPrefix(k.hub.whyOf("/api/v1/ctx/me?"), "miss_dirty_") || k.hub.getCount() != base+i+1 {
			t.Fatalf("dirty %s 后应重取一次: %v why=%s", what, w.Header(), k.hub.whyOf("/api/v1/ctx/me?"))
		}
	}
}

func TestRelayPatchHead(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"head":3,"x":{"head":1}}`, `{"head":7,"x":{"head":1}}`},
		{`{"x":{"head":1},"head" : 3 }`, `{"x":{"head":1},"head" : 7 }`},
		{`{"head":9}`, `{"head":9}`},
		{`{"x":1}`, `{"x":1}`},
		{`[1]`, `[1]`},
		{`not json`, `not json`},
	} {
		if got := string(relayPatchHead([]byte(c.in), 7)); got != c.want {
			t.Fatalf("%s -> %s, 应 %s", c.in, got, c.want)
		}
	}
}
