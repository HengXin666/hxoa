package server

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DoctorProbe is one measured fact about how this machine reaches the internet.
type DoctorProbe struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Skip   bool   `json:"skip,omitempty"`
	Detail string `json:"detail"`
	MS     int64  `json:"ms,omitempty"`
}

// Doctor is the environment check: what was measured, what it means, and
// the config change that fixes it when one exists.
type Doctor struct {
	At      time.Time     `json:"at"`
	OS      string        `json:"os"`
	Probes  []DoctorProbe `json:"probes"`
	Verdict string        `json:"verdict"`
	Advice  []string      `json:"advice"`
	Fix     *ProviderFix  `json:"fix,omitempty"` // applied as is by the one-click button
}

// ProviderFix is a tunnel setting the doctor can apply without asking for anything.
type ProviderFix struct {
	Mode     string `json:"mode"`
	Protocol string `json:"protocol"`
	Label    string `json:"label"`
}

// dialTLS completes a TLS handshake with addr, from local when set. A bare
// TCP connect proves nothing behind a TUN proxy, which accepts every SYN itself.
func dialTLS(ctx context.Context, addr, sni, local string) (int64, error) {
	nd := &net.Dialer{Timeout: 5 * time.Second}
	if local != "" {
		nd.LocalAddr = &net.TCPAddr{IP: net.ParseIP(local)}
	}
	d := tls.Dialer{NetDialer: nd, Config: &tls.Config{ServerName: sni, InsecureSkipVerify: true}} // reachability only, nothing is sent
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	t0 := time.Now()
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	c.Close()
	return max(time.Since(t0).Milliseconds(), 1), nil
}

// RunDoctor measures the paths each tunnel needs, in parallel, within about five seconds.
func (m *TunnelManager) RunDoctor(ctx context.Context) Doctor {
	d := Doctor{At: time.Now(), OS: runtime.GOOS + "/" + runtime.GOARCH}
	ne := probeNetwork(ctx)
	edges := ne.Edges
	if len(edges) == 0 {
		for _, ip := range dohA(ctx, "region1.v2.argotunnel.com") {
			edges = append(edges, ip+":7844")
		}
	}
	if len(edges) == 0 {
		edges = []string{staticEdges[0] + ":7844"}
	}
	bind := physicalAddr()
	var mu sync.Mutex
	var wg sync.WaitGroup
	res := map[string]DoctorProbe{}
	tcp := func(key, name, addr, sni, local string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := DoctorProbe{Key: key, Name: name}
			ms, err := dialTLS(ctx, addr, sni, local)
			p.OK, p.MS = err == nil, ms
			if err != nil {
				p.Detail = addr + ": " + shortErr(err)
			} else {
				p.Detail = addr + " TLS 握手成功"
			}
			mu.Lock()
			res[key] = p
			mu.Unlock()
		}()
	}
	tcp("web443", "普通外网 (TCP 443)", "1.1.1.1:443", "one.one.one.one", "")
	tcp("cf7844", "Cloudflare 隧道端口 (TCP 7844, 系统路由)", edges[0], "h2.cftunnel.com", "")
	if bind != "" {
		tcp("cf7844nic", "Cloudflare 隧道端口 (TCP 7844, 绕过代理从网卡 "+bind+")", edges[0], "h2.cftunnel.com", bind)
	}
	tcp("ngrok", "ngrok 服务器 (TCP 443)", "connect.ngrok-agent.com:443", "connect.ngrok-agent.com", "")
	wg.Wait()

	fake := DoctorProbe{Key: "fakeip", Name: "DNS 是否被本机代理改写", OK: !ne.FakeIP, Detail: "argotunnel.com 解析正常"}
	if ne.FakeIP {
		fake.Detail = "解析到 198.18.x.x (TUN 代理的 fake-ip), cloudflared 会改用 DoH 查到的真实边缘 IP"
	}
	d.Probes = append(d.Probes, fake, res["web443"], res["cf7844"])
	if p, ok := res["cf7844nic"]; ok {
		d.Probes = append(d.Probes, p)
	} else {
		d.Probes = append(d.Probes, DoctorProbe{Key: "cf7844nic", Name: "绕过代理直连", Skip: true, Detail: "这个系统上找不到可绑定的物理网卡, 跳过"})
	}
	d.Probes = append(d.Probes, res["ngrok"], m.tailscaleProbe(ctx), proxyEnvProbe())
	m.judge(&d)
	return d
}

// tailscaleProbe reports whether Tailscale is installed and logged in.
func (m *TunnelManager) tailscaleProbe(ctx context.Context) DoctorProbe {
	p := DoctorProbe{Key: "tailscale", Name: "Tailscale"}
	bin, ok := findTool("tailscale", m.store.DataDir())
	if !ok {
		p.Skip, p.Detail = true, "没安装"
		return p
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "status").CombinedOutput()
	s := strings.TrimSpace(string(out))
	switch {
	case err == nil:
		p.OK, p.Detail = true, "已登录, 可以用 Funnel"
	case strings.Contains(s, "Logged out"), strings.Contains(s, "NeedsLogin"):
		p.Detail = "已安装但没登录, 先执行 tailscale up"
	case strings.Contains(s, "stopped"):
		p.Detail = "已安装但没启动, 先执行 tailscale up"
	default:
		p.Detail = "tailscaled 没在运行"
	}
	return p
}

// proxyEnvProbe notes proxy variables, which cloudflared ignores for its edge
// connection, and says how hxoad upgrade reaches GitHub by the same rule
// upgrade itself uses (envProxy: HTTPS_PROXY, then ALL_PROXY, http or socks5).
func proxyEnvProbe() DoctorProbe {
	p := DoctorProbe{Key: "proxyenv", Name: "代理环境变量", OK: true}
	switch u, k := envProxy("github.com"); {
	case os.Getenv("HXOAD_UPGRADE_DIRECT") == "1":
		p.Detail = "HXOAD_UPGRADE_DIRECT=1: hxoad upgrade 直连"
	case u != nil:
		p.Detail = k + " 已设置; cloudflared 连边缘不走它, 只有 TUN 模式的代理能接管隧道流量; hxoad upgrade 经 " + bare(u)
	default:
		p.Detail = "没有设置; hxoad upgrade 先试本机 HX-PXY http://" + hxpxyAddr() + ", 连不上再直连"
	}
	return p
}

func (d *Doctor) probe(key string) DoctorProbe {
	for _, p := range d.Probes {
		if p.Key == key {
			return p
		}
	}
	return DoctorProbe{Skip: true}
}
