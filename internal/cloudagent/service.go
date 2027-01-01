package cloudagent

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Service is the plugin: its config and the calls agents make.
type Service struct {
	Store *Store
	HTTP  *http.Client // nil uses http.DefaultClient; each call has its own 20s bound
}

// New opens the config in dataDir.
func New(dataDir string) (*Service, error) {
	st, err := OpenStore(dataDir)
	if err != nil {
		return nil, err
	}
	return &Service{Store: st}, nil
}

// Off is the error every agent route gives while the plugin is off.
var Off = notFound("云 Agent 插件没开: 到面板「云 Agent」页 打开")

// Enabled reports the global switch.
func (s *Service) Enabled() bool { return s.Store.Enabled() }

// Target is one session on one gateway, resolved once at the boundary.
type Target struct {
	Gateway Gateway
	Account string
	Session string
}

func (t Target) client(s *Service) *Client { return t.Gateway.client(s.HTTP) }

// Session resolves a gateway key, an account and a session into a Target.
func (s *Service) Session(gw, account, session string) (Target, error) {
	g, err := s.Store.Lookup(gw)
	if err != nil {
		return Target{}, err
	}
	account, session = strings.TrimSpace(account), strings.TrimSpace(session)
	if account == "" || session == "" {
		return Target{}, badRequest("要给 account 和 session")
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

func (s *Service) agents(ctx context.Context, g Gateway) ([]proto.CloudAgent, error) {
	bots, err := g.client(s.HTTP).Bots(ctx)
	if err != nil {
		return nil, err
	}
	out := []proto.CloudAgent{}
	for _, b := range bots {
		if a := agentOf(b); a.ID != "" {
			out = append(out, a)
		}
	}
	return out, nil
}

// Agents lists the bots of a gateway.
func (s *Service) Agents(ctx context.Context, gw string) ([]proto.CloudAgent, error) {
	g, err := s.Store.Lookup(gw)
	if err != nil {
		return nil, err
	}
	return s.agents(ctx, g)
}

// agent finds one bot by id, or by name when no id matches.
func (s *Service) agent(ctx context.Context, g Gateway, key string) (proto.CloudAgent, error) {
	list, err := s.agents(ctx, g)
	if err != nil {
		return proto.CloudAgent{}, err
	}
	for _, a := range list {
		if a.ID == key {
			return a, nil
		}
	}
	for _, a := range list {
		if a.Name == key {
			return a, nil
		}
	}
	var ids []string
	for _, a := range list {
		ids = append(ids, a.ID+" ("+a.Name+")")
	}
	if len(ids) == 0 {
		return proto.CloudAgent{}, notFound("网关 " + g.Name + " 上没有云 Agent " + key + ", 这条网关上还没有任何云 Agent: 先在 BotArk 里加一个")
	}
	return proto.CloudAgent{}, notFound("网关 " + g.Name + " 上没有云 Agent " + key + ", 可用的: " + strings.Join(ids, ", ") + " (hxoa cloud agents 列出)")
}

// Sessions lists an account's sessions.
func (s *Service) Sessions(ctx context.Context, gw, account string) ([]proto.CloudSession, error) {
	g, err := s.Store.Lookup(gw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(account) == "" {
		return nil, badRequest("要给 account")
	}
	rows, err := g.client(s.HTTP).Projects(ctx, account)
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

// Send posts text and, when asked, waits for the reply.
func (s *Service) Send(ctx context.Context, req proto.CloudSendReq) (proto.CloudSent, error) {
	g, err := s.Store.Lookup(req.Gateway)
	if err != nil {
		return proto.CloudSent{}, err
	}
	if strings.TrimSpace(req.Text) == "" {
		return proto.CloudSent{}, badRequest("text 不能为空")
	}
	c := g.client(s.HTTP)
	var got sent
	switch {
	case req.Agent != "":
		got, err = c.PostBot(ctx, req.Agent, req.Session, req.Text)
	case req.Account != "" && req.Session != "":
		got, err = c.PostProject(ctx, req.Account, req.Session, req.Text)
	default:
		return proto.CloudSent{}, badRequest("要给 agent, 或 account 加 session")
	}
	var e *Error
	if errors.As(err, &e) && e.Status == 404 && req.Agent != "" {
		if _, aerr := s.agent(ctx, g, req.Agent); aerr != nil {
			return proto.CloudSent{}, aerr // names the agents there are
		}
	}
	if err != nil {
		return proto.CloudSent{}, err
	}
	return s.settle(ctx, Target{Gateway: g, Account: got.account, Session: got.session}, got.messageID, req.Wait)
}

// settle fills the sent answer and waits when wait > 0.
func (s *Service) settle(ctx context.Context, t Target, messageID string, wait int) (proto.CloudSent, error) {
	out := proto.CloudSent{Account: t.Account, Session: t.Session, MessageID: messageID, CloudReply: proto.CloudReply{Pending: true}}
	if wait <= 0 || messageID == "" || t.Account == "" || t.Session == "" {
		return out, nil
	}
	o, err := s.Wait(ctx, t, messageID, WaitFor(wait), false)
	if err != nil {
		return out, err
	}
	out.CloudReply = o.Wire()
	return out, nil
}

// Reply reads the session once and matches messageID.
func (s *Service) Reply(ctx context.Context, t Target, messageID string) (Outcome, error) {
	if strings.TrimSpace(messageID) == "" {
		return Outcome{}, badRequest("要给 message_id")
	}
	rows, err := t.client(s).Messages(ctx, t.Account, t.Session, matchLimit)
	if err != nil {
		return Outcome{}, err
	}
	list := make([]entry, 0, len(rows))
	for _, r := range rows {
		list = append(list, normalize(r))
	}
	return outcomeOf(list, messageID), nil
}

// matchLimit is how many newest messages a reply is looked for in.
const matchLimit = 50

// Messages reads the newest messages of a session, 50 by default and 200 at most.
func (s *Service) Messages(ctx context.Context, t Target, limit int) ([]proto.CloudMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := t.client(s).Messages(ctx, t.Account, t.Session, limit)
	if err != nil {
		return nil, err
	}
	out := []proto.CloudMessage{}
	for _, r := range rows {
		out = append(out, normalize(r).msg)
	}
	return out, nil
}

// Stop forwards a stop; ok false with nil error means BotArk has no stop.
func (s *Service) Stop(ctx context.Context, t Target) (proto.CloudStopped, error) {
	ok, err := t.client(s).Stop(ctx, t.Account, t.Session)
	if err != nil {
		return proto.CloudStopped{}, err
	}
	return proto.CloudStopped{OK: ok, Unsupported: !ok}, nil
}
