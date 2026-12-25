package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CLI 读副本的同形只读接口 (HX-AIOA #1409): Hub 的 /api/v1/ctx/<x> 换成 /v1/aioa/ctx/<x>, 参数与回应同 Hub。
//
//	GET /v1/aioa/ctx/listen?cursor&wait&format   触发环里 cursor 之后第一条, 没有就挂起
//	GET /v1/aioa/ctx/stream?cursor&wait          消息环里 cursor 之后的批 (不带过滤)
//	GET /v1/aioa/ctx/{board,topics,bridges,messages}  第一次去 Hub 取 (miss) 存起, 之后命中
//
// 答不了就 409 (游标早于副本起点, max_chars, 过滤参数) / 503 (上游没连上) / 401 (上游说令牌失效), CLI 当次回落 CF。

const (
	relayPrefix     = "/v1/aioa/ctx"
	relayHeader     = "X-Aioa-Relay"
	relayBatch      = 200
	relayWaitDef    = 25
	relayWaitMax    = 55
	relayCodeStale  = "relay_stale"
	relayCodeDown   = "relay_down"
	relayCodeAuth   = "relay_unauthorized"
	relayCodeNoPath = "relay_not_found"
)

var relayHTTP = &http.Client{Timeout: 10 * time.Second}

// 只读接口里副本从 Hub 取数后缓存的那几个
var relayCachedReads = map[string]bool{"/ctx/board": true, "/ctx/topics": true, "/ctx/bridges": true, "/ctx/messages": true}

var relayStreamFilters = []string{"room", "topic", "from", "kind", "mention", "agent", "limit"}

func (s *Server) aioaRelayRoutes(mux *http.ServeMux) {
	mux.HandleFunc(relayPrefix+"/", s.aioaRelayHTTP)
}

func relayFail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg, "code": code})
}

func relayErr(w http.ResponseWriter, err error) {
	if errors.Is(err, errRelayAuth) {
		relayFail(w, 401, relayCodeAuth, "上游说这把令牌已失效")
		return
	}
	relayFail(w, 503, relayCodeDown, "读副本的上游没连上, 请读 Hub")
}

func (s *Server) aioaRelayHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(relayHeader, "miss")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		relayFail(w, 405, relayCodeNoPath, "读副本只答 GET")
		return
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok = strings.TrimSpace(tok); !ok || !strings.HasPrefix(tok, "hxc_") || len(tok) <= len("hxc_") {
		relayFail(w, 401, relayCodeAuth, "要带 Authorization: Bearer hxc_...")
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/v1/aioa")
	switch {
	case sub == "/ctx/listen":
		s.relayListen(w, r, tok)
	case sub == "/ctx/stream":
		s.relayStream(w, r, tok)
	case relayCachedReads[sub]:
		s.relayRead(w, r, tok, sub)
	default:
		relayFail(w, 404, relayCodeNoPath, "这个接口没有读副本, 请读 Hub")
	}
}

// relayCursor: 没给 cursor 返回 nil (从现在起); 给了要是非负整数。
func relayCursor(q url.Values) (*int64, bool) {
	raw := q.Get("cursor")
	if raw == "" {
		return nil, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return nil, false
	}
	return &n, true
}

func relayWait(q url.Values) time.Duration {
	n, err := strconv.Atoi(q.Get("wait"))
	if err != nil || q.Get("wait") == "" {
		n = relayWaitDef
	}
	if n < 0 {
		n = 0
	}
	if n > relayWaitMax {
		n = relayWaitMax
	}
	return time.Duration(n) * time.Second
}

// relayPark 在持锁状态下反复调用 find, 找到或超时为止; 等的时候放锁, 上游断了或丢了就返回错误。
func (u *relayUp) park(r *http.Request, wait time.Duration, find func() bool) (bool, error) {
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		if find() {
			return true, nil
		}
		switch u.state {
		case linkDead:
			return false, u.deadErr()
		case linkUp:
		default:
			return false, errRelayDown
		}
		ch := u.wake
		u.mu.Unlock()
		select {
		case <-ch:
			u.mu.Lock()
		case <-t.C:
			u.mu.Lock()
			return false, nil
		case <-r.Context().Done():
			u.mu.Lock()
			return false, errRelayDown
		}
	}
}

func (s *Server) relayListen(w http.ResponseWriter, r *http.Request, tok string) {
	q := r.URL.Query()
	if mc, ok := q["max_chars"]; ok && strings.TrimSpace(mc[0]) != "0" {
		relayFail(w, 409, relayCodeStale, "读副本只有全文, 带 max_chars 请读 Hub")
		return
	}
	cur, ok := relayCursor(q)
	if !ok {
		relayFail(w, 400, "bad_request", "cursor 要是非负整数")
		return
	}
	u, err := s.relayEnsure(r.Context(), tok, cur)
	if err != nil {
		relayErr(w, err)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	c := u.trigHead
	if cur != nil {
		if *cur < u.since || *cur < u.trigFloor {
			relayFail(w, 409, relayCodeStale, "游标早于读副本起点, 请读 Hub")
			return
		}
		c = *cur
	}
	var hit relayTrig
	found, err := u.park(r, relayWait(q), func() bool {
		for _, t := range u.trigs {
			if t.cursor > c {
				hit = t
				return true
			}
		}
		return false
	})
	if err != nil {
		relayErr(w, err)
		return
	}
	w.Header().Set(relayHeader, "hit")
	jsonFmt := q.Get("format") == "json"
	if !found {
		head := u.trigHead
		if head < c {
			head = c
		}
		if jsonFmt {
			writeJSON(w, 200, struct {
				Idle   bool  `json:"idle"`
				Cursor int64 `json:"cursor"`
			}{true, head})
			return
		}
		w.Header().Set("X-Ctx-Cursor", strconv.FormatInt(head, 10))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if jsonFmt {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(200)
		w.Write(hit.packet)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Ctx-Cursor", strconv.FormatInt(hit.cursor, 10))
	w.Header().Set("X-Ctx-Room", hit.room)
	if hit.gap {
		w.Header().Set("X-Ctx-Gap", "1")
	}
	w.WriteHeader(200)
	io.WriteString(w, hit.text)
}

func (s *Server) relayStream(w http.ResponseWriter, r *http.Request, tok string) {
	q := r.URL.Query()
	for _, k := range relayStreamFilters {
		if q.Has(k) {
			relayFail(w, 409, relayCodeStale, "读副本只答不带过滤的流, 请读 Hub")
			return
		}
	}
	cur, ok := relayCursor(q)
	if !ok {
		relayFail(w, 400, "bad_request", "cursor 要是非负整数")
		return
	}
	u, err := s.relayEnsure(r.Context(), tok, cur)
	if err != nil {
		relayErr(w, err)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	c := u.evHead
	if cur != nil {
		if *cur < u.since || *cur < u.evFloor {
			relayFail(w, 409, relayCodeStale, "游标早于读副本起点, 请读 Hub")
			return
		}
		c = *cur
	}
	var evs []json.RawMessage
	more := false
	next := c
	_, err = u.park(r, relayWait(q), func() bool {
		for _, e := range u.events {
			if e.cursor <= c {
				continue
			}
			if len(evs) == relayBatch {
				more = true
				break
			}
			evs = append(evs, e.raw)
			next = e.cursor
		}
		return len(evs) > 0
	})
	if err != nil {
		relayErr(w, err)
		return
	}
	if !more && u.evHead > next {
		next = u.evHead
	}
	if evs == nil {
		evs = []json.RawMessage{}
	}
	out := map[string]any{"events": evs, "cursor": next, "head": u.evHead}
	if more {
		out["more"] = true
	}
	w.Header().Set(relayHeader, "hit")
	writeJSON(w, 200, out)
}

func (s *Server) relayRead(w http.ResponseWriter, r *http.Request, tok, sub string) {
	u, err := s.relayEnsure(r.Context(), tok, nil)
	if err != nil {
		relayErr(w, err)
		return
	}
	key := sub + "?" + r.URL.RawQuery
	u.mu.Lock()
	c, ok := u.cache[key]
	if ok && time.Since(c.at) > relayCacheAge {
		delete(u.cache, key)
		ok = false
	}
	gen := u.gen
	u.mu.Unlock()
	if ok {
		w.Header().Set(relayHeader, "hit")
		relayWriteBody(w, c)
		return
	}
	target := u.hub + "/api/v1" + sub
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		relayErr(w, errRelayDown)
		return
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if a := r.Header.Get("Accept"); a != "" {
		req.Header.Set("Accept", a)
	}
	resp, err := relayHTTP.Do(req)
	if err != nil {
		relayErr(w, errRelayDown)
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, wsMaxMessage))
	resp.Body.Close()
	if err != nil {
		relayErr(w, errRelayDown)
		return
	}
	got := relayCached{status: resp.StatusCode, body: body, ctype: resp.Header.Get("Content-Type"), at: time.Now()}
	if resp.StatusCode == http.StatusUnauthorized {
		s.aioa.drop(u, true)
	} else if resp.StatusCode == http.StatusOK {
		u.mu.Lock()
		if u.gen == gen && u.state != linkDead {
			u.cache[key] = got
		}
		u.mu.Unlock()
	}
	relayWriteBody(w, got)
}

func relayWriteBody(w http.ResponseWriter, c relayCached) {
	if c.ctype != "" {
		w.Header().Set("Content-Type", c.ctype)
	}
	w.WriteHeader(c.status)
	w.Write(c.body)
}
