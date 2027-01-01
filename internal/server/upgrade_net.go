package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// How hxoad upgrade reaches GitHub. It often runs from a shell without proxy
// variables (hxoa exec, a service), where a direct download crawls or stalls
// although the owner's HX-PXY (mihomo) listens locally. So, in order:
//   - HXOAD_UPGRADE_DIRECT=1: direct, nothing else tried
//   - HTTPS_PROXY / https_proxy, then ALL_PROXY / all_proxy (http, https,
//     socks5, socks5h), unless NO_PROXY covers github.com
//   - a local HX-PXY that answers a CONNECT to github.com within
//     hxpxyProbeWait: its mixed-port, then port, from
//     hx-pxy-client/runtime/active.yaml (under XDG_DATA_HOME or
//     ~/.local/share), then 17897 whatever the config says
//   - direct, the log saying why HX-PXY was not taken; when a direct attempt
//     fails at the transport (a stall of downloadIdle without a byte,
//     refused, reset, TLS, timeout) HX-PXY is probed again, with the longer
//     hxpxySwitchWait, and the next try goes through it if it answers, for
//     the download as for the latest-release lookup, SHA256SUMS and --wait's
//     polling. A 404 or 5xx is an answer, not a failed route: downloadVia
//     waits it out (a release still uploading)
// socks5h is taken as socks5: Go 1.22's Transport knows only socks5, whose
// dialer hands the host name to the proxy anyway.
// doctor's proxy probe reads the same environment rule (envProxy).
// --also targets run the upgrade there, with that machine's own environment.

// hxpxyDefaultPort is HX-PXY's mixed port when its runtime config says none;
// a var so tests can point it at a fake.
var hxpxyDefaultPort = "17897"

// hxpxyProbeTarget is what the probe asks HX-PXY to CONNECT to; tests reach it only by the fake proxy.
var hxpxyProbeTarget = "github.com:443"

// hxpxyProbeWait bounds one probe when the upgrade starts; hxpxySwitchWait
// one at the moment a direct attempt failed, when waiting a little longer
// beats failing the whole download.
var (
	hxpxyProbeWait  = 3 * time.Second
	hxpxySwitchWait = 5 * time.Second
)

// proxyEnvKeys are the variables envProxy reads, in order.
var proxyEnvKeys = []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"}

// envProxy is the proxy the environment names for https requests to host,
// and the variable it came from; nil when none applies.
func envProxy(host string) (*url.URL, string) {
	if noProxy(host) {
		return nil, ""
	}
	for _, k := range proxyEnvKeys {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			continue
		}
		if !strings.Contains(v, "://") {
			v = "http://" + v
		}
		u, err := url.Parse(v)
		if err != nil || u.Host == "" {
			continue
		}
		switch u.Scheme {
		case "socks5h":
			u.Scheme = "socks5" // see the top of this file
			return u, k
		case "http", "https", "socks5":
			return u, k
		}
	}
	return nil, ""
}

// noProxy reports NO_PROXY (or no_proxy) covering host.
func noProxy(host string) bool {
	v := os.Getenv("NO_PROXY")
	if v == "" {
		v = os.Getenv("no_proxy")
	}
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimPrefix(strings.TrimSpace(p), ".")
		if p == "*" || p != "" && (host == p || strings.HasSuffix(host, "."+p)) {
			return true
		}
	}
	return false
}

var hxpxyPortRe = regexp.MustCompile(`^(mixed-port|port)\s*:\s*['"]?(\d+)`)

// hxpxyConfigs are where HX-PXY's running config may be: under
// XDG_DATA_HOME, then under HOME.
func hxpxyConfigs() []string {
	var out []string
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		out = append(out, filepath.Join(x, "hx-pxy-client/runtime/active.yaml"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".local/share/hx-pxy-client/runtime/active.yaml"))
	}
	return out
}

// hxpxyAddrs are the addresses a local HX-PXY may listen on, best first:
// the mixed-port of its running config, its port, then the default. The
// default is always tried too: a config that is stale or names another
// listener must not hide an HX-PXY on its usual port.
func hxpxyAddrs() []string {
	var ports []string
	for _, p := range hxpxyConfigs() {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		found := map[string]string{}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if m := hxpxyPortRe.FindStringSubmatch(strings.TrimRight(sc.Text(), "\r")); m != nil && found[m[1]] == "" {
				found[m[1]] = m[2]
			}
		}
		f.Close()
		ports = append(ports, found["mixed-port"], found["port"])
		break
	}
	ports = append(ports, hxpxyDefaultPort)
	var out []string
	seen := map[string]bool{}
	for _, p := range ports {
		if p == "" || p == "0" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, "127.0.0.1:"+p)
	}
	return out
}

// hxpxyAddr is the local HX-PXY's HTTP proxy address as its config names it
// (the first of hxpxyAddrs).
func hxpxyAddr() string { return hxpxyAddrs()[0] }

// probeHXPXY asks the proxy at addr to CONNECT to hxpxyProbeTarget within
// wait; nil is a 200.
func probeHXPXY(ctx context.Context, addr string, wait time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	if d, ok := ctx.Deadline(); ok {
		c.SetDeadline(d)
	}
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", hxpxyProbeTarget, hxpxyProbeTarget)
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
	if err != nil {
		return fmt.Errorf("%v 内没回 CONNECT: %w", wait, err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("CONNECT %s 回 %s", hxpxyProbeTarget, resp.Status)
	}
	return nil
}

// findHXPXY is the first of hxpxyAddrs that answers the probe within wait,
// or "" and why none did.
func findHXPXY(ctx context.Context, wait time.Duration) (addr, why string) {
	var fails []string
	for _, a := range hxpxyAddrs() {
		err := probeHXPXY(ctx, a, wait)
		if err == nil {
			return a, ""
		}
		fails = append(fails, a+": "+clipErr(err))
	}
	return "", "HX-PXY 不通 (" + strings.Join(fails, "; ") + ")"
}

// upgradeNet is the route one upgrade's requests take; a stalled direct
// download may switch it to HX-PXY.
type upgradeNet struct {
	mu      sync.Mutex
	proxy   *url.URL // nil is direct
	how     string   // for the log
	forced  bool     // HXOAD_UPGRADE_DIRECT=1
	fromEnv bool
	tr      *http.Transport
	log     io.Writer // where a switch to HX-PXY is told; nil is nowhere
}

// newUpgradeNet picks the route as described at the top of this file.
func newUpgradeNet(ctx context.Context) *upgradeNet {
	n := &upgradeNet{how: "直连"}
	switch {
	case os.Getenv("HXOAD_UPGRADE_DIRECT") == "1":
		n.forced, n.how = true, "直连 (HXOAD_UPGRADE_DIRECT=1)"
	default:
		if u, k := envProxy("github.com"); u != nil {
			n.proxy, n.fromEnv, n.how = u, true, "经代理 "+bare(u)+" ("+k+")"
		} else if addr, why := findHXPXY(ctx, hxpxyProbeWait); addr != "" {
			n.proxy, n.how = &url.URL{Scheme: "http", Host: addr}, "经 HX-PXY http://"+addr
		} else {
			// the switch after a failed direct attempt probes again, longer
			n.how = "直连; " + why + ", 直连出错时再试"
		}
	}
	n.reset()
	return n
}

func (n *upgradeNet) reset() {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	p := n.proxy
	tr.Proxy = func(*http.Request) (*url.URL, error) { return p, nil }
	n.tr = tr
}

// note is how requests leave now.
func (n *upgradeNet) note() string {
	if n == nil {
		return proxyNote("https://github.com/")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.how
}

// client is an http.Client on the current route.
func (n *upgradeNet) client(timeout time.Duration) *http.Client {
	if n == nil {
		return &http.Client{Timeout: timeout}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return &http.Client{Timeout: timeout, Transport: n.tr}
}

// stalled switches a direct route that was not forced to HX-PXY when it
// answers now; it reports a switch.
func (n *upgradeNet) stalled(ctx context.Context, progress io.Writer) bool {
	return n.fallback(ctx, progress, "直连卡住")
}

// direct reports a route that is direct and may switch.
func (n *upgradeNet) direct() bool {
	if n == nil {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.proxy == nil && !n.forced
}

// fallback is stalled for any direct failure, why saying which. It probes
// HX-PXY again, with the longer hxpxySwitchWait and every candidate port,
// whatever the probe at the start found, and says in progress which way
// the next try goes and why.
func (n *upgradeNet) fallback(ctx context.Context, progress io.Writer, why string) bool {
	if !n.direct() {
		return false
	}
	if progress == nil {
		progress = io.Discard
	}
	addr, no := findHXPXY(ctx, hxpxySwitchWait)
	if addr == "" {
		fmt.Fprintf(progress, "%s %s, %s, 仍直连\n", time.Now().Format("15:04:05"), why, no)
		return false
	}
	n.mu.Lock()
	n.proxy, n.how = &url.URL{Scheme: "http", Host: addr}, "经 HX-PXY http://"+addr
	n.reset()
	n.mu.Unlock()
	fmt.Fprintf(progress, "%s %s, 改走 HX-PXY %s 续传\n", time.Now().Format("15:04:05"), why, addr)
	return true
}

// transportErr reports a failure of the connection itself (refused, reset,
// TLS, timeout, a stall), not an HTTP answer.
func transportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errStalled) || errors.Is(err, errCutShort) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var ue *url.Error
	var ne net.Error
	return errors.As(err, &ue) || errors.As(err, &ne)
}

// directWhy names a direct failure for the switch line.
func directWhy(err error) string {
	if errors.Is(err, errStalled) {
		return "直连卡住"
	}
	return "直连出错 (" + clipErr(err) + ")"
}

func clipErr(err error) string {
	s := err.Error()
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

// do sends a bodiless request on the current route; a direct attempt that
// fails at the transport is sent once more through HX-PXY when it answers.
// noRedirect keeps the first response of a redirect.
func (n *upgradeNet) do(req *http.Request, timeout time.Duration, noRedirect bool) (*http.Response, error) {
	send := func() (*http.Response, error) {
		c := n.client(timeout)
		if noRedirect {
			c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}
		return c.Do(req.Clone(req.Context()))
	}
	resp, err := send()
	if err != nil && transportErr(err) && req.Context().Err() == nil && n.fallback(req.Context(), n.logTo(), directWhy(err)) {
		return send()
	}
	return resp, err
}

func (n *upgradeNet) logTo() io.Writer {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.log
}

// bare is a proxy URL without its user info, which may be a token.
func bare(u *url.URL) string { return u.Scheme + "://" + u.Host }
