package cloudagent

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// TargetHint ends errors about a target nobody has.
const TargetHint = "目标写 Agent id/名字 或 <账号>/<会话>"

// tracked is every followed message of one session, settled ones included.
func (p *pendStore) tracked(gw, key string) map[string]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]bool{}
	for _, x := range p.items {
		if x.Gateway == gw && x.key() == key && !x.Superseded {
			out[x.MessageID] = true
			if x.InitID != "" {
				out[x.InitID] = true // the connection prompt claims its own turn
			}
			for _, w := range x.Was {
				out[w] = true // a turn a correction followed up
			}
		}
	}
	return out
}

// owner is tok's item for mid on gw, and whether another sender follows mid.
func (p *pendStore) owner(gw, mid, tok string) (*item, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	other := false
	for _, x := range p.items {
		if !x.is(mid) || gw != "" && x.Gateway != gw {
			continue
		}
		if x.Tok == tok {
			c := *x
			return &c, false
		}
		other = true
	}
	return nil, other
}

// outcome matches mid in a session's list against the session's tracked sends.
func (s *Service) outcome(gw, key string, list []entry, mid string) Outcome {
	st := turnState{now: time.Now()}
	s.mu.Lock()
	h := s.hubs[gw]
	s.mu.Unlock()
	if h != nil {
		st.busy = h.busyIn(key)
	}
	return outcomeOf(list, mid, s.pend.tracked(gw, key), st)
}

// CheckReply refuses a reply read of a message another sender sent, or of
// one that is not in the session asked for.
func (s *Service) CheckReply(ctx context.Context, tok string, t Target, mid string) error {
	mid = canon(strings.TrimSpace(mid))
	if mid == "" {
		return badRequest("要给 message_id")
	}
	mine, other := s.pend.owner(t.Gateway.ID, mid, tok)
	if mine == nil && other {
		return notFound("没有在跟踪 message_id " + mid + ": 只能读本令牌发出的消息的回复 (hxoa cloud status 列出)")
	}
	if mine != nil && mine.key() != t.key() {
		return notFound("message_id " + mid + " 在会话 " + mine.key() + ", 不在 " + t.key() + ": hxoa cloud reply " + mid)
	}
	if err := s.accountAllowed(ctx, t.Gateway, t.Account); err != nil {
		return err
	}
	h := s.hubFor(t.Gateway)
	list, err := h.messages(ctx, t.Account, t.Session)
	if err != nil {
		return err
	}
	if _, fresh := h.cached(t.key()); !fresh || mine != nil {
		return nil
	}
	for _, e := range list {
		if e.msg.ID == mid {
			return nil
		}
	}
	return notFound("会话 " + t.key() + " 里没有 message_id " + mid + " (最新 " + strconv.Itoa(CacheDepth) + " 条里): 发到别的会话了? hxoa cloud status 列出你发出的")
}

// findAgent is the index of the bot key names: its id, its name, else its
// name in any case when only one matches; -1 when none.
func findAgent(list []proto.CloudAgent, key string) int {
	for i, a := range list {
		if a.ID == key {
			return i
		}
	}
	for i, a := range list {
		if a.Name == key {
			return i
		}
	}
	n := -1
	for i, a := range list {
		if strings.EqualFold(a.Name, key) {
			if n >= 0 {
				return -1
			}
			n = i
		}
	}
	return n
}

// gatewayFor is gw, or with none given and several gateways, the one whose
// bots have key as an id, a name or an account.
func (s *Service) gatewayFor(ctx context.Context, gw, key string) (Gateway, error) {
	gs := s.Store.Gateways()
	key = strings.TrimSpace(key)
	if gw != "" || len(gs) <= 1 || key == "" {
		return s.Store.Lookup(gw)
	}
	var hits []Gateway
	for _, g := range gs {
		all, _, err := s.roster(ctx, g)
		if err != nil {
			continue
		}
		hit := findAgent(all, key) >= 0
		for _, a := range all {
			hit = hit || a.Account == key
		}
		if hit {
			hits = append(hits, g)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return Gateway{}, notFound("哪条网关上都没有云 Agent 或账号 " + key + ": " + TargetHint + " (hxoa cloud agents 列出); 网关: " + gatewayKeys(gs))
	}
	return Gateway{}, badRequest(key + " 在多条网关上: " + gatewayKeys(hits) + "; 用 gw (命令行 -g) 指定")
}
