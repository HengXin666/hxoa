package cloudagent

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// HealthTimeout bounds one health probe of the panel's list.
const HealthTimeout = 5 * time.Second

// Health is one probe's result.
type Health struct {
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
}

// GatewayStatus is a gateway in the panel's list, probed when asked.
type GatewayStatus struct {
	GatewayView
	Health *Health `json:"health,omitempty"`
	Error  string  `json:"error,omitempty"`
}

// PanelStatus lists the gateways; probe checks each /health in parallel.
func (s *Service) PanelStatus(ctx context.Context, probe bool) []GatewayStatus {
	gs := s.Store.Gateways()
	out := make([]GatewayStatus, len(gs))
	var wg sync.WaitGroup
	for i, g := range gs {
		out[i].GatewayView = g.View()
		if !probe {
			continue
		}
		wg.Add(1)
		go func(i int, g Gateway) {
			defer wg.Done()
			cx, cancel := context.WithTimeout(ctx, HealthTimeout)
			defer cancel()
			v, err := g.client(s.HTTP).Health(cx)
			if err != nil {
				out[i].Error = err.Error()
				return
			}
			out[i].Health = &Health{OK: true, Version: v}
		}(i, g)
	}
	wg.Wait()
	return out
}

// probe checks /health answers and the token opens /workspace.
func (s *Service) probe(ctx context.Context, base, token string) error {
	c := &Client{Base: base, Token: token, HTTP: s.HTTP}
	if _, err := c.Health(ctx); err != nil {
		return &Error{Status: 400, Code: errCode(err), Msg: "探测 " + base + "/api/v1/health 失败, 检查 base 是不是 BotArk 的地址: " + err.Error()}
	}
	if _, err := c.Workspace(ctx); err != nil {
		return &Error{Status: 400, Code: errCode(err), Msg: "令牌打不开 /api/v1/workspace, 检查 BotArk 设置里的 API 密钥: " + err.Error()}
	}
	return nil
}

func errCode(err error) string {
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return "cloud_agent"
}

func hostOf(base string) string {
	if u, err := url.Parse(base); err == nil {
		return u.Hostname()
	}
	return "botark"
}

// AddGateway probes and then saves a gateway.
func (s *Service) AddGateway(ctx context.Context, name, base, token string) (GatewayView, error) {
	base, err := NormBase(base)
	if err != nil {
		return GatewayView{}, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return GatewayView{}, badRequest("要给 token: BotArk 设置里建的 API 密钥")
	}
	if name, err = NormName(name, hostOf(base)); err != nil {
		return GatewayView{}, err
	}
	if err := s.sameBase(base, ""); err != nil {
		return GatewayView{}, err
	}
	if len(s.Store.Gateways()) >= MaxGateways {
		return GatewayView{}, badRequest("网关最多 20 条, 先删掉不用的")
	}
	if err := s.probe(ctx, base, token); err != nil {
		return GatewayView{}, err
	}
	g, err := s.Store.Add(Gateway{Name: name, Base: base, Token: token})
	return g.View(), err
}

// GatewayPatch is a partial change; nil keeps the field.
type GatewayPatch struct {
	Name  *string `json:"name"`
	Base  *string `json:"base"`
	Token *string `json:"token"`
}

// PatchGateway changes a gateway; a new base or token is probed first.
func (s *Service) PatchGateway(ctx context.Context, id string, p GatewayPatch) (GatewayView, error) {
	var g Gateway
	found := false
	for _, x := range s.Store.Gateways() {
		if x.ID == id {
			g, found = x, true
		}
	}
	if !found {
		return GatewayView{}, notFound("没有网关 " + id)
	}
	probe := false
	if p.Base != nil {
		b, err := NormBase(*p.Base)
		if err != nil {
			return GatewayView{}, err
		}
		if err := s.sameBase(b, id); err != nil {
			return GatewayView{}, err
		}
		probe = probe || b != g.Base
		g.Base = b
	}
	if p.Token != nil && strings.TrimSpace(*p.Token) != "" {
		probe = true
		g.Token = strings.TrimSpace(*p.Token)
	}
	if p.Name != nil {
		n, err := NormName(*p.Name, g.Name)
		if err != nil {
			return GatewayView{}, err
		}
		g.Name = n
	}
	if probe {
		if err := s.probe(ctx, g.Base, g.Token); err != nil {
			return GatewayView{}, err
		}
	}
	return g.View(), s.Store.Replace(g)
}

// sameBase refuses a second gateway to one BotArk: its agents and sessions would show twice.
func (s *Service) sameBase(base, except string) error {
	for _, g := range s.Store.Gateways() {
		if g.Base == base && g.ID != except {
			return &Error{Status: 409, Code: proto.CodeConflict, Msg: "网关 " + g.Name + " (" + g.ID + ") 已经是 " + base + ": 换令牌或改名就改那一条 (PATCH /api/cloud-agent/gateways/" + g.ID + "), 不要再加一条"}
		}
	}
	return nil
}
