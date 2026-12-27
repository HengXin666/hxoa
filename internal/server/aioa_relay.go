package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AIOA 监听与巡检读副本 (HX-AIOA #1409, 契约 HX-AIOA docs/api/ctx-relay.md):
// 每把在用的 hxc 令牌对已登记的 Hub 开一条 relay 流 WS, 收触发, 群消息与作废帧存在内存,
// CLI 的 listen / stream / board / topics / topics/<n> / bridges / messages / search / me / turn/<n> / thread/<n> / bundle/<n> 从这里答, 不再每次打 CF (搜索与单个议题 HX-AIOA #21337, 后三样 #1744)。
// 只存 Hub 按这把令牌范围过滤后推来的东西, hxoad 自己不做权限判断。

const (
	relayTrigCap    = 200
	relayEventCap   = 2000
	relayCacheAge   = 10 * time.Minute
	relayGoneCap    = 1000
	relayCacheCap   = 1000   // 一把令牌最多存几条回应: 满了先清过期的, 还满整份清 (单条回合 / 引用链各占一条)
	relayPingText   = "ping" // HX-AIOA protocol PING_TEXT
	relayHeartbeat  = 30 * time.Second
	relayBackoffMin = time.Second
	relayBackoffMax = 30 * time.Second
	relayRevoked    = 4401
)

// 测试里调短
var (
	relayConnectWait = 4 * time.Second
	relayRideWait    = 10 * time.Second // 连上过又断 (Hub 部署, DO 重启) 时普通读等它重连多久; 命令行读副本超时 15 秒 (HX-AIOA #1867)
	relayDownWait    = 25 * time.Second // 长轮询断着等重连最多多久, 不随 wait (默认 55) 拉长 (HX-AIOA #2003)
	relayIdle        = 24 * time.Hour
	relayBootWindow  = 2 * time.Minute // 副本建好后这段时间里第一次读的键记 miss_boot // 巡检间隔常比半小时长: 休眠连接在 Hub 不计时长, 留一天省得每轮重连补扫
)

var (
	errRelayAuth = errors.New("上游说令牌失效")
	errRelayDown = errors.New("读副本上游没连上")
)

const (
	linkConnecting = iota
	linkUp
	linkDown
	linkDead
)

type relayTrig struct {
	packet json.RawMessage
	text   string
	cursor int64
	room   string
	gap    bool
}

type relayEvent struct {
	raw json.RawMessage
	relayEventHead
}

type relayCached struct {
	status int
	body   []byte
	ctype  string
	hdr    http.Header // 随正文走的头, 见 relayPassHeaders
	at     time.Time
	room   string       // 单个议题: 回应头里议题所在的群 (按群作废)
	topic  int64        // 单个议题: 路径里的议题 id
	search *relaySearch // 搜索: CF 这次扫了什么
	until  int64        // 有任务群时最早一个任务群到期的毫秒 (HX-AIOA #1557), 到了作废
	notes  []string     // 命中时要让 CF 记跨群读的群
	what   string       // 跨群读记成什么: search | topic | messages
	item   string       // 按 seq 读的单条 (HX-AIOA #1744): turn | thread | bundle, room 取回应头
	seq    int64        // 单条: 路径里的 seq
	model  *relayModel  // 议题页与群尾巴最新一页的窗口 (HX-AIOA #1794), 新消息按页补, 不整份作废
	patch  uint64       // 这一帧补过页的标记 (补过的不再按这一帧作废)
	task   string       // 查询里的 task (HX-AIOA #1794 第三片): 别的形状只从同 task 的页模型切
	// 议题详情 json (HX-AIOA #1794 第四片): Hub 页模型回应去掉 relay 就是同形状的 json 回应, 没补过页时可答同 limit 同 max_chars 的 --json 读;
	// 补过页 (议题里来了新消息, 议题的条数与参与者跟着变) 清空
	json     []byte
	jsonHdr  http.Header
	jsonType string
	jsonKey  bool // 这条的键本身是 json 读: 补过页后正文不再对, 只留页模型给别的形状切, 这把键回 Hub
}

// relayGuarded: 结果随读防护 (任务群) 变的缓存, 任务群变了作废 (HX-AIOA #1557)。
func relayGuarded(p string, c *relayCached) bool {
	return c.search != nil || c.topic > 0 || p == "/ctx/messages" || p == "/ctx/topics" || c.until > 0 || c.item != ""
}

// aioaRelay 是 Server 上所有令牌的副本; 零值可用。
type aioaRelay struct {
	mu   sync.Mutex
	ups  map[string]*relayUp
	died map[string]relayDied // 令牌上一份副本为什么没了 (诊断, HX-AIOA #1794)
	disk relayDisk            // 人员池镜像与网关清单落盘 (HX-AIOA #2019)
}

// relayUp 是一把令牌的上游连接与副本 (只在内存)。
type relayUp struct {
	key, token, hub string
	hxoa            string // 推送地址里的连接 id, 拨号时告诉 Hub 是哪个 hxoad
	onDown          func() // 连上过的会话断了时调 (让推送立刻补一拍心跳)
	persist         relayPersist // 镜像帧落盘 (HX-AIOA #2019)

	mu        sync.Mutex
	state     int
	authFail  bool
	sinceSet  bool
	since     int64
	trigHead  int64 // 最后一条触发的游标 (listen 空闲时回它)
	evHead    int64 // 流批扫到的游标 (stream 空闲时回它)
	trigFloor int64 // 环满挤掉的最后一条的游标; 更早的游标副本答不了
	evFloor   int64
	trigs     []relayTrig
	events    []relayEvent
	cache     map[string]relayCached
	gone      map[string]string // 缓存为什么不在: dirty / scoped, 去 Hub 取数时带给 CF 计量
	inflight  int               // 正在去 Hub 取数的读数 (HX-AIOA #1794)
	dropSeq   uint64            // 每次作废加一
	drops     []relayDrop       // 有在途取数时记下的作废, 取回后按这条键判要不要存, 无关的作废不再让在途结果白取
	born      time.Time         // 这把令牌的副本何时建的 (重启或闲置后), 开头的读记 miss_boot
	matchCore bool              // hello 说 ctx.stream.match 只有 core: 带过滤的流可以照协议在这里答
	model     bool              // hello 说 model (HX-AIOA #1794): 流事件带 msg, 读接口认 relay_model, row 帧带 seq
	patchGen  uint64            // 每次按页补加一
	noListen  bool              // hello 说 listen: false (HX-AIOA #1730): 令牌没有 listen, 这条连接不收触发, listen 回落 Hub
	wasUp     bool              // 收到过 hello: 之后再断是重连, 读和等待在窗口里等它连上, 不当次回 relay_down (HX-AIOA #1867)
	searchMin int64             // 搜索限速 (同 CF ctx.allow): 当前分钟与已用次数
	searchN   int
	heartbeat time.Duration
	agents    relayAgents // 人员池镜像与补读 (HX-AIOA #1803)
	waits     relayWaits  // 等待挂在副本上 (HX-AIOA #1837): 在跑回合表, 操作状态环, ask 回复到计数
	lastUse   time.Time
	wake      chan struct{}
	conn      *wsConn
	stop      chan struct{}
}

// relayDrop: 一次作废的匹配与原因, 在途取数回来时拿它判自己那条
type relayDrop struct {
	seq   uint64
	why   string
	match func(path string, c *relayCached) bool
}

// 在途期间作废记录的上限, 超了合成一条全部作废 (宁可不存, 不存旧内容)
const relayDropCap = 256

func relayKey(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// relayHub 是 hxoad 登记的 Hub 的源 (scheme://host), 从推送地址取, 不认客户端给的主机。
func (s *Server) relayHub() string {
	u, err := url.Parse(s.Store.Push().URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// ensure 取或建这把令牌的上游并等它连上: 没连上过最多 relayConnectWait; 连上过 (在重连) 等到 deadline, 至少 relayRideWait。
// cursor 只在新建时作起点; deadline 是等待类请求自己的窗口末, 普通读给零值。
func (s *Server) relayEnsure(ctx context.Context, token string, cursor *int64, deadline time.Time) (*relayUp, error) {
	hub := s.relayHub()
	if hub == "" {
		return nil, errRelayDown
	}
	key := relayKey(token)
	a := &s.aioa
	a.mu.Lock()
	if a.ups == nil {
		a.ups = map[string]*relayUp{}
	}
	u := a.ups[key]
	if u != nil && u.hub != hub {
		delete(a.ups, key)
		a.relayDiagDropLocked(key, "hub", time.Now())
		u.kill(false)
		u = nil
	}
	born := u == nil
	if u == nil {
		u = &relayUp{key: key, token: token, hub: hub, hxoa: pushConn(s.Store.Push().URL), onDown: s.pushForce, persist: s.relayDisk().put, cache: map[string]relayCached{}, gone: map[string]string{}, heartbeat: relayHeartbeat,
			wake: make(chan struct{}), stop: make(chan struct{}), lastUse: time.Now(), born: time.Now()}
		if cursor != nil {
			u.sinceSet, u.since, u.trigHead, u.evHead = true, *cursor, *cursor, *cursor
		}
		a.ups[key] = u
		go u.run(a)
		go u.watchIdle(a)
	}
	a.mu.Unlock()
	if born {
		a.relayDiagUp(key, time.Now())
	}
	return u, u.waitUp(ctx, deadline)
}

// drop 把这把令牌的副本整个丢掉 (吊销或闲置)。
func (a *aioaRelay) drop(u *relayUp, auth bool) {
	a.mu.Lock()
	if a.ups[u.key] == u {
		delete(a.ups, u.key)
		why := "idle"
		if auth {
			why = "auth"
		}
		a.relayDiagDropLocked(u.key, why, time.Now())
	}
	a.mu.Unlock()
	if auth {
		a.disk.drop(u.key)
	}
	u.kill(auth)
}

func (u *relayUp) kill(auth bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state == linkDead {
		return
	}
	u.state, u.authFail = linkDead, auth
	u.trigs, u.events, u.cache, u.gone = nil, nil, map[string]relayCached{}, map[string]string{}
	if u.agents.timer != nil {
		u.agents.timer.Stop()
	}
	u.agents = relayAgents{}
	close(u.stop)
	if u.conn != nil {
		u.conn.Close()
	}
	u.notifyLocked()
}

func (u *relayUp) notifyLocked() {
	close(u.wake)
	u.wake = make(chan struct{})
}

func (u *relayUp) deadErr() error {
	if u.authFail {
		return errRelayAuth
	}
	return errRelayDown
}

func (u *relayUp) touch() {
	u.mu.Lock()
	u.lastUse = time.Now()
	u.mu.Unlock()
}

// upWait: 等上游连上最多多久。没连上过的照旧 relayConnectWait (Hub 不通就快回落)。
func (u *relayUp) upWait(deadline time.Time) time.Duration {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.upWaitLocked(deadline)
}

func (u *relayUp) upWaitLocked(deadline time.Time) time.Duration {
	if !u.wasUp {
		return relayConnectWait
	}
	return max(relayRideWait, min(relayDownWait, time.Until(deadline)))
}

func (u *relayUp) waitUp(ctx context.Context, deadline time.Time) error {
	u.touch()
	t := time.NewTimer(u.upWait(deadline))
	defer t.Stop()
	for {
		u.mu.Lock()
		st, ch := u.state, u.wake
		u.mu.Unlock()
		switch st {
		case linkUp:
			return nil
		case linkDead:
			return u.deadErr()
		}
		select {
		case <-ch:
		case <-t.C:
			return errRelayDown
		case <-ctx.Done():
			return errRelayDown
		}
	}
}

func (u *relayUp) watchIdle(a *aioaRelay) {
	tick := relayIdle / 4
	if tick > time.Minute {
		tick = time.Minute
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-u.stop:
			return
		case <-t.C:
			u.mu.Lock()
			idle := time.Since(u.lastUse) > relayIdle
			u.mu.Unlock()
			if idle {
				a.drop(u, false)
				return
			}
		}
	}
}

// run 连接, 读到断, 退避 1s→30s (每次乘 2, 连上复位) 再连; 令牌失效就丢掉副本。
func (u *relayUp) run(a *aioaRelay) {
	backoff := relayBackoffMin
	for {
		select {
		case <-u.stop:
			return
		default:
		}
		wasUp, err := u.session()
		if errors.Is(err, errRelayAuth) {
			a.drop(u, true)
			return
		}
		u.mu.Lock()
		if u.state != linkDead {
			u.state = linkDown
			u.conn = nil
			u.notifyLocked()
		}
		u.mu.Unlock()
		if wasUp {
			backoff = relayBackoffMin
			if u.onDown != nil {
				u.onDown()
			}
		}
		select {
		case <-u.stop:
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > relayBackoffMax {
			backoff = relayBackoffMax
		}
	}
}

func (u *relayUp) dialURL() string {
	ws := "ws" + strings.TrimPrefix(u.hub, "http")
	// ro=1: 认 hello 的 listen: false, 没有 listen 的令牌也能连 (HX-AIOA #1730)
	// agents=1: 有 dispatch 的令牌收人员池镜像 (HX-AIOA #1803), 旧 Hub 不认就不推
	q := "relay=1&ro=1&agents=1"
	u.mu.Lock()
	if u.sinceSet {
		c := u.since
		if u.trigHead > c {
			c = u.trigHead
		}
		if u.evHead > c {
			c = u.evHead
		}
		q += "&cursor=" + strconv.FormatInt(c, 10)
	}
	u.mu.Unlock()
	if u.hxoa != "" {
		q += "&hxoa=" + url.QueryEscape(u.hxoa)
	}
	return ws + "/api/v1/ctx/stream?" + q
}

// session 跑一次连接到它断; 返回是否收到过 hello。
func (u *relayUp) session() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), relayConnectWait+6*time.Second)
	c, err := wsDial(ctx, u.dialURL(), http.Header{"Authorization": {"Bearer " + u.token}})
	cancel()
	if err != nil {
		var he *wsHandshakeErr
		if errors.As(err, &he) && (he.Status == 401 || he.Status == 403) {
			return false, errRelayAuth
		}
		return false, err
	}
	u.mu.Lock()
	if u.state == linkDead {
		u.mu.Unlock()
		c.Close()
		return false, errRelayDown
	}
	u.conn = c
	hb := u.heartbeat
	u.mu.Unlock()
	defer c.Close()
	done := make(chan struct{})
	defer close(done)
	up := false
	for {
		c.SetReadDeadline(time.Now().Add(2 * hb))
		op, data, err := c.ReadMessage()
		if err != nil {
			var ce *wsCloseErr
			if errors.As(err, &ce) && ce.Code == relayRevoked {
				return up, errRelayAuth
			}
			return up, err
		}
		if op != wsOpText {
			continue
		}
		if hello := u.onFrame(data); hello {
			u.mu.Lock()
			hb = u.heartbeat
			u.mu.Unlock()
			if !up {
				// hello 带来 Hub 的 heartbeatS 后才起心跳, 否则首轮按默认 30 秒等
				go u.pinger(c, done)
			}
			up = true
		}
	}
}

// pinger 每个心跳周期发一次 PING_TEXT; Hub 的 auto-response 回 PONG_TEXT, 读到任何帧都续上读超时。
func (u *relayUp) pinger(c *wsConn, done chan struct{}) {
	for {
		u.mu.Lock()
		hb := u.heartbeat
		u.mu.Unlock()
		select {
		case <-done:
			return
		case <-u.stop:
			return
		case <-time.After(hb):
			if c.WriteText(relayPingText) != nil {
				return
			}
		}
	}
}

type relayFrame struct {
	T          string            `json:"t"`
	Cursor     int64             `json:"cursor"`
	HeartbeatS int               `json:"heartbeatS"`
	Events     []json.RawMessage `json:"events"`
	Packet     json.RawMessage   `json:"packet"`
	Text       string            `json:"text"`
	What       string            `json:"what"`
	Room       string            `json:"room"`
	MatchCore  bool              `json:"matchCore"`
	Listen     *bool             `json:"listen"`
	Event      json.RawMessage   `json:"event"`
	Model      bool              `json:"model"`
	Mirror     json.RawMessage   `json:"mirror"` // ctx_relay_agents (HX-AIOA #1803)
	Gw         []relayAgentsGw   `json:"gw"`
}

type relayPacketHead struct {
	Cursor  int64 `json:"cursor"`
	Gap     bool  `json:"gap"`
	Trigger struct {
		Room string `json:"room"`
	} `json:"trigger"`
}

// 流事件里副本要用的字段 (HX-AIOA protocol CtxStreamEvent): 按群作废, 过滤 (ctxStreamMatches), 搜索判会不会改结果
type relayEventHead struct {
	Cursor     int64  `json:"cursor"`
	Seq        int64  `json:"seq"`
	Room       string `json:"room"`
	TopicID    *int64 `json:"topicId"`
	From       string `json:"from"`
	FromName   string `json:"fromName"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	MentionsMe bool   `json:"mentionsMe"`
	Msg        json.RawMessage `json:"msg"` // 只给读副本 (HX-AIOA #1794): 原始消息, 按页补
}

// onFrame 处理一帧 JSON; 返回是不是 hello。
func (u *relayUp) onFrame(data []byte) bool {
	var f relayFrame
	if json.Unmarshal(data, &f) != nil {
		return false // PONG_TEXT 等非 JSON 文本
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state == linkDead {
		return false
	}
	switch f.T {
	case "ctx_stream_hello":
		if !u.sinceSet {
			u.sinceSet, u.since = true, f.Cursor
			u.trigHead, u.evHead = f.Cursor, f.Cursor
		}
		if f.HeartbeatS > 0 {
			u.heartbeat = time.Duration(f.HeartbeatS) * time.Second
		}
		u.matchCore = f.MatchCore
		u.model = f.Model
		u.noListen = f.Listen != nil && !*f.Listen
		u.waits.helloLocked(data)
		// 断线期间漏掉的 dirty 帧不会补发, 重连时整个缓存作废
		u.dropLocked(relayGoneHello, func(string, *relayCached) bool { return true })
		// 镜像等 Hub 这条连接的下一帧; 断线时没交回的补读重新排
		u.agents.got = false
		u.armQuotaLocked()
		u.state, u.wasUp = linkUp, true
		u.notifyLocked()
		return true
	case "ctx_stream":
		var fresh []relayEvent
		for _, raw := range f.Events {
			var h relayEventHead
			if json.Unmarshal(raw, &h) != nil || h.Cursor <= u.evHead {
				continue
			}
			fresh = append(fresh, relayEvent{raw: raw, relayEventHead: h})
		}
		u.events = append(u.events, fresh...)
		if n := len(u.events); n > relayEventCap {
			u.evFloor = u.events[n-relayEventCap-1].Cursor
			u.events = append([]relayEvent(nil), u.events[n-relayEventCap:]...)
		}
		if f.Cursor > u.evHead {
			u.evHead = f.Cursor
		}
		if len(fresh) > 0 {
			gen := u.patchEventsLocked(fresh)
			u.dropLocked(relayGoneMsg, func(p string, c *relayCached) bool {
				if c.model != nil {
					// 按页增量的页只看落在这一页的消息: 补上了不作废, 补不上 (原地改的旧条, 没带 msg) 才作废
					if c.patch == gen {
						return false
					}
					for _, e := range fresh {
						if c.model.owns(e.Room, e.TopicID) {
							return true
						}
					}
					return false
				}
				for _, e := range fresh {
					if relayEventDrops(p, c, e) {
						return true
					}
				}
				return false
			})
		}
		u.notifyLocked()
	case "ctx_relay_agents":
		u.onAgentsFrameLocked(f)
	case "ctx_op_snap", "ctx_ask":
		if u.waits.frameLocked(f.T, data) {
			u.notifyLocked()
		}
	case "ctx_trigger":
		var h relayPacketHead
		if json.Unmarshal(f.Packet, &h) != nil || h.Cursor <= u.trigHead {
			return false
		}
		u.trigs = append(u.trigs, relayTrig{packet: f.Packet, text: f.Text, cursor: h.Cursor, room: h.Trigger.Room, gap: h.Gap})
		if n := len(u.trigs); n > relayTrigCap {
			u.trigFloor = u.trigs[n-relayTrigCap-1].cursor
			u.trigs = append([]relayTrig(nil), u.trigs[n-relayTrigCap:]...)
		}
		u.trigHead = h.Cursor
		u.notifyLocked()
	case "ctx_op":
		// 操作状态变了: 桥接监控, 与那个群的回合结果 (接入行与送达随它变, HX-AIOA #1744); 读不出群就作废全部回合结果
		var op struct {
			Room string `json:"room"`
		}
		_ = json.Unmarshal(f.Event, &op)
		if u.waits.frameLocked(f.T, data) {
			u.notifyLocked()
		}
		u.dropLocked(relayGoneOp, func(p string, c *relayCached) bool {
			return p == "/ctx/bridges" || (c.item == relayTurn && (op.Room == "" || c.room == op.Room))
		})
	case "ctx_relay_dirty":
		in := func(c *relayCached) bool { return f.Room == "" || c.room == f.Room }
		if x, ok := relayExact(data); ok && u.dropExactLocked(f.What, f.Room, x) {
			return false
		}
		why := relayGoneDirty + "_" + relayWhatTag(f.What)
		switch f.What {
		case "pdata":
			u.dropLocked(why, func(p string, _ *relayCached) bool { return strings.HasPrefix(p, "/ctx/board") })
		case "topics":
			u.dropLocked(why, func(p string, c *relayCached) bool { return (p == "/ctx/topics" || c.topic > 0) && in(c) })
		case "room":
			// 改, 表情, 投票, 钉: 群尾巴, 议题页, 搜索命中的正文都可能变
			u.dropLocked(why, func(p string, c *relayCached) bool {
				return ((p == "/ctx/messages" || c.topic > 0) && in(c)) || c.search != nil || relayItemHit(c, f.Room)
			})
		case "tasks":
			// 任务群变了, 读防护跟着变 (HX-AIOA #1529, #1557): 搜索, 单个议题, 议题列表, 群尾巴作废
			u.dropLocked(why, relayGuarded)
		case "scope":
			u.dropLocked(why, func(string, *relayCached) bool { return true })
		case "me":
			// ctx/me 取自的令牌行, 直授工作区, 映射或连接令牌写了 (HX-AIOA #1721)
			// 单条回应也过令牌的过滤器, 一并作废 (HX-AIOA #1744)
			u.dropLocked(why, func(p string, c *relayCached) bool { return p == relayMePath || c.item != "" })
		case "row":
			// 令牌看不到的群消息也占搜索读行
			// 引用链的前后窗口也数这些行 (HX-AIOA #1744)
			// 也占议题页与群尾巴的窗口 (HX-AIOA #1794): 带 seq 的挪窗口, 挪不了 (旧条被删, 没带 seq) 作废; 议题里的 (带 topic) 不占搜索
			// seq / topic 单独解析 (同 relayExact): 别的帧同名键换了类型不影响整帧
			var x relayDirtyExact
			_ = json.Unmarshal(data, &x)
			var topic *int64
			if x.Topic > 0 {
				topic = &x.Topic
			}
			gen := u.patchRowLocked(f.Room, topic, x.Seq)
			u.dropLocked(why, func(_ string, c *relayCached) bool {
				if c.model != nil {
					return c.patch != gen && c.model.owns(f.Room, topic)
				}
				return x.Topic == 0 && ((c.search != nil && !c.search.row(f.Room)) || (c.item == relayThread && c.room == f.Room))
			})
		case "turn":
			// 群里多了一条回复 (HX-AIOA #1744), seq 是它回复的那条: 那一回合的结果与那条的引用链; seq 读不出作废这个群的
			var x relayDirtyExact
			_ = json.Unmarshal(data, &x)
			u.dropLocked(why, func(_ string, c *relayCached) bool {
				return (c.item == relayTurn || c.item == relayThread) && (f.Room == "" || c.room == f.Room) && (x.Seq == 0 || c.seq == x.Seq)
			})
		}
	}
	return false
}

// patchEventsLocked 把这批新消息补进落在它们页上的页模型, 全补上的标记本次的 gen (不作废), 返回 gen。
func (u *relayUp) patchEventsLocked(fresh []relayEvent) uint64 {
	u.patchGen++
	gen := u.patchGen
	for k, c := range u.cache {
		if c.model == nil {
			continue
		}
		m, hit, ok := c.model.clone(), false, true
		for _, e := range fresh {
			if !m.owns(e.Room, e.TopicID) {
				continue
			}
			hit = true
			var msg ctxMsg
			if len(e.Msg) == 0 || json.Unmarshal(e.Msg, &msg) != nil || !m.push(e.Seq, &msg) {
				ok = false
				break
			}
		}
		if hit && ok {
			u.repageLocked(k, c, m, gen)
		}
	}
	return gen
}

// patchRowLocked: 令牌看不到的一行占窗口, 挪窗口重渲染。
func (u *relayUp) patchRowLocked(room string, topic *int64, seq int64) uint64 {
	u.patchGen++
	gen := u.patchGen
	if seq <= 0 {
		return gen
	}
	for k, c := range u.cache {
		if c.model == nil || !c.model.owns(room, topic) {
			continue
		}
		if m := c.model.clone(); m.push(seq, nil) {
			u.repageLocked(k, c, m, gen)
		}
	}
	return gen
}

func (u *relayUp) repageLocked(k string, c relayCached, m *relayModel, gen uint64) {
	c.model, c.patch, c.json = m, gen, nil
	if c.jsonKey {
		u.cache[k] = c // json 读的正文补不了, 只更新窗口 (relayRead 见 json 为空不命中)
		return
	}
	text, cur := m.render()
	c.hdr = c.hdr.Clone()
	relayPageBody(&c, text, cur)
	u.cache[k] = c
}

// relayEventDrops: 一条新消息会不会改这条缓存。群尾巴与议题列表按群; 单个议题只看它自己的消息; 搜索见 relaySearch.keep。
func relayEventDrops(p string, c *relayCached, e relayEvent) bool {
	switch {
	case c.search != nil:
		return !c.search.keep(e)
	case c.topic > 0:
		return e.TopicID != nil && *e.TopicID == c.topic
	case p == "/ctx/topics" || p == "/ctx/messages":
		return c.room == "" || c.room == e.Room
	case c.item == relayThread:
		return c.room == e.Room
	}
	return false
}

// dropLocked 作废命中的缓存条目并记下原因 (why: dirty_msg / dirty_op / dirty_hello / dirty_<what>); match 拿到路径与条目 (条目的 room: 单个议题取回应头, 其余取查询里的 room)。
// 有在途取数时把这次作废记下, 取回后只有命中那条键才不存 (HX-AIOA #1794)。
func (u *relayUp) dropLocked(why string, match func(path string, c *relayCached) bool) {
	u.dropSeq++
	if u.inflight > 0 {
		if len(u.drops) >= relayDropCap {
			u.drops = []relayDrop{{seq: u.dropSeq, why: relayGoneDirty + "_many", match: func(string, *relayCached) bool { return true }}}
		} else {
			u.drops = append(u.drops, relayDrop{seq: u.dropSeq, why: why, match: match})
		}
	}
	for k, c := range u.cache {
		p, _, _ := strings.Cut(k, "?")
		if match(p, &c) {
			delete(u.cache, k)
			u.goneLocked(k, why)
		}
	}
}

// fetchBeginLocked: 开始一次去 Hub 取数, 返回此刻的作废序号。
func (u *relayUp) fetchBeginLocked() uint64 {
	u.inflight++
	return u.dropSeq
}

// fetchEndLocked: 取数结束; 返回取数期间命中这条 (路径, 条目) 的作废原因, 没有为空。没有在途的了就清掉记录。
func (u *relayUp) fetchEndLocked(since uint64, path string, c *relayCached) string {
	why := ""
	if c != nil {
		for i := range u.drops {
			if d := u.drops[i]; d.seq > since && d.match(path, c) {
				why = d.why
				break
			}
		}
	}
	if u.inflight--; u.inflight <= 0 {
		u.inflight, u.drops = 0, nil
	}
	return why
}

// relayWhatTag: ctx_relay_dirty 的 what 收成计量里的短标记 (只认已知的, 其余记 other, 原因串要满足 ^[a-z_]{1,32}$)
func relayWhatTag(what string) string {
	switch what {
	case "pdata", "topics", "room", "tasks", "scope", "me", "row", "turn":
		return what
	}
	return "other"
}

// goneLocked 记一条缓存为什么不在 (条数有上限, 满了随便挤掉一条, 只影响计量里的原因)。
func (u *relayUp) goneLocked(k, why string) {
	if _, ok := u.gone[k]; !ok && len(u.gone) >= relayGoneCap {
		// 满了挤掉一条 (不整表清: 整表清后那些键再读都记成 miss_new, 原因看不出来)
		for old := range u.gone {
			delete(u.gone, old)
			break
		}
	}
	u.gone[k] = why
}
