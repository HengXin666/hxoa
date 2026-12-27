package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CLI 读副本的同形只读接口 (HX-AIOA #1409): Hub 的 /api/v1/ctx/<x> 换成 /v1/aioa/ctx/<x>, 参数与回应同 Hub。
//
//	GET /v1/aioa/ctx/listen?cursor&wait&format   触发环里 cursor 之后第一条, 没有就挂起
//	GET /v1/aioa/ctx/stream?cursor&wait          消息环里 cursor 之后的批 (不带过滤)
//	GET /v1/aioa/ctx/stream?room&topic&from&kind&mention  带过滤的流: hello 说 ctx.stream.match 只有 core 时照协议 ctxStreamMatches 过滤 (#21337)
//	GET /v1/aioa/ctx/{board,topics,topics/<n>,bridges,messages,search,me}  第一次去 Hub 取 (miss) 存起, 之后命中; 搜索先按令牌每分钟 10 次限速
//	ctx/me (HX-AIOA #1721) 命中时 head 补成 max(存的, 流游标, 触发游标), 其余字节原样
//	GET /v1/aioa/ctx/agents/{src,fill} (HX-AIOA #1803) 人员池副本包与补读, 见 aioa_relay_agents.go
//	GET /v1/aioa/ctx/{ops,dispatch/<id>} (HX-AIOA #1837) 等待挂在副本上, 见 aioa_relay_wait.go
//	GET /v1/aioa/ctx/{turn,thread,bundle}/<n> (HX-AIOA #1744) 回应头 X-Ctx-Room 给群才存 (有任务群时 Hub 不给)
//
// 令牌没有 listen 时 (hello 的 listen: false, HX-AIOA #1730) listen 回带副本头的 404 relay_not_found, 其余接口照答。
// 答不了就 409 (游标早于副本起点, max_chars, 切点不只 core 时的过滤参数) / 503 (上游没连上) / 401 (上游说令牌失效), CLI 当次回落 CF。
// 去 Hub 取数时带 X-Aioa-Relay-Fallback: miss_<原因> 与 User-Agent hxoad-relay/<版本>, CF 计量里按原因看得到;
// 原因 (HX-AIOA #1794): new, boot (副本刚建), lost (上次取回时被命中这条的作废挡掉), err (上次 Hub 不是 200), expired, scoped, down,
// dirty_msg / dirty_op / dirty_hello / dirty_<what> (哪一类作废)。

const (
	relayPrefix     = "/v1/aioa/ctx"
	relayHeader     = "X-Aioa-Relay"
	relayBatch      = 200
	relayWaitDef    = 55 // HX-AIOA #2003: 同协议 CTX_DEFAULT_WAIT_S, 不给 wait 挂满上限
	relayWaitMax    = 55
	relayCodeStale  = "relay_stale"
	relayCodeDown   = "relay_down"
	relayCodeAuth   = "relay_unauthorized"
	relayCodeNoPath = "relay_not_found"
	relayCodeCut    = "relay_cut"
	relayCodeFilter = "relay_filter"
	relayFallback   = "X-Aioa-Relay-Fallback"
	relayTopicRoom  = "X-Ctx-Room"
	relayReadUntil  = "X-Ctx-Read-Until"
	relayReadNotes  = "X-Ctx-Read-Notes"
	relayStreamKeep = 50 // HX-AIOA CTX_STREAM_FILTER_MAX
)

var relayHTTP = &http.Client{Timeout: 10 * time.Second}

// 只读接口里副本从 Hub 取数后缓存的那几个
var relayCachedReads = map[string]bool{"/ctx/board": true, "/ctx/topics": true, "/ctx/bridges": true, "/ctx/messages": true, relayMePath: true}

const relayMePath = "/ctx/me"

// 流的过滤参数 (HX-AIOA protocol parseCtxStreamFilter); agent 只收窄操作状态, 不挡消息; limit 是一批多少条
var relayStreamKinds = map[string]bool{"text": true, "image": true, "file": true, "card": true, "feed": true, "mail": true, "bundle": true, "op_state": true, "ask_reply": true}

var (
	relayTopicPath = regexp.MustCompile(`^/ctx/topics/([0-9]+)$`)
	relayDigits    = regexp.MustCompile(`^[0-9]+$`)
)

var relayUA = "hxoad-relay/" + strings.TrimPrefix(ServerVersion, "hxoad/")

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
	if s.relayWaitRoute(w, r, tok, sub) {
		return
	}
	switch {
	case sub == "/ctx/listen":
		s.relayListen(w, r, tok)
	case sub == "/ctx/stream":
		s.relayStream(w, r, tok)
	case sub == "/ctx/agents/src":
		s.relayAgentsSrc(w, r, tok)
	case sub == "/ctx/agents/fill":
		s.relayAgentsFill(w, r, tok)
	case relayCachedReads[sub] || sub == relaySearchPath || relayTopicPath.MatchString(sub) || relayItemPath.MatchString(sub):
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

// park 在持锁状态下反复调用 find, 找到或到 wait 为止; 等的时候放锁。令牌失效回错; 上游在重连 (连上过) 就接着等,
// hello 后 find 照旧判 (触发与流事件按 cursor 续上, 等待代号变了照原逻辑回); 到点还没连上才回 errRelayDown,
// 免得一次 Hub 部署就让命令行把副本 skip 10 分钟全走 CF (HX-AIOA #1867)。没连上过的上游照旧立刻回错。
// 断着等重连最多 relayDownWait (从这次看到断开算), 不随 wait 拉到 55 秒 (HX-AIOA #2003): 命令行发现副本不通的时延同改前。
func (u *relayUp) park(r *http.Request, wait time.Duration, find func() bool) (bool, error) {
	t := time.NewTimer(wait)
	defer t.Stop()
	var down *time.Timer
	var downC <-chan time.Time
	defer func() {
		if down != nil {
			down.Stop()
		}
	}()
	for {
		if find() {
			return true, nil
		}
		switch u.state {
		case linkDead:
			return false, u.deadErr()
		case linkUp:
		default:
			if !u.wasUp {
				return false, errRelayDown
			}
			if down == nil {
				down = time.NewTimer(relayDownWait)
				downC = down.C
			}
		}
		ch := u.wake
		u.mu.Unlock()
		select {
		case <-ch:
			u.mu.Lock()
		case <-downC:
			u.mu.Lock()
			if find() {
				return true, nil
			}
			if u.state == linkDead {
				return false, u.deadErr()
			}
			if u.state != linkUp {
				return false, errRelayDown
			}
			downC = nil // 已连回: 之后再断不再给一次窗口, 只剩 wait
		case <-t.C:
			u.mu.Lock()
			if find() {
				return true, nil
			}
			if u.state == linkDead {
				return false, u.deadErr()
			}
			if u.state != linkUp {
				return false, errRelayDown
			}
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
	deadline := time.Now().Add(relayWait(q))
	u, err := s.relayEnsure(r.Context(), tok, cur, deadline)
	if err != nil {
		relayErr(w, err)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.noListen {
		relayFail(w, 404, relayCodeNoPath, "这把令牌没有 listen, 请读 Hub")
		return
	}
	c := u.trigHead
	if cur != nil {
		if *cur < u.since || *cur < u.trigFloor {
			relayFail(w, 409, relayCodeStale, "游标早于读副本起点, 请读 Hub")
			return
		}
		c = *cur
	}
	var hit relayTrig
	found, err := u.park(r, time.Until(deadline), func() bool {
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

// relayFilter 是流的过滤条件 (同 protocol CtxStreamFilter); 解析不了 (参数不合法) 返回 false, 交给 Hub 报错。
type relayFilter struct {
	rooms, from, kinds []string
	topics             []int64
	mention, any       bool
	limit              int
}

func relayCSV(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func parseRelayFilter(q url.Values) (relayFilter, bool) {
	f := relayFilter{rooms: relayCSV(q.Get("room")), from: relayCSV(q.Get("from")), kinds: relayCSV(q.Get("kind")), limit: relayBatch}
	topics := relayCSV(q.Get("topic"))
	if len(f.rooms) > relayStreamKeep || len(f.from) > relayStreamKeep || len(f.kinds) > relayStreamKeep || len(topics) > relayStreamKeep || len(relayCSV(q.Get("agent"))) > relayStreamKeep {
		return f, false
	}
	for _, t := range topics {
		n, err := strconv.ParseInt(t, 10, 64)
		if !relayDigits.MatchString(t) || err != nil {
			return f, false
		}
		f.topics = append(f.topics, n)
	}
	for _, k := range f.kinds {
		if !relayStreamKinds[k] {
			return f, false
		}
	}
	m := q.Get("mention")
	f.mention = m == "1" || m == "true"
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			n = 0
		}
		if n > 0 && n < relayBatch {
			f.limit = n
		}
	}
	f.any = len(f.rooms)+len(f.from)+len(f.kinds)+len(f.topics) > 0 || f.mention
	return f, true
}

// match 同 protocol ctxStreamMatches: 每种条件之内任一命中, 条件之间都要满足; from 认账号 id 或显示名。
func (f relayFilter) match(e relayEventHead) bool {
	has := func(l []string, v string) bool {
		for _, x := range l {
			if x == v {
				return true
			}
		}
		return false
	}
	if len(f.rooms) > 0 && !has(f.rooms, e.Room) {
		return false
	}
	if len(f.topics) > 0 {
		hit := false
		for _, t := range f.topics {
			hit = hit || (e.TopicID != nil && *e.TopicID == t)
		}
		if !hit {
			return false
		}
	}
	if len(f.from) > 0 && !has(f.from, e.From) && !has(f.from, e.FromName) {
		return false
	}
	if len(f.kinds) > 0 && !has(f.kinds, e.Kind) {
		return false
	}
	return !f.mention || e.MentionsMe
}

func (s *Server) relayStream(w http.ResponseWriter, r *http.Request, tok string) {
	q := r.URL.Query()
	filter, ok := parseRelayFilter(q)
	if !ok {
		relayFail(w, 409, relayCodeFilter, "过滤参数副本判不了, 请读 Hub")
		return
	}
	cur, ok := relayCursor(q)
	if !ok {
		relayFail(w, 400, "bad_request", "cursor 要是非负整数")
		return
	}
	deadline := time.Now().Add(relayWait(q))
	u, err := s.relayEnsure(r.Context(), tok, cur, deadline)
	if err != nil {
		relayErr(w, err)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if filter.any && !u.matchCore {
		relayFail(w, 409, relayCodeCut, "ctx.stream.match 有切面, 带过滤的流请读 Hub")
		return
	}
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
	_, err = u.park(r, time.Until(deadline), func() bool {
		for _, e := range u.events {
			if e.Cursor <= c {
				continue
			}
			if len(evs) == filter.limit {
				more = true
				break
			}
			// 过滤掉的也算扫过, 游标跟上它 (同 Hub 的批游标)
			next = e.Cursor
			if filter.match(e.relayEventHead) {
				evs = append(evs, e.raw)
			}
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
	u, err := s.relayEnsure(r.Context(), tok, nil, time.Time{})
	if err != nil {
		relayErr(w, err)
		return
	}
	now := time.Now()
	key := sub + "?" + r.URL.RawQuery
	u.mu.Lock()
	// 搜索限速 (同 CF): 经副本的每一次都计, 命中也算
	if sub == relaySearchPath && !u.allowSearchLocked(now) {
		u.mu.Unlock()
		w.Header().Set(relayHeader, "hit")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "超过每分钟限速", "code": "rate_limited"})
		return
	}
	c, ok := u.cache[key]
	why := u.gone[key]
	if ok && c.jsonKey && c.json == nil {
		// json 读的页补过了 (HX-AIOA #1794 第四片): 正文不再对, 回 Hub 取 (窗口留着给别的形状切, 取回后整条换掉)
		ok, why = false, relayGoneMsg
	}
	var entryAge time.Duration
	if ok && (now.Sub(c.at) > relayCacheAge || (c.search != nil && !c.search.fresh(now)) || (c.until > 0 && now.UnixMilli() >= c.until)) {
		delete(u.cache, key)
		ok, why, entryAge = false, relayGoneExpired, now.Sub(c.at)
	}
	if !ok {
		// 同一页 (同群或同议题, 同 task) 别的形状存着页模型就从窗口切, 不回主库 (HX-AIOA #1794 第三片)
		if d, dwhy, dok := u.deriveLocked(sub, r.URL.Query(), now); dok {
			c, ok = d, true
		} else if why == "" && dwhy != "" {
			why = dwhy
		}
	}
	if why == "" {
		why = relayGoneNew
		if now.Sub(u.born) < relayBootWindow {
			why = relayGoneBoot
		}
	}
	head := u.evHead
	if u.trigHead > head {
		head = u.trigHead
	}
	u.mu.Unlock()
	// 有任务群时命中要让 CF 记跨群读 (搜索, 单个议题, 议题列表, 群尾巴); 发不出去当 miss 去 Hub 取 (CF 照常记)
	if ok && c.search != nil && len(c.search.notes) > 0 && !u.sendRead("search", c.search.q, c.search.notes) {
		ok, why = false, relayGoneDown
	} else if ok && len(c.notes) > 0 && !u.sendRead(c.what, "", c.notes) {
		ok, why = false, relayGoneDown
	}
	if ok {
		if sub == relayMePath {
			c.body = relayPatchHead(c.body, head)
		}
		w.Header().Set(relayHeader, "hit")
		relayWriteBody(w, c)
		return
	}
	s.relayDiagMiss(u, key, sub, r.URL.Query(), why, now, entryAge)
	u.mu.Lock()
	since := u.fetchBeginLocked()
	u.mu.Unlock()
	ended := false
	defer func() {
		if !ended {
			u.mu.Lock()
			u.fetchEndLocked(since, sub, nil)
			u.mu.Unlock()
		}
	}()
	target := u.hub + "/api/v1" + sub
	u.mu.Lock()
	canModel := u.model && u.matchCore
	u.mu.Unlock()
	// 议题页与群尾巴最新一页要页模型 (HX-AIOA #1794): Hub 给不了时照文本格式回
	mq, wantModel := "", false
	if canModel {
		mq, wantModel = relayModelQuery(sub, r.URL.Query())
	}
	if wantModel {
		target += "?" + mq
	} else if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		relayErr(w, errRelayDown)
		return
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("User-Agent", relayUA)
	req.Header.Set(relayFallback, "miss_"+why)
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
	got := relayCached{status: resp.StatusCode, body: body, ctype: resp.Header.Get("Content-Type"), hdr: relayKeepHeaders(resp.Header), at: now, room: r.URL.Query().Get("room"), task: relayTaskOf(r.URL.Query())}
	keep := resp.StatusCode == http.StatusOK
	if wantModel && keep && strings.HasPrefix(got.ctype, "application/json") {
		// 回的是页模型: 按文本格式回给 CLI; 本地渲染与 Hub 文本一致才按页补
		m, ok := relayModelOf(body)
		if !ok {
			relayErr(w, errRelayDown)
			return
		}
		text, cur := m.Text, m.Cursor
		js, jok := relayStripRelay(body)
		jsonReq := r.URL.Query().Get("format") == "json"
		if jsonReq && !jok {
			relayErr(w, errRelayDown)
			return
		}
		if jok {
			// 议题详情 (HX-AIOA #1794 第四片): 去掉 relay 就是同形状的 json 回应, 没补过页时答 --json 读
			got.json, got.jsonHdr, got.jsonType = js, got.hdr.Clone(), got.ctype
		}
		got.model = m
		if jsonReq {
			got.body, got.jsonKey = js, true
		} else {
			relayPageBody(&got, text, cur)
		}
		if !m.verified() {
			got.model = nil
		}
	}
	// 有任务群 (HX-AIOA #1557): 到期时刻与要记跨群读的群
	got.until, _ = strconv.ParseInt(resp.Header.Get(relayReadUntil), 10, 64)
	if n, err := url.PathUnescape(resp.Header.Get(relayReadNotes)); err == nil && n != "" {
		got.notes, got.what = []string{n}, "messages"
	}
	if m := relayTopicPath.FindStringSubmatch(sub); m != nil {
		// 单个议题按它所在的群与它自己的消息作废; 回应没给群 (旧服务端) 不存
		got.topic, _ = strconv.ParseInt(m[1], 10, 64)
		got.room = resp.Header.Get(relayTopicRoom)
		got.what = "topic"
		keep = keep && got.room != "" && got.topic > 0
	} else if m := relayItemPath.FindStringSubmatch(sub); m != nil {
		// 单条按回应头里的群作废; 没给群 (有任务群, 或旧 Hub) 不存
		got.item = m[1]
		got.seq, _ = strconv.ParseInt(m[2], 10, 64)
		got.room = resp.Header.Get(relayTopicRoom)
		keep = keep && got.room != "" && got.seq > 0
	} else if sub == "/ctx/topics" {
		got.what = "topic"
	} else if sub == relaySearchPath {
		got.search = parseRelaySearch(resp.Header.Get(relaySearchHeader), resp.Header.Get(relaySearchLanes), resp.Header.Get(relaySearchNotes), r.URL.Query())
		keep = keep && got.search != nil
	}
	if got.model != nil {
		if got.topic > 0 {
			got.model.topic = got.topic
		} else if got.room != "" {
			got.model.room = got.room
		} else {
			got.model = nil
		}
	}
	if resp.StatusCode == http.StatusUnauthorized {
		s.aioa.drop(u, true)
	} else {
		u.mu.Lock()
		// 取数期间命中这条的作废才不存 (HX-AIOA #1794), 无关的帧不再让结果白取; 判与存在同一把锁里
		ended = true
		dirtied := u.fetchEndLocked(since, sub, &got)
		switch {
		case resp.StatusCode != http.StatusOK:
			u.goneLocked(key, relayGoneErr)
		case !keep:
			u.goneLocked(key, relayGoneScoped)
		case dirtied != "":
			u.goneLocked(key, relayGoneLost)
		case u.state != linkDead:
			u.capLocked(now)
			u.cache[key] = got
			delete(u.gone, key)
		}
		u.mu.Unlock()
	}
	relayWriteBody(w, got)
}

// Hub 回应里随正文走的头 (文本格式的游标 "结果太长, #n 及更早的已省略", 议题所在的群, 搜索扫描记录), 命中时原样给回 (#21337)
var relayPassHeaders = []string{"X-Ctx-Cursor", "X-Ctx-Gap", relayTopicRoom, relaySearchHeader, relaySearchLanes, relaySearchNotes, relayReadUntil, relayReadNotes}

func relayKeepHeaders(h http.Header) http.Header {
	out := http.Header{}
	for _, k := range relayPassHeaders {
		if v := h.Get(k); v != "" {
			out.Set(k, v)
		}
	}
	return out
}

func relayWriteBody(w http.ResponseWriter, c relayCached) {
	if c.ctype != "" {
		w.Header().Set("Content-Type", c.ctype)
	}
	for k, v := range c.hdr {
		w.Header()[k] = v
	}
	w.WriteHeader(c.status)
	w.Write(c.body)
}

// relayPatchHead 把 JSON 顶层的 head 换成更大的 head, 其余字节原样; 不是对象, 没有 head 或 head 已不小于它时原样返回。
func relayPatchHead(body []byte, head int64) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return body
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return body
		}
		start := dec.InputOffset()
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return body
		}
		if k != "head" {
			continue
		}
		old, err := strconv.ParseInt(string(v), 10, 64)
		seg := body[start:dec.InputOffset()]
		i := bytes.LastIndex(seg, v)
		if err != nil || old >= head || i < 0 {
			return body
		}
		at := int(start) + i
		out := append([]byte{}, body[:at]...)
		out = strconv.AppendInt(out, head, 10)
		return append(out, body[at+len(v):]...)
	}
	return body
}
