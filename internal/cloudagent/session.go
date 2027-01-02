package cloudagent

import (
	"context"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// InitPrompt is the first message of a new session. Undo, when set, takes
// back what making it cost (a minted token) if the session never gets it.
type InitPrompt struct {
	Text    string
	TokenID string
	Warn    string // told to the caller, such as a connect hint that only works locally
	Undo    func()
	Scope   LinkScope // what the token opens, kept so a reconnect can mint the same
}

// InitFunc renders the init prompt for a cloud agent and a session title.
type InitFunc func(agentName, title string) (InitPrompt, error)

// Joiner sits between TaskLead and the caller's task: one blank line.
const Joiner = "\n\n"

// NewSession opens a session on the agent's account and sends the init
// prompt alone; the task follows as a second message once the agent has
// connected (see handoff.go), and from follows the task's reply. Without an
// init prompt the task is the only message.
func (s *Service) NewSession(ctx context.Context, req proto.CloudNewReq, mk InitFunc, from string) (proto.CloudSent, error) {
	g, err := s.gatewayFor(ctx, req.Gateway, firstOf(req.Agent, req.Account))
	if err != nil {
		return proto.CloudSent{}, err
	}
	withInit := req.Init == nil || *req.Init
	if req.Workspace != "" && !withInit {
		return proto.CloudSent{}, badRequest("workspace 要和连接提示一起发, 去掉 init: false")
	}
	h := s.hubFor(g)
	account, name := strings.TrimSpace(req.Account), ""
	var bot proto.CloudAgent
	switch {
	case req.Agent != "":
		a, err := s.agent(ctx, g, req.Agent)
		if e, ok := err.(*Error); ok && e.Code == proto.CodeNotFound {
			if acc := s.byAccount(ctx, g, req.Agent); acc.ID != "" {
				a, err = acc, nil
			}
		}
		if err != nil {
			return proto.CloudSent{}, err
		}
		if a.Account == "" {
			return proto.CloudSent{}, badRequest("云 Agent " + a.Name + " 没有在用的账号")
		}
		account, name, bot = a.Account, a.Name, a
	case account == "":
		return proto.CloudSent{}, badRequest("要给 agent 或 account")
	default:
		if err := s.accountAllowed(ctx, g, account); err != nil {
			return proto.CloudSent{}, err
		}
		name = s.nameOf(ctx, g, account)
	}
	if err := h.checkAccount(account); err != nil {
		return proto.CloudSent{}, err
	}
	session, err := h.client().CreateProject(ctx, account, req.Title)
	if err != nil {
		return proto.CloudSent{}, upstreamErr(err, account, "建会话")
	}
	h.created(account, session)
	if bot.ID != "" {
		h.noteNew(bot, session, req.Title)
	}
	t := Target{Gateway: g, Account: account, Session: session}
	task := strings.TrimSpace(req.Text)
	var ip InitPrompt
	if withInit {
		if ip, err = mk(name, req.Title); err != nil {
			return proto.CloudSent{}, err
		}
	}
	prompt := strings.TrimSpace(ip.Text)
	text := firstOf(prompt, task)
	if text == "" {
		if ip.Undo != nil {
			ip.Undo()
		}
		return proto.CloudSent{Account: account, Session: session}, nil
	}
	if ip.TokenID != "" {
		s.Link(ip.TokenID, from, g.ID, t.key(), name, ip.Scope) // before the post: a connect during it counts
	}
	_, done := h.mark(t.key())
	got, err := h.client().PostProject(ctx, account, session, text)
	h.sent(t.key(), canon(got.messageID), text, 0)
	done()
	if err != nil {
		if ip.Undo != nil {
			ip.Undo()
		}
		if ip.TokenID != "" {
			s.unlink(ip.TokenID)
		}
		return proto.CloudSent{}, upstreamErr(err, account, "发消息")
	}
	it := &item{Tok: from, CloudItem: proto.CloudItem{MessageID: canon(got.messageID), Gateway: g.ID, Account: t.Account, Session: t.Session,
		Agent: name, State: "pending", At: Now().UnixMilli(), TokenID: ip.TokenID}, meta: meta{Title: req.Title, Text: clip(task, proto.AioaTextMax)}}
	if prompt != "" && task != "" {
		it.InitID, it.Task = it.MessageID, TaskText(task)
		it.MessageID, it.Connecting = StandIn(it.InitID), it.At
	}
	out, err := s.follow1(ctx, h, t, it, text, 0, from, req.Wait)
	out.TokenID, out.Warning = ip.TokenID, ip.Warn
	return out, err
}

// byAccount is the bot whose account is account, zero when none.
func (s *Service) byAccount(ctx context.Context, g Gateway, account string) proto.CloudAgent {
	list, _ := s.agents(ctx, g)
	for _, a := range list {
		if a.Account == account {
			return a
		}
	}
	return proto.CloudAgent{}
}

// nameOf is the name of a bot on account, else the account itself.
func (s *Service) nameOf(ctx context.Context, g Gateway, account string) string {
	if a := s.byAccount(ctx, g, account); a.Name != "" {
		return a.Name
	}
	return account
}

// PollEvery bounds how long a wait sleeps between cache reads; a cache
// change wakes it sooner.
var PollEvery = 3 * time.Second

// WaitFor turns a wait in seconds into a duration, at most CloudWaitMax.
func WaitFor(sec int) time.Duration {
	if sec > proto.CloudWaitMax {
		sec = proto.CloudWaitMax
	}
	if sec < 0 {
		sec = 0
	}
	return time.Duration(sec) * time.Second
}

// Wait reads the session's cache until the reply is done or d has passed.
func (s *Service) Wait(ctx context.Context, t Target, messageID string, d time.Duration, now bool) (Outcome, error) {
	return s.watchReply(ctx, t, messageID, d, nil)
}

// watchReply is Wait that hands every read to each, saying whether it changed.
func (s *Service) watchReply(ctx context.Context, t Target, messageID string, d time.Duration, each func(o Outcome, changed bool)) (Outcome, error) {
	h := s.hubFor(t.Gateway)
	deadline := time.Now().Add(d)
	last := Outcome{Pending: true}
	for {
		h.mu.Lock()
		ch := h.changed
		h.mu.Unlock()
		o, err := s.Reply(ctx, t, messageID)
		if err != nil {
			return last, err
		}
		if each != nil {
			each(o, !same(o, last))
		}
		last = o
		left := time.Until(deadline)
		if !o.Pending || left <= 0 {
			return o, nil
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-ch:
		case <-time.After(min(PollEvery, left)):
		}
	}
}

// madeSess is a session hxoad made for a bot, and the bot's active session
// BotArk reported then; once BotArk reports another, BotArk's view wins.
type madeSess struct {
	account, session, title, was string
}

// noteNew remembers the session just made for bot a.
func (h *hub) noteNew(a proto.CloudAgent, session, title string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	was := a.Session
	if m, ok := h.made[a.ID]; ok && a.SessionNew {
		was = m.was
	}
	h.made[a.ID] = madeSess{account: a.Account, session: session, title: title, was: was}
}

// newerLocked shows the session hxoad made for a as its current one while
// BotArk still reports the active session it had then; the caller holds h.mu.
func (h *hub) newerLocked(a *proto.CloudAgent) {
	m, ok := h.made[a.ID]
	if !ok {
		return
	}
	if a.Session != m.was || a.Account != m.account || a.Session == m.session {
		delete(h.made, a.ID)
		return
	}
	a.Session, a.SessionTitle, a.SessionNew = m.session, m.title, true
}
