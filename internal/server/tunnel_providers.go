package server

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// runSpec is how to run one tunnel program and read its public URL.
type runSpec struct {
	name      string
	binary    func(ctx context.Context) (string, error)
	args      []string
	env       []string
	secrets   []string // masked in the logs the panel shows
	prepare   func(ctx context.Context) (desc string, env []string)
	urlRe     *regexp.Regexp // last submatch becomes the public URL
	ready     []string       // output lines meaning the tunnel is up
	fixedURL  string         // known public URL
	upOnStart bool           // no readiness signal: count it up once it runs
}

var (
	quickRe  = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	ngrokRe  = regexp.MustCompile(`url=(https://[^\s"]+)`)
	funnelRe = regexp.MustCompile(`(https://[a-z0-9.-]+\.ts\.net)`)
	anyURLRe = regexp.MustCompile(`https://[^\s"'<>]+`)
)

// spec builds the runSpec for the saved mode; false when nothing should run.
func (m *TunnelManager) spec(cfg TunnelConfig) (runSpec, bool) {
	if m.metrics != "" || cfg.configured(cfg.Mode) != "" {
		return runSpec{}, false
	}
	tool := func(name string) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) { return m.ensureTool(ctx, name) }
	}
	installed := func(name, how string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) {
			if p, ok := findTool(name, m.store.DataDir()); ok {
				return p, nil
			}
			return "", errors.New(how)
		}
	}
	cfNet := func(ctx context.Context) (string, []string) {
		ne := probeNetwork(ctx)
		return ne.describe(cfg.Protocol), ne.env(cfg.Protocol)
	}
	switch cfg.Mode {
	case "quick":
		return runSpec{name: "cloudflared", binary: tool("cloudflared"), prepare: cfNet, urlRe: quickRe,
			args: []string{"tunnel", "--no-autoupdate", "--url", m.target}}, true
	case "token":
		return runSpec{name: "cloudflared", binary: tool("cloudflared"), prepare: cfNet,
			args: []string{"tunnel", "--no-autoupdate", "run"}, env: []string{"TUNNEL_TOKEN=" + cfg.Token},
			secrets: []string{cfg.Token}, ready: []string{"Registered tunnel connection"}, fixedURL: "https://" + cfg.Hostname}, true
	case "ngrok":
		sp := runSpec{name: "ngrok", binary: tool("ngrok"), urlRe: ngrokRe, env: []string{"NGROK_AUTHTOKEN=" + cfg.NgrokToken},
			secrets: []string{cfg.NgrokToken}, args: []string{"http", m.target, "--log", "stdout", "--log-format", "logfmt"}}
		if cfg.NgrokDomain != "" {
			sp.fixedURL = "https://" + cfg.NgrokDomain
			sp.args = append(sp.args, "--url", sp.fixedURL)
		}
		return sp, true
	case "tailscale":
		port := m.target[strings.LastIndex(m.target, ":")+1:]
		return runSpec{name: "tailscale", binary: installed("tailscale", "请先安装 Tailscale 并登录 (https://tailscale.com/download)"),
			args: []string{"funnel", port}, urlRe: funnelRe}, true
	case "custom":
		sp := runSpec{name: "自定义命令", binary: installed("bash", "找不到 bash"), args: []string{"-lc", cfg.Command}, urlRe: anyURLRe}
		if cfg.URLMatch != "" {
			if re, err := regexp.Compile(cfg.URLMatch); err == nil {
				sp.urlRe = re
			}
		}
		if cfg.CustomURL != "" {
			sp.fixedURL, sp.urlRe, sp.upOnStart = cfg.CustomURL, nil, true
		}
		return sp, true
	}
	return runSpec{}, false
}

// ProviderInput is a panel edit of the tunnel config; nil fields stay as they are.
type ProviderInput struct {
	Mode        string  `json:"mode"`
	Protocol    *string `json:"protocol"`
	NgrokToken  *string `json:"ngrok_token"`
	NgrokDomain *string `json:"ngrok_domain"`
	Command     *string `json:"command"`
	CustomURL   *string `json:"custom_url"`
	URLMatch    *string `json:"url_match"`
}

// SetProvider saves the edited settings and switches to in.Mode. The choice
// persists in state.json, so hxoad comes back on the same path after a restart.
func (m *TunnelManager) SetProvider(in ProviderInput) error {
	cfg := m.store.Tunnel()
	trim := func(p *string) string { return strings.TrimSpace(*p) }
	if in.Protocol != nil {
		switch p := trim(in.Protocol); p {
		case "", "http2", "quic":
			cfg.Protocol = p
		default:
			return errors.New("协议只能是 自动, http2 或 quic")
		}
	}
	if in.NgrokToken != nil && trim(in.NgrokToken) != "" {
		t := trim(in.NgrokToken)
		if i := strings.LastIndex(t, " "); i >= 0 { // pasted "ngrok config add-authtoken XXX"
			t = t[i+1:]
		}
		cfg.NgrokToken = t
	}
	if in.NgrokDomain != nil {
		cfg.NgrokDomain = bareHost(trim(in.NgrokDomain))
	}
	if in.Command != nil {
		cfg.Command = trim(in.Command)
	}
	if in.CustomURL != nil {
		u := strings.TrimRight(trim(in.CustomURL), "/")
		if u != "" {
			if p, err := url.Parse(u); err != nil || p.Scheme != "https" || p.Host == "" {
				return errors.New("公网地址要以 https:// 开头, 明文 http 会把令牌暴露在路上")
			}
		}
		cfg.CustomURL = u
	}
	if in.URLMatch != nil {
		if _, err := regexp.Compile(trim(in.URLMatch)); err != nil {
			return errors.New("地址匹配规则不是合法的正则: " + err.Error())
		}
		cfg.URLMatch = trim(in.URLMatch)
	}
	m.store.SetTunnel(cfg)
	if in.Mode == "" {
		return nil
	}
	return m.SetMode(in.Mode)
}

func bareHost(h string) string {
	h = strings.TrimPrefix(strings.TrimPrefix(h, "https://"), "http://")
	return strings.ToLower(strings.TrimRight(h, "/"))
}
