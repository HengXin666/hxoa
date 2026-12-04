package server

import (
	"context"
	"strings"
	"time"
)

const proxyRule = "在代理规则里把 198.41.192.0/24 和 198.41.200.0/24 (再加域名 argotunnel.com, cftunnel.com) 指到一个代理节点"

// judge turns the probes into one verdict, advice and, when possible, a fix.
func (m *TunnelManager) judge(d *Doctor) {
	cfg := m.store.Tunnel()
	web, sys, nic := d.probe("web443"), d.probe("cf7844"), d.probe("cf7844nic")
	fake := !d.probe("fakeip").OK
	ts, ng := d.probe("tailscale"), d.probe("ngrok")
	cloud := cfg.Mode == "quick" || cfg.Mode == "token"
	switch {
	case !web.OK && !sys.OK:
		d.Verdict = "这台机器现在连不上外网, 任何穿透方式都用不了。"
		d.Advice = append(d.Advice, "检查网络是否已连上 (校园网要先网页认证), 代理软件是否卡死。")
	case sys.OK && fake && cfg.Protocol == "" && !nic.Skip && !nic.OK:
		d.Verdict = "直连被挡住了 Cloudflare 隧道端口, 但经本机代理能通, 当前「自动」线路会绕过代理所以连不上。"
		d.Fix = &ProviderFix{Mode: cfg.Mode, Protocol: "http2", Label: "线路改为 HTTP/2 跟随系统路由 (经代理)"}
	case sys.OK:
		d.Verdict = "Cloudflare 隧道端口可达, Cloudflare 隧道可以直接用。"
		if cfg.Mode == "off" {
			d.Advice = append(d.Advice, "在下面选一种方式开启; 想要地址不变就用固定域名。")
		}
	case !nic.Skip && nic.OK && fake:
		d.Verdict = "本机代理拦住了 Cloudflare 隧道端口, 绕过代理从网卡直连能通。"
		d.Fix = &ProviderFix{Mode: cfg.Mode, Protocol: "", Label: "线路改为自动 (HTTP/2, 从网卡直连)"}
	case !nic.Skip && nic.OK:
		d.Verdict = "本机代理拦住了 Cloudflare 隧道端口, 绕过代理直连能通。"
		d.Advice = append(d.Advice, "在代理规则里让 198.41.192.0/24 和 198.41.200.0/24 走直连 (DIRECT)。")
	default:
		d.Verdict = "这个网络挡住了 Cloudflare 隧道端口 7844 (校园网, 公司网常见), 普通 443 是通的。"
		switch {
		case ts.OK:
			d.Fix = &ProviderFix{Mode: "tailscale", Label: "改用 Tailscale Funnel (走 443, 公网地址会变, 要重新复制连接提示)"}
		case ng.OK && cfg.NgrokToken != "":
			d.Fix = &ProviderFix{Mode: "ngrok", Label: "改用 ngrok (走 443, 公网地址会变, 要重新复制连接提示)"}
		}
		d.Advice = append(d.Advice,
			"换走 443 的方式: Tailscale Funnel (装好并 tailscale up 即可, TLS 在本机结束, 最安全) 或 ngrok (免费账号送一个固定域名)。",
			proxyRule+", 再把 Cloudflare 线路设为 HTTP/2, 这样地址不变。")
	}
	if d.Fix != nil && (d.Fix.Mode == "off" || (d.Fix.Mode == cfg.Mode && !cloud)) {
		d.Advice = append(d.Advice, "如果改用 Cloudflare 隧道, 把"+strings.TrimPrefix(d.Fix.Label, "线路")+"。")
		d.Fix = nil
	}
	if d.Fix != nil && cloud && d.Fix.Mode == cfg.Mode && d.Fix.Protocol == cfg.Protocol {
		d.Fix = nil
	}
	if m.metrics != "" || (m.fixed != "" && !m.managed()) {
		d.Advice = append(d.Advice, "现在的公网地址由外部程序提供 (启动参数 -public-url 或 docker sidecar), hxoad 改不到它; 按上面的结论改那边的配置, 或在下面让 hxoad 自己管隧道。")
	}
}

// heal runs after repeated probe failures: it applies only a cloudflared line
// change, which keeps the public URL, never a provider switch, which would not.
func (m *TunnelManager) heal() {
	cfg := m.store.Tunnel()
	if cfg.Mode != "quick" && cfg.Mode != "token" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d := m.RunDoctor(ctx)
	m.setDoctor(d)
	if d.Fix == nil || d.Fix.Mode != cfg.Mode || d.Fix.Protocol == cfg.Protocol {
		m.logLine("自动体检: " + d.Verdict)
		return
	}
	p := d.Fix.Protocol
	m.logLine("自动修复: " + d.Verdict + " -> " + d.Fix.Label)
	m.SetProvider(ProviderInput{Mode: cfg.Mode, Protocol: &p})
}

func (m *TunnelManager) setDoctor(d Doctor) {
	m.mu.Lock()
	m.doctor = &d
	m.mu.Unlock()
}

// LastDoctor is the newest environment check, run by hand or by auto repair.
func (m *TunnelManager) LastDoctor() *Doctor {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.doctor
}
