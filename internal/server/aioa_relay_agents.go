package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 人员池读副本 (HX-AIOA #1803, 契约 HX-AIOA docs/api/ctx-relay.md): Hub 经 relay 流推 ctx_relay_agents (颁发人调度状态与额度读数簿的镜像 + 各网关直连地址与令牌),
// hxoad 存着, 给 CLI 两个接口; 合成在 CLI (与 Hub 同一份协议代码), 这里只取网关与记补读:
//
//	GET /v1/aioa/ctx/agents/src[?quota=1]             镜像 + 现取的各网关 /workspace (原样) + 还没交回 Hub 的补读; quota=1 再带整份额度 (#1766, 见 aioa_relay_whole.go)
//	GET /v1/aioa/ctx/agents/fill?wait=<ms>&id=<网关>:<账号>  照 Worker 的取法直取单账号额度, 等到 wait 为止回已到的, 晚到的记着
//
// 补读结果攒一批 (最多 relayQuotaDelay) 经 relay 连接上行 ctx_relay_quota 交回 Hub, Hub 照 Worker 代取送回同样读进读数簿; 不新增轮询。
// 网关直连令牌只留在内存, 不给 CLI。

const (
	relayAgentsWS     = 15 * time.Second // 同 HX-AIOA CLOUD_AGENT_TIMEOUT_MS
	relayAgentsQuota  = 30 * time.Second // 同 HX-AIOA QUOTA_LATER_MS: 单账号额度取法的超时
	relayAgentsWaitMx = 10 * time.Second
	relayAgentsIDsMax = 64
	relayAgentsConc   = 4                // 同 HX-AIOA FILL_CONCURRENCY
	relayReadKeep     = 15 * time.Minute // 补读结果在副本里留多久 (Hub 镜像早已带上)
	relayQuotaMax     = 200              // 同 HX-AIOA CTX_RELAY_QUOTA_MAX
	relayCodeAgents   = "agents_wait"
	relayCodeNoAgents = "agents_none"
)

// 测试里调短
var relayQuotaDelay = 60 * time.Second

// 云端接口的错误照原文透传的状态 (同 HX-AIOA cloud-agent/service.ts PASS)
var relayAgentsPass = map[int]bool{400: true, 401: true, 403: true, 404: true, 409: true, 402: true, 429: true}

type relayAgentsGw struct {
	ID    string `json:"id"`
	Base  string `json:"base"`
	Token string `json:"token"`
}

// relayRead 同 HX-AIOA protocol AgentsRead: q 是网关原样回的读数, error 是失败原因, soft 是超时, 连不上或上游慢 (Hub 短退避, 同 failKind)
type relayRead struct {
	Gateway   string          `json:"gateway"`
	AccountID string          `json:"accountId"`
	Q         json.RawMessage `json:"q,omitempty"`
	Error     *string         `json:"error,omitempty"`
	Soft      bool            `json:"soft,omitempty"`
	At        int64           `json:"at"`
}

// 网关回这几种是上游慢或出口在切 (同 HX-AIOA quota-known.ts SOFT_STATUS)
var relaySoftStatus = map[int]bool{408: true, 429: true, 502: true, 504: true}

// relayAgents 是一把令牌的人员池副本 (挂在 relayUp 上, 用 relayUp.mu)
type relayAgents struct {
	got     bool            // 这条连接收到过镜像帧
	mirror  json.RawMessage // null: 这把令牌不能调度
	gws     []relayAgentsGw
	reads   []relayRead           // 还在副本里的补读 (给 CLI 合成)
	pending []relayRead           // 还没交回 Hub 的
	whole   map[string]relayWhole // 还没交回 Hub 的整份额度 (每个网关留最新一份, #1766)
	notes   []relayNote           // 还没交回 Hub 的跨群读记账 (HX-AIOA #2109), 随同一帧上行
	timer   *time.Timer
}

// relayNote: 命中有任务群的读, 让 CF 照读的时刻记跨群读 (HX-AIOA #2109 CtxRelayNote); 原来每次一帧 ctx_relay_read, 现在攒进每令牌每分钟一帧的 ctx_relay_quota
type relayNote struct {
	What  string   `json:"what"`
	Q     string   `json:"q"`
	Rooms []string `json:"rooms"`
	At    int64    `json:"at"`
}

func (u *relayUp) onAgentsFrameLocked(f relayFrame) {
	u.agents.got = true
	u.agents.mirror = f.Mirror
	u.agents.gws = f.Gw
	if u.persist != nil {
		u.persist(u.key, f.Mirror, f.Gw)
	}
}

func (u *relayUp) gwOfLocked(id string) (relayAgentsGw, bool) {
	for _, g := range u.agents.gws {
		if g.ID == id {
			return g, true
		}
	}
	return relayAgentsGw{}, false
}

func (s *Server) relayAgentsSrc(w http.ResponseWriter, r *http.Request, tok string) {
	u, err := s.relayEnsure(r.Context(), tok, nil, time.Time{})
	if err != nil {
		// 上游没连上 (HX-AIOA #2019): 有落盘的镜像就照它直连网关答, 不让 CLI 回落 CF
		if m, gws, at, ok := s.relayDisk().get(relayKey(tok)); ok && len(m) > 0 && string(m) != "null" {
			s.relayAgentsWrite(w, r, nil, m, gws, []relayRead{}, at)
			return
		}
		relayErr(w, err)
		return
	}
	// 刚连上时镜像帧紧跟 hello, 等一小会
	deadline := time.Now().Add(relayConnectWait)
	for {
		u.mu.Lock()
		got := u.agents.got
		u.mu.Unlock()
		if got || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	u.mu.Lock()
	a := u.agents
	gws := append([]relayAgentsGw(nil), a.gws...)
	cut := time.Now().Add(-relayReadKeep).UnixMilli()
	reads := []relayRead{}
	for _, x := range a.reads {
		if x.At >= cut {
			reads = append(reads, x)
		}
	}
	u.mu.Unlock()
	if !a.got {
		// Hub 还没推镜像 (HX-AIOA #2019): 落盘的那份没过期就照它答
		if m, dg, at, ok := s.relayDisk().get(u.key); ok && len(m) > 0 && string(m) != "null" {
			s.relayAgentsWrite(w, r, u, m, dg, reads, at)
			return
		}
		relayFail(w, 409, relayCodeAgents, "人员池镜像还没到, 请读 Hub")
		return
	}
	if len(a.mirror) == 0 || string(a.mirror) == "null" {
		relayFail(w, 409, relayCodeNoAgents, "这把令牌不能调度, 请读 Hub")
		return
	}
	s.relayAgentsWrite(w, r, u, a.mirror, gws, reads, 0)
}

// relayAgentsWrite 回副本包: ws=0 只要镜像 (桥接监控, HX-AIOA #2019) 不取网关; disk 非零是落盘镜像的时刻 (回 diskAt, 头 X-Aioa-Relay: disk); u 为 nil (上游没连上) 时取到的整份不交回。
func (s *Server) relayAgentsWrite(w http.ResponseWriter, r *http.Request, u *relayUp, mirror json.RawMessage, gws []relayAgentsGw, reads []relayRead, disk int64) {
	hit := "hit"
	if disk > 0 {
		hit = "disk"
	}
	body := map[string]any{"mirror": mirror, "gw": map[string]any{}, "reads": reads}
	if disk > 0 {
		body["diskAt"] = disk
	}
	if r.URL.Query().Get("ws") == "0" {
		w.Header().Set(relayHeader, hit)
		writeJSON(w, 200, body)
		return
	}
	withQuota := r.URL.Query().Get("quota") == "1"
	out := map[string]any{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, g := range gws {
		wg.Add(1)
		go func(g relayAgentsGw) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), relayAgentsWS)
			defer cancel()
			var whole chan map[string]any
			if withQuota {
				whole = make(chan map[string]any, 1)
				go func() { whole <- wholeOf(g) }()
			}
			body, msg, _ := relayGwGet(ctx, g, "/workspace", relayAgentsWS)
			o := map[string]any{"ws": body}
			if msg != nil {
				o = map[string]any{"wsError": *msg}
			}
			if whole != nil {
				q := <-whole
				for k, v := range q {
					if k != "slot" {
						o[k] = v
					}
				}
				if s, _ := q["slot"].(*relayWholeSlot); s != nil && msg == nil && u != nil {
					u.handBackWhole(s, g.ID, body)
					// 没等到的在后台取完: 同主 DO 后台取完进缓存再记读数, 交回也照常排
					if f := s.waitOf(); f != nil && q["quotaPending"] == true {
						go func() { <-f; u.handBackWhole(s, g.ID, body) }()
					}
				}
			}
			mu.Lock()
			defer mu.Unlock()
			out[g.ID] = o
		}(g)
	}
	wg.Wait()
	body["gw"] = out
	w.Header().Set(relayHeader, hit)
	writeJSON(w, 200, body)
}

// relayGwGet 照 Hub 的 callWith 取一次网关: 成功给原样 JSON; 失败给与 Hub 同样的文字 (超时, 连不上, PASS 状态用网关原文, 其余 云端接口返回 <状态>), soft 同 Hub failKind。
func relayGwGet(ctx context.Context, g relayAgentsGw, path string, limit time.Duration) (json.RawMessage, *string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.Base+path, nil)
	if err != nil {
		m := "连不上云端: " + err.Error()
		return nil, &m, true
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	resp, err := relayGwHTTP.Do(req)
	if err != nil {
		m := "连不上云端: " + err.Error()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// 同 HX-AIOA cloudTimeoutText
			m = "云端 GET " + path + " " + strconv.Itoa(int(limit/time.Second)) + " 秒没回 (超时), 网关可能已经收下"
		}
		return nil, &m, true
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(io.LimitReader(resp.Body, wsMaxMessage))
	var parsed map[string]any
	okJSON := json.Unmarshal(text, &parsed) == nil && parsed != nil
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && okJSON && parsed["ok"] != false {
		return text, nil, false
	}
	msg := ""
	if okJSON {
		if e, ok := parsed["error"].(map[string]any); ok {
			msg, _ = e["message"].(string)
		} else if e, ok := parsed["error"].(string); ok {
			msg = e
		}
	}
	if msg == "" {
		msg = string(text)
		if len(msg) > 200 {
			msg = msg[:200]
		}
	}
	if !relayAgentsPass[resp.StatusCode] || msg == "" {
		msg = "云端接口返回 " + strconv.Itoa(resp.StatusCode)
	}
	return nil, &msg, relaySoftStatus[resp.StatusCode] && strings.HasPrefix(msg, "云端接口返回 ")
}

var relayGwHTTP = &http.Client{}

func (s *Server) relayAgentsFill(w http.ResponseWriter, r *http.Request, tok string) {
	q := r.URL.Query()
	wait, err := strconv.Atoi(q.Get("wait"))
	if err != nil || wait < 0 {
		wait = 0
	}
	waitD := time.Duration(wait) * time.Millisecond
	if waitD > relayAgentsWaitMx {
		waitD = relayAgentsWaitMx
	}
	ids := q["id"]
	if len(ids) == 0 || len(ids) > relayAgentsIDsMax {
		relayFail(w, 400, "bad_request", "id 要给 1 到 64 个 <网关>:<账号>")
		return
	}
	u, err := s.relayEnsure(r.Context(), tok, nil, time.Time{})
	if err != nil {
		relayErr(w, err)
		return
	}
	type job struct {
		g   relayAgentsGw
		acc string
	}
	var jobs []job
	_, gws0, _, _ := s.relayDisk().get(u.key)
	u.mu.Lock()
	for _, id := range ids {
		gw, acc, ok := strings.Cut(id, ":")
		g, known := u.gwOfLocked(gw)
		if !known && !u.agents.got {
			g, known = diskGw(gws0, gw)
		}
		if !ok || acc == "" || !known {
			u.mu.Unlock()
			relayFail(w, 409, relayCodeAgents, "网关不在镜像里, 请读 Hub")
			return
		}
		jobs = append(jobs, job{g, acc})
	}
	u.mu.Unlock()
	done := make(chan relayRead, len(jobs))
	sem := make(chan struct{}, relayAgentsConc)
	for _, j := range jobs {
		go func(j job) {
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), relayAgentsQuota)
			defer cancel()
			body, msg, soft := relayGwGet(ctx, j.g, "/accounts/"+url.PathEscape(j.acc)+"/quota", relayAgentsQuota)
			x := relayRead{Gateway: j.g.ID, AccountID: j.acc, Q: body, Error: msg, Soft: soft, At: time.Now().UnixMilli()}
			u.noteRead(x)
			done <- x
		}(j)
	}
	got := []relayRead{}
	t := time.NewTimer(waitD)
	defer t.Stop()
	for len(got) < len(jobs) {
		select {
		case x := <-done:
			got = append(got, x)
			continue
		case <-t.C:
		case <-r.Context().Done():
		}
		break
	}
	w.Header().Set(relayHeader, "hit")
	writeJSON(w, 200, map[string]any{"reads": got})
}

// noteRead 记下一个补读结果: 给之后的 CLI 合成, 并排进下一批交回 Hub。
func (u *relayUp) noteRead(x relayRead) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state == linkDead {
		return
	}
	cut := time.Now().Add(-relayReadKeep).UnixMilli()
	keep := u.agents.reads[:0]
	for _, r := range u.agents.reads {
		if r.At >= cut && !(r.Gateway == x.Gateway && r.AccountID == x.AccountID) {
			keep = append(keep, r)
		}
	}
	u.agents.reads = append(keep, x)
	u.agents.pending = append(u.agents.pending, x)
	u.armQuotaLocked()
}

// wholeOf 一个网关的整份额度字段: quota (原样) 与 quotaAt, pending 时 quotaPending, 失败时 quotaError
func wholeOf(g relayAgentsGw) map[string]any {
	body, at, pending, errMsg, s := relayWholeGet(g)
	if errMsg != nil {
		return map[string]any{"quotaError": *errMsg}
	}
	o := map[string]any{"slot": s}
	if body != nil {
		o["quota"], o["quotaAt"] = body, at
	}
	if pending {
		o["quotaPending"] = true
	}
	return o
}

func (u *relayUp) armQuotaLocked() {
	if u.agents.timer != nil || (len(u.agents.pending) == 0 && len(u.agents.whole) == 0 && len(u.agents.notes) == 0) {
		return
	}
	u.agents.timer = time.AfterFunc(relayQuotaDelay, u.flushQuota)
}

// flushQuota 把攒着的补读结果交回 Hub (一帧最多 relayQuotaMax 条); 连接不在就留着, 重连 hello 后再排。
func (u *relayUp) flushQuota() {
	u.mu.Lock()
	u.agents.timer = nil
	c := u.conn
	if c == nil || u.state != linkUp || (len(u.agents.pending) == 0 && len(u.agents.whole) == 0 && len(u.agents.notes) == 0) {
		u.mu.Unlock()
		return
	}
	n := len(u.agents.pending)
	if n > relayQuotaMax {
		n = relayQuotaMax
	}
	batch := append([]relayRead{}, u.agents.pending[:n]...)
	u.agents.pending = append([]relayRead(nil), u.agents.pending[n:]...)
	wholes := []relayWhole{}
	for _, x := range u.agents.whole {
		wholes = append(wholes, x)
	}
	u.agents.whole = nil
	m := len(u.agents.notes)
	if m > relayQuotaMax {
		m = relayQuotaMax
	}
	notes := append([]relayNote{}, u.agents.notes[:m]...)
	u.agents.notes = append([]relayNote(nil), u.agents.notes[m:]...)
	u.mu.Unlock()
	f := map[string]any{"t": "ctx_relay_quota", "reads": batch}
	if len(wholes) > 0 {
		f["whole"] = wholes
	}
	if len(notes) > 0 {
		f["notes"] = notes
	}
	b, _ := json.Marshal(f)
	u.mu.Lock()
	defer u.mu.Unlock()
	if c.WriteText(string(b)) != nil {
		u.agents.pending = append(batch, u.agents.pending...)
		u.agents.notes = append(notes, u.agents.notes...)
		for _, x := range wholes {
			if u.agents.whole == nil {
				u.agents.whole = map[string]relayWhole{}
			}
			if _, newer := u.agents.whole[x.Gateway]; !newer {
				u.agents.whole[x.Gateway] = x
			}
		}
	}
	u.armQuotaLocked()
}

func diskGw(gws []relayAgentsGw, id string) (relayAgentsGw, bool) {
	for _, g := range gws {
		if g.ID == id {
			return g, true
		}
	}
	return relayAgentsGw{}, false
}
