package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 等待挂在读副本上 (HX-AIOA #1837, 契约 HX-AIOA docs/api/ctx-relay.md "等待挂在副本上"):
// relay 连接已收的 ctx_op_snap (连上时) / ctx_op / ctx_ask 记在内存, CLI 的 ctx sub / dispatch --confirm / ask --wait 在这里长轮询, 不再每次到主 DO 开流 WS。
//
//	GET /v1/aioa/ctx/ops?cursor=<代号>.<序号>&wait&agent&room   在跑回合表 (snap) 与之后的操作状态帧
//	GET /v1/aioa/ctx/dispatch/<messageId>?wait&n&gen            这条 ask 的回复到帧数大于 n (或重连过) 时回 asked
//
// 只存 Hub 已按令牌范围与切点放行的帧, 不存消息, 不做权限判断; 带过滤 (agent / room) 与 ask 等待只在 hello 的 opCore 为真时答, 否则 409 relay_filter。

const (
	relayOpsCap   = 500 // 操作状态短环
	relayAskCap   = 500 // 记多少条 ask 的回复到计数
	relayOpsPath  = "/ctx/ops"
	relayAskPfx   = "/ctx/dispatch/"
	relayOpsBatch = 200
)

// HX-AIOA cloud-agent/render bareId: 回调里的 id 可能少了来源前缀
var relayBareRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*_`)

func relayBareID(id string) string { return relayBareRe.ReplaceAllString(id, "") }

type relayOpHead struct {
	Seq       int64  `json:"seq"`
	Room      string `json:"room"`
	Agent     string `json:"agent"`
	AgentName string `json:"agentName"`
	State     string `json:"state"`
}

type relayOp struct {
	n   int64
	raw json.RawMessage
	relayOpHead
}

// relayWaits 是一把令牌的等待状态, 挂在 relayUp 上, 都在 u.mu 下读写。
type relayWaits struct {
	ops, core bool  // hello 的 ops / opCore
	synced    bool  // 这次连接的快照到了
	gen       int64 // 每次 hello 加一
	n         int64 // 操作状态帧的单调序号 (跨重连)
	snapN     int64 // 快照到时的 n: 序号不大于它的帧早于快照
	floor     int64 // 短环挤掉的最后一条的序号
	snap      []relayOp
	live      map[string]relayOp // 在跑回合表: 快照替换, 之后的帧按 done / failed 删, 其余写入
	ring      []relayOp
	asks      map[string]int64 // bareId -> 回复到帧数
	askOrder  []string
}

func relayOpKey(h relayOpHead) string { return h.Agent + "#" + strconv.FormatInt(h.Seq, 10) }

func relayOpEnd(state string) bool { return state == "done" || state == "failed" }

// helloLocked: 新连接 (含重连), 等这次的快照。
func (w *relayWaits) helloLocked(data []byte) {
	var h struct {
		Ops    bool `json:"ops"`
		OpCore bool `json:"opCore"`
	}
	_ = json.Unmarshal(data, &h)
	w.ops, w.core, w.synced = h.Ops, h.OpCore, false
	w.gen++
}

// frameLocked: relay 连接收到的一帧; 认的 (快照, 操作状态, 回复到) 返回 true。
func (w *relayWaits) frameLocked(t string, data []byte) bool {
	switch t {
	case "ctx_op_snap":
		var f struct {
			Ops []json.RawMessage `json:"ops"`
		}
		_ = json.Unmarshal(data, &f)
		w.snap, w.live = nil, map[string]relayOp{}
		for _, raw := range f.Ops {
			var h relayOpHead
			if json.Unmarshal(raw, &h) != nil {
				continue
			}
			o := relayOp{raw: raw, relayOpHead: h}
			w.snap = append(w.snap, o)
			w.live[relayOpKey(h)] = o
		}
		w.snapN, w.synced = w.n, true
	case "ctx_op":
		var f struct {
			Event json.RawMessage `json:"event"`
		}
		var h relayOpHead
		if json.Unmarshal(data, &f) != nil || json.Unmarshal(f.Event, &h) != nil {
			return false
		}
		w.n++
		o := relayOp{n: w.n, raw: f.Event, relayOpHead: h}
		w.ring = append(w.ring, o)
		if len(w.ring) > relayOpsCap {
			w.floor = w.ring[0].n
			w.ring = append([]relayOp(nil), w.ring[1:]...)
		}
		if w.live == nil {
			w.live = map[string]relayOp{}
		}
		if relayOpEnd(h.State) {
			delete(w.live, relayOpKey(h))
		} else {
			w.live[relayOpKey(h)] = o
		}
	case "ctx_ask":
		var f struct {
			Event struct {
				MessageID string `json:"messageId"`
			} `json:"event"`
		}
		if json.Unmarshal(data, &f) != nil || f.Event.MessageID == "" {
			return false
		}
		if w.asks == nil {
			w.asks = map[string]int64{}
		}
		k := relayBareID(f.Event.MessageID)
		if _, ok := w.asks[k]; !ok {
			w.askOrder = append(w.askOrder, k)
			if len(w.askOrder) > relayAskCap {
				delete(w.asks, w.askOrder[0])
				w.askOrder = w.askOrder[1:]
			}
		}
		w.asks[k]++
	default:
		return false
	}
	return true
}

// relayOpFilter 同 HX-AIOA protocol ctxOpMatches (kind 视为 op_state): agent 认令牌 id 或名字, room 要在里面。
type relayOpFilter struct{ agents, rooms []string }

func (f relayOpFilter) any() bool { return len(f.agents)+len(f.rooms) > 0 }

func (f relayOpFilter) match(h relayOpHead) bool {
	in := func(l []string, v ...string) bool {
		for _, x := range l {
			for _, y := range v {
				if x == y {
					return true
				}
			}
		}
		return false
	}
	if len(f.agents) > 0 && !in(f.agents, h.Agent, h.AgentName) {
		return false
	}
	return len(f.rooms) == 0 || in(f.rooms, h.Room)
}

func relayOpsOf(list []relayOp, f relayOpFilter) []json.RawMessage {
	out := []json.RawMessage{}
	for _, o := range list {
		if f.match(o.relayOpHead) {
			out = append(out, o.raw)
		}
	}
	return out
}

// relayWaitReady: 解析令牌的上游, 等到这次连接的快照; 答不了已写好回应, 返回 nil。持锁返回。
func (s *Server) relayWaitReady(w http.ResponseWriter, r *http.Request, tok string, filtered bool, deadline time.Time) *relayUp {
	u, err := s.relayEnsure(r.Context(), tok, nil, deadline)
	if err != nil {
		relayErr(w, err)
		return nil
	}
	u.mu.Lock()
	// 连着的话快照紧跟 hello, 照旧最多等 relayConnectWait; 正在重连就等到这次请求的窗口 (HX-AIOA #1867)
	snapWait := relayConnectWait
	if u.state != linkUp {
		snapWait = u.upWaitLocked(deadline)
	}
	ok, err := u.park(r, snapWait, func() bool { return u.waits.synced || (u.state == linkUp && !u.waits.ops) })
	if err == nil && !ok {
		err = errRelayDown
	}
	if err != nil {
		u.mu.Unlock()
		relayErr(w, err)
		return nil
	}
	if !u.waits.ops {
		u.mu.Unlock()
		relayFail(w, 404, relayCodeNoPath, "Hub 没给这条连接等待要的帧, 请读 Hub")
		return nil
	}
	if filtered && !u.waits.core {
		u.mu.Unlock()
		relayFail(w, 409, relayCodeFilter, "ctx.stream.op / ctx.stream.ask 有切面, 这个等待请读 Hub")
		return nil
	}
	return u
}

func (s *Server) relayOps(w http.ResponseWriter, r *http.Request, tok string) {
	q := r.URL.Query()
	f := relayOpFilter{agents: relayCSV(q.Get("agent")), rooms: relayCSV(q.Get("room"))}
	if len(f.agents) > relayStreamKeep || len(f.rooms) > relayStreamKeep {
		relayFail(w, 409, relayCodeFilter, "过滤参数副本判不了, 请读 Hub")
		return
	}
	var gen, from int64
	cur := q.Get("cursor")
	if cur != "" {
		g, n, ok := strings.Cut(cur, ".")
		var e1, e2 error
		gen, e1 = strconv.ParseInt(g, 10, 64)
		from, e2 = strconv.ParseInt(n, 10, 64)
		if !ok || e1 != nil || e2 != nil || from < 0 {
			relayFail(w, 400, "bad_request", "cursor 要是 <代号>.<序号>")
			return
		}
	}
	deadline := time.Now().Add(relayWait(q))
	u := s.relayWaitReady(w, r, tok, f.any(), deadline)
	if u == nil {
		return
	}
	defer u.mu.Unlock()
	wt := &u.waits
	cursorOf := func(n int64) string { return fmt.Sprintf("%d.%d", wt.gen, n) }
	w.Header().Set(relayHeader, "hit")
	if cur == "" {
		live := make([]relayOp, 0, len(wt.live))
		for _, o := range wt.live {
			live = append(live, o)
		}
		writeJSON(w, 200, map[string]any{"snap": relayOpsOf(live, f), "ops": []json.RawMessage{}, "cursor": cursorOf(wt.n)})
		return
	}
	if from < wt.floor {
		relayFail(w, 409, relayCodeStale, "游标早于读副本的操作状态环, 请读 Hub")
		return
	}
	if gen != wt.gen {
		// 重连过: 重连前没交出的帧, 再给重连时的快照 (同 WS 断线重连的先后)
		var before []relayOp
		for _, o := range wt.ring {
			if o.n > from && o.n <= wt.snapN {
				before = append(before, o)
			}
		}
		writeJSON(w, 200, map[string]any{"snap": relayOpsOf(wt.snap, f), "ops": relayOpsOf(before, f), "cursor": cursorOf(wt.snapN)})
		return
	}
	var hit []relayOp
	next := from
	_, err := u.park(r, time.Until(deadline), func() bool {
		if wt.gen != gen {
			return true
		}
		for _, o := range wt.ring {
			if o.n <= next || len(hit) >= relayOpsBatch {
				continue
			}
			next = o.n
			if f.match(o.relayOpHead) {
				hit = append(hit, o)
			}
		}
		return len(hit) > 0
	})
	if err != nil {
		w.Header().Set(relayHeader, "miss")
		relayErr(w, err)
		return
	}
	if wt.gen != gen && len(hit) == 0 {
		// 等的时候重连了: 让 CLI 下一问拿重连时的快照
		next = from
	}
	c := fmt.Sprintf("%d.%d", gen, next)
	writeJSON(w, 200, map[string]any{"ops": relayOpsOf(hit, relayOpFilter{}), "cursor": c})
}

func (s *Server) relayAsk(w http.ResponseWriter, r *http.Request, tok, sub string) {
	id := relayBareID(strings.TrimPrefix(sub, relayAskPfx))
	q := r.URL.Query()
	n, e1 := strconv.ParseInt(q.Get("n"), 10, 64)
	if q.Get("n") == "" {
		n, e1 = 0, nil
	}
	gen, e2 := strconv.ParseInt(q.Get("gen"), 10, 64)
	hasGen := q.Get("gen") != ""
	if id == "" || strings.Contains(id, "/") || e1 != nil || n < 0 || (hasGen && e2 != nil) {
		relayFail(w, 400, "bad_request", "要 messageId, n 与 gen 是整数")
		return
	}
	deadline := time.Now().Add(relayWait(q))
	u := s.relayWaitReady(w, r, tok, true, deadline)
	if u == nil {
		return
	}
	defer u.mu.Unlock()
	wt := &u.waits
	got := func() bool { return wt.asks[id] > n || (hasGen && wt.gen != gen) }
	ok, err := u.park(r, time.Until(deadline), got)
	if err != nil {
		relayErr(w, err)
		return
	}
	w.Header().Set(relayHeader, "hit")
	writeJSON(w, 200, map[string]any{"asked": ok, "n": wt.asks[id], "gen": wt.gen})
}

// relayWaitRoute: aioaRelayHTTP 的挂钩, 认的路径答了返回 true。
func (s *Server) relayWaitRoute(w http.ResponseWriter, r *http.Request, tok, sub string) bool {
	switch {
	case sub == relayOpsPath:
		s.relayOps(w, r, tok)
	case strings.HasPrefix(sub, relayAskPfx) && len(sub) > len(relayAskPfx):
		s.relayAsk(w, r, tok, sub)
	default:
		return false
	}
	return true
}
