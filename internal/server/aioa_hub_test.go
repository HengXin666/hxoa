package server

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// 假 Hub: relay 流 WS (服务端握手与帧) + 计数的 /api/v1/ctx/* GET, 不走网络之外的东西。

const relayTestTok = "hxc_test_relay_token"

type fakeHubWS struct {
	c     net.Conn
	br    *bufio.Reader
	mu    sync.Mutex
	query string
	auth  string
}

func (f *fakeHubWS) send(t *testing.T, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.c.Write(wsEncodeFrame(true, wsOpText, b, false)); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeHubWS) close(code int) {
	p := make([]byte, 2)
	binary.BigEndian.PutUint16(p, uint16(code))
	f.mu.Lock()
	f.c.Write(wsEncodeFrame(true, wsOpClose, p, false))
	f.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	f.c.Close()
}

type fakeHub struct {
	srv         *httptest.Server
	mu          sync.Mutex
	gets        map[string]int
	total       int
	reject      int
	helloCursor int64
	heartbeatS  int
	pings       int
	unmasked    int
	conns       chan *fakeHubWS
	matchCore   bool              // hello 的 matchCore
	noListen    bool              // hello 带 listen: false
	searchScan  string            // /ctx/search 回应的 X-Ctx-Search-Scan
	searchLanes string            // X-Ctx-Search-Lanes
	searchNotes string            // X-Ctx-Search-Notes
	ups         []string          // hxoad 发上来的业务帧 (ctx_relay_read)
	topicRoom   string            // /ctx/topics/<n> 与 turn / thread / bundle 回应的 X-Ctx-Room
	readUntil   string            // 议题与群尾巴回应的 X-Ctx-Read-Until
	readNotes   string            // X-Ctx-Read-Notes
	why         map[string]string // 每个路径最后一次的 X-Aioa-Relay-Fallback
	ua          string
	held        chan struct{}     // 非空时读接口先往这里报到, 再等 hold 放行 (测在途期间来帧)
	hold        chan struct{}
	status      int               // 非 0 时读接口回这个状态码
	model       bool              // hello 带 model (HX-AIOA #1794)
	pages       map[string]string // 带 relay_model=2 时按路径回的 json 页模型
	helloExtra  map[string]any    // hello 多带的键 (HX-AIOA #1837 ops / opCore)
}

func newFakeHub(t *testing.T) *fakeHub {
	h := &fakeHub{gets: map[string]int{}, why: map[string]string{}, conns: make(chan *fakeHubWS, 8), helloCursor: 5, heartbeatS: 30}
	h.srv = httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeHub) serve(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/api/v1/ctx/") {
		w.WriteHeader(200) // 推送心跳等
		return
	}
	if r.URL.Path == "/api/v1/ctx/stream" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		h.upgrade(w, r)
		return
	}
	h.mu.Lock()
	h.total++
	key := r.URL.Path + "?" + r.URL.RawQuery
	h.gets[key]++
	n := h.gets[key]
	rej := h.reject
	h.why[key] = r.Header.Get("X-Aioa-Relay-Fallback")
	h.ua = r.Header.Get("User-Agent")
	scan, room, lanes, notes, until, rnotes := h.searchScan, h.topicRoom, h.searchLanes, h.searchNotes, h.readUntil, h.readNotes
	held, hold, status := h.held, h.hold, h.status
	h.mu.Unlock()
	if held != nil {
		held <- struct{}{}
		<-hold
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	h.mu.Lock()
	page, hasPage := h.pages[r.URL.Path]
	h.mu.Unlock()
	if hasPage && r.URL.Query().Get("relay_model") == "2" && r.URL.Query().Get("format") == "json" {
		if room != "" {
			w.Header().Set("X-Ctx-Room", room)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fmt.Fprint(w, page)
		return
	}
	if rej != 0 || r.Header.Get("Authorization") != "Bearer "+relayTestTok {
		w.WriteHeader(401)
		return
	}
	if r.URL.Path == "/api/v1/ctx/search" && scan != "" {
		w.Header().Set("X-Ctx-Search-Scan", scan)
		if lanes != "" {
			w.Header().Set("X-Ctx-Search-Lanes", lanes)
		}
		if notes != "" {
			w.Header().Set("X-Ctx-Search-Notes", notes)
		}
		w.Header().Set("X-Ctx-Cursor", "42")
	}
	if (strings.HasPrefix(r.URL.Path, "/api/v1/ctx/topics/") || relayItemPath.MatchString(strings.TrimPrefix(r.URL.Path, "/api/v1"))) && room != "" {
		w.Header().Set("X-Ctx-Room", room)
	}
	if r.URL.Path != "/api/v1/ctx/search" && until != "" {
		w.Header().Set("X-Ctx-Read-Until", until)
		if rnotes != "" {
			w.Header().Set("X-Ctx-Read-Notes", rnotes)
		}
	}
	if r.URL.Path == "/api/v1/ctx/me" {
		// 原样字节: 顶层 head 之外还有同名嵌套键, 补新只能改顶层那个
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fmt.Fprintf(w, `{"id":"ctx_t","scope":{"kind":"room","head":1},"head": 5,"n":%d,"cli":"0.9.54"}`, n)
		return
	}
	writeJSON(w, 200, map[string]any{"path": key, "n": n})
}

func (h *fakeHub) upgrade(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	rej, cur, hb, mc, nl, md, ex := h.reject, h.helloCursor, h.heartbeatS, h.matchCore, h.noListen, h.model, h.helloExtra
	h.mu.Unlock()
	if rej != 0 {
		w.WriteHeader(rej)
		return
	}
	hj, _ := w.(http.Hijacker)
	c, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		wsAcceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n")
	brw.Flush()
	f := &fakeHubWS{c: c, br: brw.Reader, query: r.URL.RawQuery, auth: r.Header.Get("Authorization")}
	go h.readLoop(f)
	f.mu.Lock()
	hello := map[string]any{"t": "ctx_stream_hello", "cursor": cur, "head": cur, "filter": map[string]any{}, "heartbeatS": hb, "relay": true, "matchCore": mc}
	if nl {
		hello["listen"] = false
	}
	if md {
		hello["model"] = true
	}
	for k, v := range ex {
		hello[k] = v
	}
	b, _ := json.Marshal(hello)
	c.Write(wsEncodeFrame(true, wsOpText, b, false))
	f.mu.Unlock()
	h.conns <- f
}

// readLoop 读客户端帧: 要求都带掩码, PING_TEXT 回 PONG_TEXT。
func (h *fakeHub) readLoop(f *fakeHubWS) {
	for {
		peek, err := f.br.Peek(2)
		if err != nil {
			return
		}
		masked := peek[1]&0x80 != 0
		_, op, p, err := wsReadFrame(f.br)
		if err != nil {
			return
		}
		h.mu.Lock()
		if !masked {
			h.unmasked++
		}
		if op == wsOpText && string(p) == relayPingText {
			h.pings++
		} else if op == wsOpText {
			h.ups = append(h.ups, string(p))
		}
		h.mu.Unlock()
		if op == wsOpText && string(p) == relayPingText {
			f.mu.Lock()
			f.c.Write(wsEncodeFrame(true, wsOpText, []byte("pong"), false))
			f.mu.Unlock()
		}
		if op == wsOpClose {
			return
		}
	}
}

func (h *fakeHub) whyOf(key string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.why[key]
}

func (h *fakeHub) getCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.total
}

func (h *fakeHub) nextConn(t *testing.T) *fakeHubWS {
	t.Helper()
	select {
	case c := <-h.conns:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("hxoad 没连上假 Hub 的 relay 流")
		return nil
	}
}

// relayKit: 一台登记了假 Hub 的 hxoad。
type relayKit struct {
	s   *Server
	h   http.Handler
	hub *fakeHub
}

func newRelayKit(t *testing.T) *relayKit {
	t.Helper()
	s, _ := remoteServer(t)
	hub := newFakeHub(t)
	if _, err := s.Store.SetPush(PushConfig{URL: hub.srv.URL + "/api/v1/hxoa/c1/push", Secret: "0123456789abcdef-push"}); err != nil {
		t.Fatal(err)
	}
	k := &relayKit{s: s, h: s.AgentHandler(), hub: hub}
	t.Cleanup(func() {
		s.aioa.mu.Lock()
		ups := s.aioa.ups
		s.aioa.mu.Unlock()
		for _, u := range ups {
			s.aioa.drop(u, false)
		}
	})
	return k
}

func (k *relayKit) get(path string) *httptest.ResponseRecorder {
	return k.getTok(path, relayTestTok)
}

func (k *relayKit) getTok(path, tok string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	w := httptest.NewRecorder()
	k.h.ServeHTTP(w, r)
	return w
}

// goGet 在后台发请求 (会挂起的 listen / stream)。
func (k *relayKit) goGet(path string) chan *httptest.ResponseRecorder {
	ch := make(chan *httptest.ResponseRecorder, 1)
	go func() { ch <- k.get(path) }()
	return ch
}

func (k *relayKit) up() *relayUp {
	k.s.aioa.mu.Lock()
	defer k.s.aioa.mu.Unlock()
	return k.s.aioa.ups[relayKey(relayTestTok)]
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("等不到: " + what)
}

func recv(t *testing.T, ch chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case w := <-ch:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("请求没回")
		return nil
	}
}

func trigFrame(cursor int64, room, text string) map[string]any {
	return map[string]any{"t": "ctx_trigger", "text": text, "packet": map[string]any{
		"trigger": map[string]any{"seq": cursor, "room": room, "text": "@me 看看"}, "chain": []any{}, "context": []any{}, "cursor": cursor}}
}
