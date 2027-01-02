package cloudagent

import (
	"context"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// A reconnect re-sends a session's connection prompt, for an agent whose
// container was recycled and lost its hxoa login. The token is the same one
// while it still exists, else a new one with the same scope. With a reply
// still pending, the resume goes out through the handoff of a new session:
// TaskLead and a line naming the pending message, once the token connects.

// LinkScope is what a linked token opens, and the agent it was minted for.
type LinkScope struct {
	WS    string
	Paths []string
	RO    bool
	Agent string
}

// ResumeLead opens the resume line after TaskLead.
const ResumeLead = "接着做刚才的任务: message_id "

// NoLink is the error for a session hxoad minted no token for.
const NoLink = "这个会话没有 hxoad 颁的连接令牌 (只有 hxoa cloud new/exec 开的会话能重接)"

// ReconnectTarget resolves an agent (its newest linked session, else its
// current one) or an account and a session.
func (s *Service) ReconnectTarget(ctx context.Context, req proto.CloudReconnectReq) (Target, error) {
	g, err := s.gatewayFor(ctx, req.Gateway, firstOf(req.Agent, req.Account))
	if err != nil {
		return Target{}, err
	}
	account, session := strings.TrimSpace(req.Account), strings.TrimSpace(req.Session)
	switch {
	case req.Agent != "":
		a, err := s.agent(ctx, g, req.Agent)
		if err != nil {
			return Target{}, err
		}
		account = a.Account
		if session == "" {
			session = s.pend.linkedSession(g.ID, account)
		}
		if session == "" {
			session = a.Session
		}
		if account == "" || session == "" {
			return Target{}, notFound(NoLink)
		}
	case account == "" || session == "":
		return Target{}, badRequest("要给 agent, 或 account 加 session")
	default:
		if err := s.accountAllowed(ctx, g, account); err != nil {
			return Target{}, err
		}
	}
	return Target{Gateway: g, Account: account, Session: session}, nil
}

// touched is the last time the link was used: made, connected, called or reconnected.
func (l *link) touched() int64 {
	return max(l.At, l.Seen, l.ReconAt, l.Progress.LastAt)
}

// linkLocked is the newest link of session key on gw; the caller holds p.mu.
func (p *pendStore) linkLocked(gw, key string) (string, *link) {
	var id string
	var out *link
	for k, l := range p.links {
		if l.Gateway == gw && l.Key == key && (out == nil || l.touched() > out.touched() || l.touched() == out.touched() && k > id) {
			id, out = k, l
		}
	}
	return id, out
}

// linkedSession is the newest session of account on gw with a link, "" when none.
func (p *pendStore) linkedSession(gw, account string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *link
	for _, l := range p.links {
		if l.Gateway == gw && accountOf(l.Key) == account && (best == nil || l.touched() > best.touched()) {
			best = l
		}
	}
	if best == nil {
		return ""
	}
	_, sess, _ := strings.Cut(best.Key, "/")
	return sess
}

// Reconnectable reports a session of gw with a link, and the link's automatic reconnects.
func (s *Service) Reconnectable(gw, key string) (bool, int) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	_, l := p.linkLocked(gw, key)
	if l == nil {
		return false, 0
	}
	return true, l.Progress.AutoReconnects
}

// Reconnect re-sends the connection prompt of session t; auto marks one hxoad started itself.
func (s *Service) Reconnect(ctx context.Context, t Target, from string, auto bool) (proto.CloudReconnected, error) {
	p := s.pend
	p.recon.Lock()
	defer p.recon.Unlock()
	gw, key := t.Gateway.ID, t.key()
	out := proto.CloudReconnected{Account: t.Account, Session: t.Session}
	p.mu.Lock()
	id, l := p.linkLocked(gw, key)
	var sc LinkScope
	var tok, agent string
	if l != nil {
		sc = LinkScope{WS: l.WS, Paths: append([]string(nil), l.Paths...), RO: l.RO, Agent: l.Agent}
		tok, agent = l.Tok, l.Agent
	}
	var waiting, orig *item
	for _, x := range p.items {
		if x.Gateway != gw || x.key() != key || x.State != "pending" {
			continue
		}
		if x.Connecting != 0 {
			c := *x
			waiting = &c
		} else if orig == nil || x.At > orig.At {
			c := *x
			orig = &c
		}
	}
	p.mu.Unlock()
	if l == nil {
		return out, notFound(NoLink)
	}
	if waiting != nil {
		out.MessageID, out.TaskID, out.TokenID, out.Waiting = waiting.InitID, waiting.MessageID, waiting.TokenID, true
		out.ResumeOf, out.ResumeTitle = waiting.ResumeOf, waiting.ResumeTitle
		return out, nil
	}
	if s.Reprompt == nil {
		return out, badRequest("这个 hxoad 不能重接")
	}
	h := s.hubFor(t.Gateway)
	if orig != nil && !auto { // the automatic one rechecked already
		if ids, err := s.recheck(ctx, h, key); err == nil && len(ids) > 0 {
			out.Answered, orig = ids, p.newestPending(gw, key)
		}
	}
	ip, err := s.Reprompt(id, sc)
	if err != nil {
		return out, err
	}
	text := strings.TrimSpace(ip.Text)
	if text == "" {
		return out, badRequest("令牌 " + id + " 渲染不出连接提示")
	}
	newID := firstOf(ip.TokenID, id)
	out.TokenID, out.Reissued = newID, newID != id
	s.relink(id, newID, auto) // before the post: a connect during it counts
	_, done := h.mark(key)
	got, err := h.client().PostProject(ctx, t.Account, t.Session, text)
	mid := canon(got.messageID)
	h.sent(key, mid, text, 0)
	done()
	if err != nil {
		if ip.Undo != nil && out.Reissued {
			ip.Undo()
		}
		return out, upstreamErr(err, t.Account, "重发连接提示")
	}
	out.MessageID = mid
	if orig == nil || mid == "" {
		return out, nil
	}
	resumeOf, title := orig.ResumeOf, orig.ResumeTitle // a resume that lost its login too names the same task
	if resumeOf == "" {
		resumeOf, title = orig.MessageID, s.titleOf(h, *orig)
	}
	line := ResumeLead + resumeOf
	if title != "" {
		line += " 「" + title + "」"
	}
	now := Now().UnixMilli()
	it := &item{Tok: tok, CloudItem: proto.CloudItem{MessageID: StandIn(mid), Gateway: gw, Account: t.Account, Session: t.Session,
		Agent: agent, State: "pending", At: now, TokenID: newID}}
	it.InitID, it.Task, it.Connecting = mid, TaskText(line), now
	it.ResumeOf, it.ResumeTitle = resumeOf, title
	s.supersede(gw, key, it.MessageID)
	out.TaskID, out.ResumeOf, out.ResumeTitle = it.MessageID, resumeOf, title
	_, err = s.follow1(ctx, h, t, it, text, 0, tok, 0)
	return out, err
}

// relink moves the link of id to newID, with every item that named id, and
// starts it over: not seen, not stalled, one more reconnect.
func (s *Service) relink(id, newID string, auto bool) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.links[id]
	if l == nil {
		return
	}
	if newID != id {
		delete(p.links, id)
		p.links[newID] = l
		for _, x := range p.items {
			if x.TokenID == id {
				x.TokenID = newID
			}
		}
		for _, o := range p.links {
			if o.Tok == id {
				o.Tok = newID // what the agent dispatched follows its new token
			}
		}
		for _, x := range p.items {
			if x.Tok == id {
				x.Tok = newID
			}
		}
	}
	now := Now().UnixMilli()
	l.Seen, l.Progress.Stalled = 0, false
	l.Reconnects++
	l.ReconAt = now
	if auto {
		l.Progress.AutoReconnects++
		l.AutoAt = now
	}
	p.saveLocked()
}

// supersede settles the pending replies of a session that a resume takes over.
func (s *Service) supersede(gw, key, standIn string) {
	p := s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	now := Now().UnixMilli()
	for _, x := range p.items {
		if x.Gateway == gw && x.key() == key && x.State == "pending" && x.Connecting == 0 {
			x.State, x.SettledAt, x.Superseded = "expired", now, true
			x.Error = "已重接, 接着做的回复跟在 " + standIn
		}
	}
	p.saveLocked()
	p.notifyLocked()
}

// titleOf is the first line of the task it carries: its handoff task, the
// sent text in the cache, else the session's title; at most 40 characters.
func (s *Service) titleOf(h *hub, it item) string {
	text := strings.TrimPrefix(it.Task, TaskLead+Joiner)
	if text == "" {
		list, _ := h.cached(it.key())
		for _, e := range list {
			if e.msg.Role == "user" && (e.msg.ID == firstOf(firstWas(it.Was), it.MessageID) || e.msg.ID == it.Alias) {
				text = e.msg.Text
			}
		}
	}
	if text == "" {
		text = h.cachedTitle(it.Account, it.Session)
	}
	for _, ln := range strings.Split(text, "\n") {
		if ln = strings.TrimSpace(ln); ln != "" {
			return clip(oneLine(ln), 40)
		}
	}
	return ""
}

// cachedTitle is a session's title from the project lists already read, "" when none was.
func (h *hub) cachedTitle(account, session string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p, ok := h.projects["projects:"+account]; ok {
		for _, r := range p.rows {
			if str(r["id"]) == session {
				return str(r["title"])
			}
		}
	}
	for _, m := range h.made {
		if m.account == account && m.session == session {
			return m.title
		}
	}
	return ""
}
