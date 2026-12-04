package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Many desktop machines run a TUN proxy (Clash/mihomo, sing-box ...) in
// fake-ip mode. Cloudflare's edge names then resolve to 198.18.x.x and
// cloudflared's QUIC dials time out forever. We detect that and launch
// cloudflared the way that survives it: HTTP/2, real edge IPs, and the
// physical NIC as source address.

var fakeNet = &net.IPNet{IP: net.IPv4(198, 18, 0, 0), Mask: net.CIDRMask(15, 32)}

// Known-good Cloudflare tunnel edge addresses, used when DNS is hijacked
// and DoH is unavailable too.
var staticEdges = []string{"198.41.192.227", "198.41.192.167", "198.41.200.193", "198.41.200.233"}

type netEnv struct {
	FakeIP bool     // edge names resolve into 198.18.0.0/15
	Bind   string   // physical NIC address to dial from
	Edges  []string // ip:7844
}

func probeNetwork(ctx context.Context) netEnv {
	var e netEnv
	ips, _ := net.DefaultResolver.LookupIP(ctx, "ip4", "region1.v2.argotunnel.com")
	for _, ip := range ips {
		if fakeNet.Contains(ip) {
			e.FakeIP = true
		}
	}
	if !e.FakeIP {
		return e
	}
	e.Bind = physicalAddr()
	for _, name := range []string{"region1.v2.argotunnel.com", "region2.v2.argotunnel.com"} {
		for _, ip := range dohA(ctx, name) {
			e.Edges = append(e.Edges, ip+":7844")
		}
	}
	if len(e.Edges) == 0 {
		for _, ip := range staticEdges {
			e.Edges = append(e.Edges, ip+":7844")
		}
	}
	return e
}

// env returns cloudflared environment for this network. proto "" picks
// HTTP/2 from the physical NIC, which passes firewalls that drop UDP 7844;
// a forced protocol follows the system route, so a TUN proxy can carry it.
func (e netEnv) env(proto string) []string {
	p := proto
	if p == "" {
		p = "http2"
	}
	out := []string{"TUNNEL_TRANSPORT_PROTOCOL=" + p}
	if e.FakeIP {
		out = append(out, "TUNNEL_NO_PRECHECKS=true")
		if len(e.Edges) > 0 {
			out = append(out, "TUNNEL_EDGE="+strings.Join(e.Edges, ","))
		}
		if e.Bind != "" && proto == "" {
			out = append(out, "TUNNEL_EDGE_BIND_ADDRESS="+e.Bind)
		}
	}
	return out
}

func (e netEnv) describe(proto string) string {
	name := map[string]string{"": "HTTP/2", "http2": "HTTP/2 (指定)", "quic": "QUIC (指定)"}[proto]
	if !e.FakeIP {
		return name + " 直连"
	}
	s := "检测到本机代理的 fake-ip, 已绕开 DNS: " + name
	if e.Bind != "" && proto == "" {
		s += ", 从网卡 " + e.Bind + " 直连"
	} else {
		s += ", 按系统路由 (可经代理)"
	}
	return s
}

// dohA asks Cloudflare's DNS-over-HTTPS for real A records.
func dohA(ctx context.Context, name string) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://cloudflare-dns.com/dns-query?type=A&name="+name, nil)
	req.Header.Set("Accept", "application/dns-json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer r.Body.Close()
	var j struct {
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		}
	}
	json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&j)
	var out []string
	for _, a := range j.Answer {
		if ip := net.ParseIP(a.Data); a.Type == 1 && ip != nil && !fakeNet.Contains(ip) {
			out = append(out, a.Data)
		}
	}
	return out
}

// physicalAddr is the IPv4 address of the interface behind the main
// table's default route that is not a TUN device.
func physicalAddr() string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 || fs[1] != "00000000" {
			continue
		}
		name := fs[0]
		if strings.HasPrefix(name, "tun") || strings.HasPrefix(name, "utun") || strings.Contains(name, "Meta") || strings.Contains(name, "clash") || strings.HasPrefix(name, "singbox") {
			continue
		}
		ifc, err := net.InterfaceByName(name)
		if err != nil {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
				return ipn.IP.String()
			}
		}
	}
	return ""
}

// Diagnosis turns cloudflared's log into one plain sentence, or "".
func diagnose(logs []string, state string) string {
	if state == "running" {
		return ""
	}
	tail := logs
	if len(tail) > 30 {
		tail = tail[len(tail)-30:]
	}
	has := func(s string) bool {
		for _, l := range tail {
			if strings.Contains(l, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("下载 cloudflared 失败"):
		return "cloudflared 下载失败, 检查这台机器能否访问 GitHub。"
	case has("status 429"):
		return "Cloudflare 限流了快速隧道 (429), 等几分钟会自动重试, 或改用固定域名。"
	case has("quick tunnel provisioning failed"), has("failed to request quick Tunnel"):
		return "向 trycloudflare.com 申请快速隧道失败, 稍后会自动重试。长期使用建议配固定域名。"
	case has("198.18."):
		return "本机代理 (TUN fake-ip) 拦住了到 Cloudflare 的连接。hxoad 会自动改用 HTTP/2 和网卡直连, 重启隧道即可。"
	case has("failed to dial to edge with quic"), has("UDP Connectivity"):
		return "网络挡住了 UDP (QUIC)。在线路里改用 HTTP/2, 或换走 443 的 Tailscale Funnel / ngrok。"
	case has("TLS handshake with edge"):
		return "连得上 Cloudflare 但握手失败, 多半是代理或防火墙在中间截断, 稍后会自动重试。"
	case has("Unauthorized"), has("invalid token"), has("Invalid tunnel secret"):
		return "隧道 token 无效或隧道已被删除, 重新配置固定域名。"
	case has("status 429"), has("429 Too Many Requests"), has("rate limit"):
		return "Cloudflare 限流了快速隧道, 等几分钟再试, 或改用固定域名。"
	case has("ERR_NGROK_4018"), has("ERR_NGROK_105"), has("authentication failed"):
		return "ngrok authtoken 无效, 到 dashboard.ngrok.com 复制 Your Authtoken 重新填。"
	case has("ERR_NGROK_108"):
		return "这个 ngrok 账号已有一个会话在别处运行, 免费版只能同时开一个。"
	case has("ERR_NGROK_"):
		return "ngrok 报错, 展开原始日志看 ERR_NGROK 编号。"
	case has("Funnel not available"), has("funnel is not enabled"), has("HTTPS is not enabled"):
		return "这个 Tailscale 节点还没开 Funnel: 在管理台 Access controls 给它加 funnel 属性并开启 HTTPS 证书。"
	case has("Access denied"), has("--operator"):
		return "当前用户不能操作 tailscale, 执行一次 sudo tailscale set --operator=$USER 。"
	case has("command not found"):
		return "自定义命令里的程序没装, 或不在 PATH 里。"
	case has("i/o timeout"), has("no recent network activity"):
		return "连隧道服务器超时: 网络可能挡住了它的端口 (Cloudflare 用 7844)。可以改用走 443 的 Tailscale Funnel 或 ngrok, 或让代理转发这段流量。"
	case has("no such host"), has("lookup "):
		return "DNS 解析失败, 这台机器现在可能没联网。"
	}
	return ""
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && len(s) > 80 {
		s = s[i+2:]
	}
	if strings.Contains(s, "deadline exceeded") || strings.Contains(s, "Timeout") {
		return "超时"
	}
	return s
}
