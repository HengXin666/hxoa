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
	Undo    func()
}

// InitFunc renders the init prompt for a cloud agent and a session title.
type InitFunc func(agentName, title string) (InitPrompt, error)

// Joiner sits between the init prompt and the caller's text.
const Joiner = "\n\n---\n\n"

// NewSession opens a session on the agent's account, sends the init prompt
// (joined with text) as one message and, when asked, waits for the reply.
func (s *Service) NewSession(ctx context.Context, req proto.CloudNewReq, mk InitFunc) (proto.CloudSent, error) {
	g, err := s.Store.Lookup(req.Gateway)
	if err != nil {
		return proto.CloudSent{}, err
	}
	withInit := req.Init == nil || *req.Init
	if req.Workspace && !withInit {
		return proto.CloudSent{}, badRequest("workspace 要和初始化提示词一起用, 去掉 init: false")
	}
	account, name := strings.TrimSpace(req.Account), ""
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
		account, name = a.Account, a.Name
	case account == "":
		return proto.CloudSent{}, badRequest("要给 agent 或 account")
	case withInit:
		name = s.nameOf(ctx, g, account)
	}
	session, err := g.client(s.HTTP).CreateProject(ctx, account, req.Title)
	if err != nil {
		return proto.CloudSent{}, err
	}
	t := Target{Gateway: g, Account: account, Session: session}
	text := strings.TrimSpace(req.Text)
	var ip InitPrompt
	if withInit {
		if ip, err = mk(name, req.Title); err != nil {
			return proto.CloudSent{}, err
		}
		if p := strings.TrimSpace(ip.Text); p != "" && text != "" {
			text = p + Joiner + text
		} else if p != "" {
			text = p
		}
	}
	if text == "" {
		if ip.Undo != nil {
			ip.Undo()
		}
		return proto.CloudSent{Account: account, Session: session}, nil
	}
	got, err := g.client(s.HTTP).PostProject(ctx, account, session, text)
	if err != nil {
		if ip.Undo != nil {
			ip.Undo()
		}
		return proto.CloudSent{}, err
	}
	out, err := s.settle(ctx, t, got.messageID, req.Wait)
	out.TokenID = ip.TokenID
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

// PollEvery is how often a wait reads the session; tests shorten it.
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

// Wait reads the session every PollEvery until the reply is done or d has
// passed; now reads once at once, else the first read is one interval in.
func (s *Service) Wait(ctx context.Context, t Target, messageID string, d time.Duration, now bool) (Outcome, error) {
	return s.watch(ctx, t, messageID, d, now, nil)
}

// watch is Wait that hands every read to each, saying whether it changed.
func (s *Service) watch(ctx context.Context, t Target, messageID string, d time.Duration, now bool, each func(o Outcome, changed bool)) (Outcome, error) {
	deadline := time.Now().Add(d)
	last := Outcome{Pending: true}
	first := true
	for {
		if !now || !first {
			left := time.Until(deadline)
			if left <= 0 {
				return last, nil
			}
			wait := PollEvery
			if left < wait {
				wait = left
			}
			select {
			case <-ctx.Done():
				return last, ctx.Err()
			case <-time.After(wait):
			}
		}
		first = false
		o, err := s.Reply(ctx, t, messageID)
		if err != nil {
			return last, err
		}
		if each != nil {
			each(o, !same(o, last))
		}
		last = o
		if !o.Pending {
			return o, nil
		}
		if !time.Now().Before(deadline) {
			return o, nil
		}
	}
}
