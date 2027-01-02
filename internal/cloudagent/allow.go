package cloudagent

import (
	"context"
	"fmt"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// roster is every bot of a gateway as an agent, with whether its group may be dispatched.
func (s *Service) roster(ctx context.Context, g Gateway) ([]proto.CloudAgent, []bool, error) {
	h := s.hubFor(g)
	bots, err := h.botList(ctx)
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	if groups, err := h.groupList(ctx); err == nil {
		for _, gr := range groups {
			names[str(gr["id"])] = str(gr["name"])
		}
	}
	var out []proto.CloudAgent
	var ok []bool
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, b := range bots {
		a := agentOf(b)
		if a.ID == "" {
			continue
		}
		if h.locked[a.Account] {
			a.Status = "locked"
		}
		h.newerLocked(&a)
		gid := str(b["groupId"])
		if _, known := names[gid]; !known {
			gid = ""
		}
		a.Group = firstOf(names[gid], gid)
		out = append(out, a)
		ok = append(ok, g.allows(gid))
	}
	return out, ok, nil
}

// closedGroup is the error for an agent or account outside the allowed groups.
func closedGroup(g Gateway, groups []string, allowed []proto.CloudAgent) *Error {
	return denied("网关 "+g.Name+" 的分组 "+strings.Join(groups, ", ")+" 没开放调度: 到面板「云 Agent」勾选", allowed)
}

// denied ends msg with the agents that may be dispatched.
func denied(msg string, allowed []proto.CloudAgent) *Error {
	var ids []string
	for _, a := range allowed {
		ids = append(ids, a.ID+" ("+a.Name+")")
	}
	if len(ids) > 0 {
		msg += "; 可用的: " + idList(ids)
	} else {
		msg += "; 现在没有可调度的云 Agent"
	}
	return &Error{Status: 403, Code: proto.CodeDenied, Msg: msg}
}

func groupLabel(a proto.CloudAgent) string { return firstOf(a.Group, "(未分组)") }

// accountAllowed refuses an account no bot of an allowed group uses.
func (s *Service) accountAllowed(ctx context.Context, g Gateway, account string) error {
	if g.Groups == nil {
		return nil
	}
	all, ok, err := s.roster(ctx, g)
	if err != nil {
		return err
	}
	var groups []string
	var allowed []proto.CloudAgent
	for i, a := range all {
		if ok[i] {
			allowed = append(allowed, a)
			if a.Account == account {
				return nil
			}
		} else if a.Account == account {
			groups = append(groups, groupLabel(a))
		}
	}
	if len(groups) == 0 {
		return denied("网关 "+g.Name+" 上账号 "+account+" 不属于任何可调度的云 Agent", allowed)
	}
	return closedGroup(g, groups, allowed)
}

// PanelAgent, PanelAccount, PanelGroup and PanelWorkspace are the panel's
// view of a gateway's groups: which may be dispatched, their agents, the
// accounts those use and each account's quota.
type PanelAgent struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Account  string `json:"account"`
	// Reconnectable is a session of its account with a token hxoad minted;
	// ReconnectSession is the newest such, for POST /api/cloud-agent/reconnect
	Reconnectable    bool   `json:"reconnectable"`
	ReconnectSession string `json:"reconnect_session,omitempty"`
	AutoReconnects   int    `json:"auto_reconnects"`
}

type PanelAccount struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Platform     string  `json:"platform"`
	Status       string  `json:"status"`
	LockedRemote bool    `json:"locked_remote"`
	Quota        []Meter `json:"quota"`
	QuotaError   string  `json:"quota_error,omitempty"`
}

type PanelGroup struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Allowed  bool           `json:"allowed"`
	Agents   []PanelAgent   `json:"agents"`
	Accounts []PanelAccount `json:"accounts"`
}

type PanelWorkspace struct {
	OK         bool         `json:"ok"`
	Groups     []PanelGroup `json:"groups"`
	Ungrouped  PanelGroup   `json:"ungrouped"`
	QuotaAt    int64        `json:"quota_at"` // unix seconds of the quota read, 0 before any
	QuotaError string       `json:"quota_error,omitempty"`
}

// PanelWorkspace reads a gateway's groups, bots and accounts from BotArk.
func (s *Service) PanelWorkspace(ctx context.Context, id string, refresh bool) (PanelWorkspace, error) {
	g, err := s.Store.Lookup(id)
	if err != nil || g.ID != id {
		return PanelWorkspace{}, notFound("没有网关 " + id)
	}
	ws, err := g.client(s.HTTP).Workspace(ctx)
	if err != nil {
		return PanelWorkspace{}, err
	}
	accounts := asObj(ws["accounts"])
	var ids []string
	for _, b := range objs(ws["bots"]) {
		if a := agentOf(b); a.Account != "" {
			ids = append(ids, a.Account)
		}
	}
	s.hubFor(g).use(ctx) // its events mark quota stale when a turn settles
	q := s.quotas(g).read(ctx, g.client(s.HTTP), ids, refresh)
	out := PanelWorkspace{OK: true, Groups: []PanelGroup{}, QuotaError: q.err}
	if !q.at.IsZero() {
		out.QuotaAt = q.at.Unix()
	}
	locked := lockedAccounts(ws)
	group := func(id, name string) PanelGroup {
		return PanelGroup{ID: id, Name: name, Allowed: g.allows(id), Agents: []PanelAgent{}, Accounts: []PanelAccount{}}
	}
	idx := map[string]int{}
	for _, gr := range objs(ws["groups"]) {
		idx[str(gr["id"])] = len(out.Groups)
		out.Groups = append(out.Groups, group(str(gr["id"]), str(gr["name"])))
	}
	out.Ungrouped = group("", "未分组")
	for _, b := range objs(ws["bots"]) {
		a := agentOf(b)
		pg := &out.Ungrouped
		if i, ok := idx[str(b["groupId"])]; ok {
			pg = &out.Groups[i]
		}
		ag := PanelAgent{ID: a.ID, Name: a.Name, Platform: a.Platform, Account: a.Account}
		if sess := s.pend.linkedSession(g.ID, a.Account); a.Account != "" && sess != "" {
			ag.ReconnectSession = sess
			ag.Reconnectable, ag.AutoReconnects = s.Reconnectable(g.ID, a.Account+"/"+sess)
		}
		pg.Agents = append(pg.Agents, ag)
		if a.Account == "" || hasAccount(pg.Accounts, a.Account) {
			continue
		}
		ao := asObj(accounts[a.Account])
		pa := PanelAccount{ID: a.Account, Name: firstStr(ao, "displayName", "handle"), Platform: str(ao["platformId"]), Status: str(ao["status"]), LockedRemote: locked[a.Account], Quota: []Meter{}}
		if r, ok := q.rows[a.Account]; ok {
			pa.Quota, pa.QuotaError = r.meters, r.err
		}
		pg.Accounts = append(pg.Accounts, pa)
	}
	return out, nil
}

func hasAccount(list []PanelAccount, id string) bool {
	for _, a := range list {
		if a.ID == id {
			return true
		}
	}
	return false
}

// SetGroups sets which groups of a gateway may be dispatched; nil is all.
// Ids must be groups BotArk has; "" (no group, always allowed) is dropped.
func (s *Service) SetGroups(ctx context.Context, id string, groups []string) (PanelWorkspace, error) {
	g, err := s.Store.Lookup(id)
	if err != nil || g.ID != id {
		return PanelWorkspace{}, notFound("没有网关 " + id)
	}
	if groups != nil {
		list, err := g.client(s.HTTP).Groups(ctx)
		if err != nil {
			return PanelWorkspace{}, err
		}
		known := map[string]bool{"": true}
		for _, gr := range list {
			known[str(gr["id"])] = true
		}
		seen := map[string]bool{}
		clean := []string{}
		for _, x := range groups {
			x = strings.TrimSpace(x)
			if !known[x] {
				return PanelWorkspace{}, badRequest("BotArk 上没有分组 " + x)
			}
			if x != "" && !seen[x] {
				seen[x] = true
				clean = append(clean, x)
			}
		}
		groups = clean
	}
	g.Groups = groups
	if err := s.Store.Replace(g); err != nil {
		return PanelWorkspace{}, err
	}
	return s.PanelWorkspace(ctx, id, false)
}

// idList names at most 10 agents, then how many more; a BotArk may have hundreds.
func idList(ids []string) string {
	if len(ids) <= 10 {
		return strings.Join(ids, ", ")
	}
	return strings.Join(ids[:10], ", ") + fmt.Sprintf(" 等 %d 个 (hxoa cloud agents 列出全部)", len(ids))
}
