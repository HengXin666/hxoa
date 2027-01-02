package cloudagent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Service is the plugin: its config, one hub per gateway and the followed items.
type Service struct {
	Store  *Store
	HTTP   *http.Client          // nil uses http.DefaultClient
	Notify func(tok, msg string) // queues a notice for a sender's next call
	// Reprompt renders a linked token's connection prompt again, minting a
	// token with the same scope when it is gone; nil means no reconnect
	Reprompt func(tokenID string, sc LinkScope) (InitPrompt, error)

	mu       sync.Mutex
	hubs     map[string]*hub
	pend     *pendStore
	watch    []func(gw, key string)
	loopOnce sync.Once
	closed   chan struct{}
	quota    map[string]*quotaBook // by gateway id
	dir      string                // data dir; "" keeps no quota readings on disk
	Aioa     *AioaSync             // reports every followed message to HX-AIOA (aioasync.go)
}

// New opens the config and the followed items in dataDir; with items left
// from before a restart their follow-up starts at once.
func New(dataDir string) (*Service, error) {
	st, err := OpenStore(dataDir)
	if err != nil {
		return nil, err
	}
	s := &Service{Store: st, hubs: map[string]*hub{}, pend: openPend(dataDir), closed: make(chan struct{}), quota: map[string]*quotaBook{}, dir: dataDir}
	s.pend.onCovered = s.coveredNotice
	if s.Aioa, err = openAioa(dataDir, s.pend, s.notify); err != nil {
		return nil, err
	}
	if len(s.pend.pendingOn("", "")) > 0 {
		s.start()
	}
	return s, nil
}

func (s *Service) start() { s.loopOnce.Do(func() { go s.loop() }) }

// Close ends the follow-up and every stream, and writes the quota readings.
func (s *Service) Close() {
	s.mu.Lock()
	select {
	case <-s.closed:
		s.mu.Unlock()
		return
	default:
	}
	close(s.closed)
	s.Aioa.close()
	s.pend.mu.Lock()
	if s.pend.dirty { // progress is saved lazily: keep the last of it
		s.pend.saveLocked()
	}
	s.pend.mu.Unlock()
	for _, h := range s.hubs {
		h.close()
	}
	var books []*quotaBook
	for _, b := range s.quota {
		books = append(books, b)
	}
	s.mu.Unlock()
	for _, b := range books {
		b.close()
	}
}

// Off is the error every agent route gives while the plugin is off.
var Off = notFound("云 Agent 插件没开: 到面板「云 Agent」页 打开")

// Enabled reports the global switch.
func (s *Service) Enabled() bool { return s.Store.Enabled() }

// hubFor is the gateway's hub; a changed base or token starts a new one.
func (s *Service) hubFor(g Gateway) *hub {
	s.start()
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.hubs[g.ID]
	if h != nil && (h.g.Base != g.Base || h.g.Token != g.Token) {
		h.close()
		h = nil
	}
	if h == nil {
		select {
		case <-s.closed:
			h = newHub(s, g)
			h.state = streamDown // closed: reads go upstream, no stream
			return h
		default:
		}
		h = newHub(s, g)
		s.hubs[g.ID] = h
	}
	return h
}

func (s *Service) hubByID(id string) (*hub, error) {
	g, err := s.Store.Lookup(id)
	if err != nil {
		return nil, err
	}
	return s.hubFor(g), nil
}

func (s *Service) watchers() []func(gw, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]func(gw, key string){}, s.watch...)
}

// onChange calls fn whenever a session's cache changes.
func (s *Service) onChange(fn func(gw, key string)) {
	s.mu.Lock()
	s.watch = append(s.watch, fn)
	s.mu.Unlock()
}

// Target is one session on one gateway, resolved once at the boundary.
type Target struct {
	Gateway Gateway
	Account string
	Session string
}

func (t Target) key() string { return t.Account + "/" + t.Session }

// Session resolves a gateway key, an account and a session into a Target.
func (s *Service) Session(ctx context.Context, gw, account, session string) (Target, error) {
	account, session = strings.TrimSpace(account), strings.TrimSpace(session)
	if account == "" || session == "" {
		return Target{}, badRequest("要给 account 和 session")
	}
	g, err := s.gatewayFor(ctx, gw, account)
	if err != nil {
		return Target{}, err
	}
	return Target{Gateway: g, Account: account, Session: session}, nil
}

// Gateways lists the gateways as agents see them.
func (s *Service) Gateways() []proto.CloudGateway {
	out := []proto.CloudGateway{}
	for _, g := range s.Store.Gateways() {
		out = append(out, proto.CloudGateway{ID: g.ID, Name: g.Name, Base: g.Base})
	}
	return out
}

func agentOf(b obj) proto.CloudAgent {
	a := proto.CloudAgent{ID: str(b["id"]), Name: str(b["name"]), Platform: str(b["platformId"]), Account: str(b["activeAccountId"]),
		Session: str(b["activeSessionId"]), SessionTitle: str(b["activeSessionTitle"])}
	if a.Name == "" {
		a.Name = a.ID
	}
	if b["activityBusy"] == true {
		a.Status = "busy"
	}
	return a
}

// agents is the bots of a gateway whose group may be dispatched.
func (s *Service) agents(ctx context.Context, g Gateway) ([]proto.CloudAgent, error) {
	all, ok, err := s.roster(ctx, g)
	if err != nil {
		return nil, err
	}
	out := []proto.CloudAgent{}
	for i, a := range all {
		if ok[i] {
			out = append(out, a)
		}
	}
	return out, nil
}

// Agents lists the bots of a gateway; with none named and several, of every
// gateway, each marked with its own.
func (s *Service) Agents(ctx context.Context, gw string) ([]proto.CloudAgent, error) {
	gs := s.Store.Gateways()
	if gw != "" || len(gs) <= 1 {
		g, err := s.Store.Lookup(gw)
		if err != nil {
			return nil, err
		}
		return s.agents(ctx, g)
	}
	out := []proto.CloudAgent{}
	var firstErr error
	for _, g := range gs {
		list, err := s.agents(ctx, g)
		if err != nil {
			firstErr = err
			continue
		}
		for _, a := range list {
			a.Gateway, a.GatewayName = g.ID, g.Name
			out = append(out, a)
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// agent finds one bot by id, or by name (any case when only one matches).
func (s *Service) agent(ctx context.Context, g Gateway, key string) (proto.CloudAgent, error) {
	all, ok, err := s.roster(ctx, g)
	if err != nil {
		return proto.CloudAgent{}, err
	}
	var list []proto.CloudAgent
	for i, a := range all {
		if ok[i] {
			list = append(list, a)
		}
	}
	if i := findAgent(all, key); i >= 0 {
		if !ok[i] {
			return proto.CloudAgent{}, closedGroup(g, []string{groupLabel(all[i])}, list)
		}
		return all[i], nil
	}
	var ids []string
	for _, a := range list {
		ids = append(ids, a.ID+" ("+a.Name+")")
	}
	if len(ids) == 0 {
		return proto.CloudAgent{}, notFound("网关 " + g.Name + " 上没有云 Agent " + key + ", 这条网关上还没有任何云 Agent: 先在 BotArk 里加一个")
	}
	return proto.CloudAgent{}, notFound("网关 " + g.Name + " 上没有云 Agent " + key + "; " + TargetHint + "; 可用的: " + idList(ids) + map[bool]string{true: " (hxoa cloud agents 列出)"}[len(ids) <= 10])
}

// Sessions lists an account's sessions; an agent id or name means its account.
func (s *Service) Sessions(ctx context.Context, gw, account string) ([]proto.CloudSession, error) {
	if account = strings.TrimSpace(account); account == "" {
		return nil, badRequest("要给 account")
	}
	g, err := s.gatewayFor(ctx, gw, account)
	if err != nil {
		return nil, err
	}
	if all, _, err := s.roster(ctx, g); err == nil && !hasAccountOf(all, account) {
		if i := findAgent(all, account); i >= 0 && all[i].Account != "" {
			account = all[i].Account
		}
	}
	if err := s.accountAllowed(ctx, g, account); err != nil {
		return nil, err
	}
	rows, err := s.hubFor(g).projectList(ctx, account)
	if err != nil {
		return nil, err
	}
	out := []proto.CloudSession{}
	for _, p := range rows {
		if id := str(p["id"]); id != "" {
			out = append(out, proto.CloudSession{ID: id, Title: str(p["title"]), Status: strings.ToLower(str(p["status"]))})
		}
	}
	return out, nil
}

func hasAccountOf(list []proto.CloudAgent, account string) bool {
	for _, a := range list {
		if a.Account == account {
			return true
		}
	}
	return false
}

// LockedCode is BotArk's error code for an account locked for local use.
const LockedCode = "account_locked_local_only"

func lockedErr(account string) *Error {
	return &Error{Status: 403, Code: proto.CodeCloudAgent, Upstream: LockedCode,
		Msg: "账号 " + account + " 在 BotArk 上锁定为仅本地使用, 远程发不出去: 到锁定它的那台桌面 BotArk 上用或解除锁定, 或换一个没锁的云 Agent (hxoa cloud status 看各账号)"}
}

// checkAccount refuses an account the stream reports locked.
func (h *hub) checkAccount(account string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.locked[account] {
		return lockedErr(account)
	}
	return nil
}

// upstreamErr turns BotArk's lock refusal into the same clear error, and a
// gateway error (Cloudflare's "error code: 502", no answer) into one that
// names the account and the step that failed.
func upstreamErr(err error, account, step string) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	if e.Upstream == LockedCode {
		return lockedErr(firstOf(account, "这个"))
	}
	if e.Gateway() && step != "" {
		how := "没有应答"
		if !e.noAnswer {
			how = fmt.Sprintf("HTTP %d", e.HTTP)
		}
		return &Error{Status: 502, Code: proto.CodeCloudAgent, HTTP: e.HTTP, noAnswer: e.noAnswer,
			Msg: fmt.Sprintf("BotArk 给账号 %s %s失败 (%s), 换个 Agent 或稍后再试", firstOf(account, "?"), step, how)}
	}
	return err
}

// Send posts text and follows the reply for from; it waits only when asked.
func (s *Service) Send(ctx context.Context, req proto.CloudSendReq, from string) (proto.CloudSent, error) {
	g, err := s.gatewayFor(ctx, req.Gateway, firstOf(req.Agent, req.Account))
	if err != nil {
		return proto.CloudSent{}, err
	}
	if strings.TrimSpace(req.Text) == "" {
		return proto.CloudSent{}, badRequest("text 不能为空")
	}
	h := s.hubFor(g)
	c := h.client()
	account, session, name, bot := strings.TrimSpace(req.Account), strings.TrimSpace(req.Session), "", ""
	switch {
	case req.Agent != "":
		a, err := s.agent(ctx, g, req.Agent)
		if err != nil {
			return proto.CloudSent{}, err
		}
		account, name, bot = a.Account, a.Name, a.ID
		if session == "" {
			session = a.Session
		}
	case account == "" || session == "":
		return proto.CloudSent{}, badRequest("要给 agent, 或 account 加 session")
	default:
		if err := s.accountAllowed(ctx, g, account); err != nil {
			return proto.CloudSent{}, err
		}
		name = s.nameOf(ctx, g, account)
	}
	if err := h.checkAccount(account); err != nil {
		return proto.CloudSent{}, err
	}
	if session != "" {
		h.messages(ctx, account, session) // the stream keeps it current from here
	}
	mark, done := h.mark(account + "/" + session)
	defer done()
	var got sent
	if bot != "" {
		got, err = c.PostBot(ctx, bot, session, req.Text)
	} else {
		got, err = c.PostProject(ctx, account, session, req.Text)
	}
	if err != nil {
		return proto.CloudSent{}, upstreamErr(err, account, "发消息")
	}
	if got.session != session {
		mark = -1
	}
	t := Target{Gateway: g, Account: got.account, Session: got.session}
	h.sent(t.key(), canon(got.messageID), req.Text, mark)
	done()
	it := &item{Tok: from, CloudItem: proto.CloudItem{MessageID: canon(got.messageID), Gateway: g.ID, Account: t.Account, Session: t.Session,
		Agent: name, State: "pending", At: time.Now().UnixMilli()}, meta: meta{Text: clip(req.Text, proto.AioaTextMax)}}
	return s.follow1(ctx, h, t, it, req.Text, mark, from, req.Wait)
}

// follow1 records a sent message in the cache, follows the reply it (the
// message, or the task a stand-in waits for) names and waits when asked.
func (s *Service) follow1(ctx context.Context, h *hub, t Target, it *item, text string, mark int, from string, wait int) (proto.CloudSent, error) {
	sentID := firstOf(it.InitID, it.MessageID)
	mid := it.MessageID
	out := proto.CloudSent{Account: t.Account, Session: t.Session, MessageID: mid, CloudReply: proto.CloudReply{Pending: true, Connecting: it.Connecting}}
	if sentID == "" || t.Account == "" || t.Session == "" {
		return out, nil
	}
	h.sent(t.key(), sentID, text, mark)
	it.checked = time.Now()
	s.pend.add(it)
	if it.Connecting != 0 && it.TokenID != "" && s.pend.seen(it.TokenID) {
		s.due(it.Gateway, mid, "connected") // it connected while the prompt was being posted
	}
	s.settle(h, t.key())
	if wait <= 0 {
		return out, nil
	}
	s.pend.mu.Lock()
	s.pend.waiting[from]++
	s.pend.mu.Unlock()
	defer func() {
		s.pend.mu.Lock()
		s.pend.waiting[from]--
		s.pend.mu.Unlock()
	}()
	o, err := s.Wait(ctx, t, mid, WaitFor(wait), true)
	if err != nil {
		return out, err
	}
	out.CloudReply = o.Wire()
	if o.MessageID != "" {
		out.MessageID = o.MessageID // the task went out during the wait
	}
	return out, nil
}

// Reply matches messageID in the session's cache.
func (s *Service) Reply(ctx context.Context, t Target, messageID string) (Outcome, error) {
	if strings.TrimSpace(messageID) == "" {
		return Outcome{}, badRequest("要给 message_id")
	}
	if err := s.accountAllowed(ctx, t.Gateway, t.Account); err != nil {
		return Outcome{}, err
	}
	h := s.hubFor(t.Gateway)
	list, err := h.messages(ctx, t.Account, t.Session)
	if err != nil {
		return Outcome{}, err
	}
	asked := canon(strings.TrimSpace(messageID))
	mid, waiting := s.pend.resolve(t.Gateway.ID, asked)
	if waiting != nil {
		return Outcome{Pending: true, Connecting: waiting.Connecting}, nil
	}
	o := s.outcome(t.Gateway.ID, t.key(), list, mid)
	if mid != asked {
		o.MessageID = mid
	}
	if !o.Pending {
		s.settleItems(h, t.key()) // a turn that ended by going quiet has no event to settle it
	}
	return o, nil
}

// Messages is the newest messages of a session, 50 by default and 200 at most.
func (s *Service) Messages(ctx context.Context, t Target, limit int) ([]proto.CloudMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, CacheDepth)
	if err := s.accountAllowed(ctx, t.Gateway, t.Account); err != nil {
		return nil, err
	}
	list, err := s.hubFor(t.Gateway).messages(ctx, t.Account, t.Session)
	if err != nil {
		return nil, err
	}
	list = visible(list)
	if len(list) > limit {
		list = list[len(list)-limit:]
	}
	out := []proto.CloudMessage{}
	for _, e := range list {
		out = append(out, e.msg)
	}
	return out, nil
}

// Stop forwards a stop; ok false with nil error means BotArk has no stop.
func (s *Service) Stop(ctx context.Context, t Target) (proto.CloudStopped, error) {
	if err := s.accountAllowed(ctx, t.Gateway, t.Account); err != nil {
		return proto.CloudStopped{}, err
	}
	ok, err := s.hubFor(t.Gateway).client().Stop(ctx, t.Account, t.Session)
	if err != nil {
		return proto.CloudStopped{}, err
	}
	return proto.CloudStopped{OK: ok, Unsupported: !ok}, nil
}

// StatusQuotaBudget bounds how long one status call waits for the first
// quota reading of an account never read; it shows QuotaPending instead.
// An account read before answers at once, however old its reading.
var StatusQuotaBudget = 1500 * time.Millisecond

// Status is every gateway's health and the sender's followed items;
// filter, when set, keeps items of that agent, account or account/session.
// A gateway lists only the accounts of allowed groups that tok's sends used,
// with their quota, and counts the rest: a BotArk can hold hundreds.
func (s *Service) Status(ctx context.Context, tok, filter string) proto.CloudStatus {
	out := proto.CloudStatus{Gateways: []proto.CloudHealth{}, Items: []proto.CloudItem{}}
	mine := s.pend.mine(tok)
	qctx, cancel := context.WithTimeout(ctx, StatusQuotaBudget)
	defer cancel()
	for _, g := range s.Store.Gateways() {
		s.mu.Lock()
		h := s.hubs[g.ID]
		s.mu.Unlock()
		if h == nil {
			out.Gateways = append(out.Gateways, proto.CloudHealth{ID: g.ID, Name: g.Name, Stream: streamIdle})
			continue
		}
		hl := h.health()
		used := map[string]bool{}
		for _, it := range mine {
			if it.Gateway == g.ID {
				used[it.Account] = true
			}
		}
		allowed := s.allowedAccounts(qctx, g)
		var keep []proto.CloudAccount
		for _, a := range hl.Accounts {
			if used[a.ID] && (allowed == nil || allowed[a.ID]) {
				keep = append(keep, a)
			}
		}
		hl.OtherAccounts = len(hl.Accounts) - len(keep)
		hl.Accounts = keep
		s.withQuota(qctx, g, hl.Accounts)
		out.Gateways = append(out.Gateways, hl)
	}
	for _, it := range mine {
		if filter == "" || filter == it.Agent || filter == it.Account || filter == it.where() || it.is(canon(filter)) {
			if it.State == "pending" {
				it.Unmatched = s.unmatched(it)
			}
			out.Items = append(out.Items, it.CloudItem)
		}
	}
	s.withChildren(out.Items)
	return out
}

// allowedAccounts is the accounts bots of allowed groups use; nil when every group is.
func (s *Service) allowedAccounts(ctx context.Context, g Gateway) map[string]bool {
	if g.Groups == nil {
		return nil
	}
	out := map[string]bool{}
	all, ok, err := s.roster(ctx, g)
	if err != nil {
		return out
	}
	for i, a := range all {
		if ok[i] && a.Account != "" {
			out[a.Account] = true
		}
	}
	return out
}

// withQuota fills each account's quota from the gateway's book: the reading
// it has, of any age, with its time, while stale ones are read again in the
// background; only these accounts are read (never the whole /quota, which
// asks every account).
func (s *Service) withQuota(ctx context.Context, g Gateway, list []proto.CloudAccount) {
	if len(list) == 0 {
		return
	}
	var ids []string
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	v := s.quotas(g).readEach(ctx, g.client(s.HTTP), ids)
	for i := range list {
		if r, ok := v.rows[list[i].ID]; ok {
			list[i].Quota, list[i].QuotaError = r.meters, r.err
			if at := v.ats[list[i].ID]; !at.IsZero() {
				list[i].QuotaAt = at.Unix()
			}
		} else {
			list[i].QuotaError = QuotaPending
		}
	}
}

// warmQuota reads, in the background, the quota of the accounts the
// gateway's allowed bots use whose readings are stale; ctx ending stops it.
func (s *Service) warmQuota(ctx context.Context, g Gateway) {
	all, ok, err := s.roster(ctx, g)
	if err != nil {
		return
	}
	var ids []string
	for i, a := range all {
		if ok[i] && a.Account != "" {
			ids = append(ids, a.Account)
		}
	}
	if len(ids) > 0 {
		s.quotas(g).warm(ctx, g.client(s.HTTP), ids)
	}
}

// unmatched reports a pending item with an assistant message after it that an earlier send claimed.
func (s *Service) unmatched(it item) bool {
	s.mu.Lock()
	h := s.hubs[it.Gateway]
	s.mu.Unlock()
	if h == nil {
		return false
	}
	list, _ := h.cached(it.key())
	o := s.outcome(it.Gateway, it.key(), list, it.MessageID)
	return o.Reply == nil && o.After
}
