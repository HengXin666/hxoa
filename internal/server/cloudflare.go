package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// TunnelManager runs the tunnel program for hxoad, so the user never
// installs or configures it by hand. Modes:
//   - quick:     free *.trycloudflare.com address, no account, changes on restart
//   - token:     a Cloudflare named tunnel (fixed hostname) run from its token
//   - ngrok:     ngrok agent, fixed free static domain with an authtoken
//   - tailscale: Tailscale Funnel, TLS ends on this machine
//   - custom:    any command the user gives (frp, ssh -R, devtunnel ...)
//   - external:  cloudflared runs elsewhere (docker sidecar); we only read its URL
//   - off:       no tunnel (public URL set by flag, or LAN use)
type TunnelManager struct {
	store   *Store
	target  string // e.g. http://127.0.0.1:7070
	fixed   string // -public-url, used while no managed tunnel runs
	metrics string // external sidecar metrics URL
	reach   *Reach

	mu      sync.Mutex
	stop    context.CancelFunc
	url     string
	state   string // stopped | downloading | starting | running | error
	lastErr string
	logs    []string
	gen     int
	netdesc string
	doctor  *Doctor
	proc    *tunProc // the running program, for a hot upgrade to hand over
}

func NewTunnelManager(store *Store, agentAddr, fixed, metrics string) *TunnelManager {
	host, port, _ := net.SplitHostPort(agentAddr)
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	m := &TunnelManager{store: store, target: "http://" + net.JoinHostPort(host, port),
		fixed: strings.TrimRight(fixed, "/"), metrics: strings.TrimRight(metrics, "/"), state: "stopped"}
	m.reach = newReach(store.DataDir())
	if m.metrics != "" {
		go m.pollMetrics()
	}
	return m
}

// Start applies the saved config (called at boot and after every change).
func (m *TunnelManager) Start() {
	cfg := m.store.Tunnel()
	m.halt()
	if spec, ok := m.spec(cfg); ok {
		go m.supervise(cfg, spec, m.takeOver(spec))
	} else {
		m.takeOver(runSpec{})
	}
	m.reach.Soon()
}

// managed reports whether hxoad runs a tunnel itself right now.
func (m *TunnelManager) managed() bool {
	mode := m.store.Tunnel().Mode
	return m.metrics == "" && mode != "" && mode != "off"
}

func (m *TunnelManager) URL() string {
	m.mu.Lock()
	u := m.url
	m.mu.Unlock()
	if m.fixed != "" && (!m.managed() || u == "") {
		return m.fixed
	}
	return u
}

// Local is the agent API's own address, the tunnel's target.
func (m *TunnelManager) Local() string { return m.target }

// via names the path the public URL takes, the key reachability stats are kept under.
func (m *TunnelManager) via() string {
	if m.metrics != "" {
		return "external"
	}
	if m.managed() {
		m.mu.Lock()
		u := m.url
		m.mu.Unlock()
		if u != "" || m.fixed == "" {
			return m.store.Tunnel().Mode
		}
	}
	if m.fixed != "" {
		return "fixed"
	}
	return "off"
}

type TunnelStatus struct {
	Mode     string         `json:"mode"`
	State    string         `json:"state"`
	URL      string         `json:"url"`
	Hostname string         `json:"hostname,omitempty"`
	Error    string         `json:"error,omitempty"`
	Logs     []string       `json:"logs"`
	Binary   string         `json:"binary,omitempty"`
	Fixed    bool           `json:"fixed,omitempty"`     // the -public-url is what AI uses now
	FixedURL string         `json:"fixed_url,omitempty"` // the -public-url, a fallback while no managed tunnel runs
	Hint     string         `json:"hint,omitempty"`      // plain-language reason when not running
	Network  string         `json:"network,omitempty"`   // how cloudflared dials Cloudflare
	Via      string         `json:"via"`                 // key of the path in reachability stats
	Settings tunnelSettings `json:"settings"`
}

// tunnelSettings is the saved provider config the panel edits, secrets masked.
type tunnelSettings struct {
	Protocol    string          `json:"protocol,omitempty"`
	NgrokToken  bool            `json:"ngrok_token"`
	NgrokDomain string          `json:"ngrok_domain,omitempty"`
	Command     string          `json:"command,omitempty"`
	CustomURL   string          `json:"custom_url,omitempty"`
	URLMatch    string          `json:"url_match,omitempty"`
	Tools       map[string]bool `json:"tools"` // which programs are installed here
}

func (m *TunnelManager) Status() TunnelStatus {
	cfg := m.store.Tunnel()
	via := m.via()
	m.mu.Lock()
	defer m.mu.Unlock()
	mode := cfg.Mode
	if mode == "" {
		mode = "off"
	}
	if m.metrics != "" {
		mode = "external"
	}
	st := TunnelStatus{Mode: mode, State: m.state, URL: m.url, Hostname: cfg.Hostname, Error: m.lastErr,
		Logs: append([]string{}, m.logs...), FixedURL: m.fixed, Via: via}
	if via == "fixed" {
		st.Fixed, st.URL = true, m.fixed
	}
	if mode != "off" && mode != "external" {
		st.Hint = diagnose(m.logs, m.state)
	}
	if mode == "quick" || mode == "token" {
		st.Network = m.netdesc
	}
	st.Binary, _ = findTool("cloudflared", m.store.DataDir())
	st.Settings = tunnelSettings{Protocol: cfg.Protocol, NgrokToken: cfg.NgrokToken != "", NgrokDomain: cfg.NgrokDomain,
		Command: cfg.Command, CustomURL: cfg.CustomURL, URLMatch: cfg.URLMatch, Tools: map[string]bool{}}
	for _, t := range []string{"cloudflared", "ngrok", "tailscale", "ssh"} {
		_, ok := findTool(t, m.store.DataDir())
		st.Settings.Tools[t] = ok
	}
	return st
}

func (m *TunnelManager) setURL(u string) {
	m.mu.Lock()
	if m.url != u && u != "" {
		log.Printf("tunnel: %s", u)
	}
	m.url = u
	m.mu.Unlock()
}

func (m *TunnelManager) setState(st, errMsg string) {
	m.mu.Lock()
	m.state, m.lastErr = st, errMsg
	m.mu.Unlock()
}

func (m *TunnelManager) logLine(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, time.Now().Format("15:04:05 ")+s)
	if len(m.logs) > 60 {
		m.logs = m.logs[len(m.logs)-60:]
	}
}

// Halt stops the managed tunnel, e.g. before the process execs a new version.
func (m *TunnelManager) Halt() { m.halt() }

func (m *TunnelManager) halt() {
	m.mu.Lock()
	m.gen++
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
	m.url = ""
	m.state = "stopped"
	m.lastErr = ""
	m.netdesc = ""
	m.mu.Unlock()
}

// supervise keeps one tunnel program running, restarting it with backoff.
// adopt is a program the previous hxoad image left running, watched first.
func (m *TunnelManager) supervise(cfg TunnelConfig, sp runSpec, adopt *tunnelSnap) {
	m.mu.Lock()
	gen := m.gen
	ctx, cancel := context.WithCancel(context.Background())
	m.stop = cancel
	m.mu.Unlock()
	alive := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.gen == gen && ctx.Err() == nil
	}
	backoff := 3 * time.Second
	for alive() {
		if adopt != nil {
			start, err := m.runAdopted(ctx, sp, adopt)
			adopt = nil
			if !alive() {
				return
			}
			backoff = m.exited(sp, start, err, backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}
		bin, err := sp.binary(ctx)
		if err != nil {
			m.setState("error", err.Error())
			m.logLine(sp.name + " 不可用: " + err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
			continue
		}
		m.setState("starting", "")
		env := scrubEnv(os.Environ())
		if sp.prepare != nil {
			desc, extra := sp.prepare(ctx)
			m.mu.Lock()
			m.netdesc = desc
			m.mu.Unlock()
			m.logLine("网络: " + desc)
			env = append(env, extra...)
		}
		cmd := exec.CommandContext(ctx, bin, sp.args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = append(env, sp.env...) // secrets go here, never on argv where ps shows them
		out, _ := cmd.StderrPipe()
		cmd.Stdout = cmd.Stderr
		start := time.Now()
		if err := cmd.Start(); err != nil {
			m.setState("error", err.Error())
			return
		}
		if sp.fixedURL != "" {
			m.setURL(sp.fixedURL)
		}
		m.setProc(&tunProc{pid: cmd.Process.Pid, out: out.(*os.File), sig: sp.sig(), since: start})
		m.watch(sp, out)
		err = cmd.Wait()
		m.setProc(nil)
		if !alive() {
			return
		}
		backoff = m.exited(sp, start, err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// exited records that the program stopped and returns the next backoff.
func (m *TunnelManager) exited(sp runSpec, start time.Time, err error, backoff time.Duration) time.Duration {
	msg := sp.name + " 退出"
	if err != nil {
		msg += ": " + err.Error()
	}
	m.setState("error", msg)
	if sp.fixedURL == "" {
		m.setURL("")
	}
	m.reach.Soon()
	if time.Since(start) > time.Minute {
		return 3 * time.Second
	} else if backoff < time.Minute {
		return backoff * 2
	}
	return backoff
}

// watch reads the program's output, picking up its public URL and readiness.
func (m *TunnelManager) watch(sp runSpec, out interface{ Read([]byte) (int, error) }) {
	defer m.watchDone()
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := ansiRe.ReplaceAllString(sc.Text(), "")
		for _, sec := range sp.secrets {
			if sec != "" {
				line = strings.ReplaceAll(line, sec, "***")
			}
		}
		m.logLine(trimLog(line))
		if sp.urlRe != nil {
			if mm := sp.urlRe.FindStringSubmatch(line); mm != nil {
				u := mm[len(mm)-1]
				m.setURL(strings.TrimRight(u, "/"))
				m.setState("running", "")
				m.reach.Soon()
			}
		}
		for _, r := range sp.ready {
			if strings.Contains(line, r) {
				m.setState("running", "")
				m.reach.Soon()
			}
		}
	}
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func trimLog(s string) string {
	// cloudflared lines start with a timestamp and level; keep the message.
	if i := strings.Index(s, " INF "); i >= 0 {
		return s[i+5:]
	}
	if i := strings.Index(s, " ERR "); i >= 0 {
		return "ERR " + s[i+5:]
	}
	if i := strings.Index(s, " WRN "); i >= 0 {
		return "WRN " + s[i+5:]
	}
	return s
}

func (m *TunnelManager) pollMetrics() {
	client := &http.Client{Timeout: 3 * time.Second}
	for {
		resp, err := client.Get(m.metrics + "/quicktunnel")
		if err == nil {
			var v struct {
				Hostname string `json:"hostname"`
			}
			json.NewDecoder(resp.Body).Decode(&v)
			resp.Body.Close()
			if v.Hostname != "" {
				m.setURL("https://" + v.Hostname)
				m.setState("running", "")
			}
		}
		time.Sleep(5 * time.Second)
	}
}

// SetMode switches to an already configured mode and persists the choice.
func (m *TunnelManager) SetMode(mode string) error {
	cfg := m.store.Tunnel()
	known := false
	for _, k := range tunnelModes {
		known = known || k == mode
	}
	if !known {
		return errors.New("未知模式 " + mode)
	}
	if why := cfg.configured(mode); why != "" {
		return errors.New(why)
	}
	cfg.Mode = mode
	m.store.SetTunnel(cfg)
	m.Start()
	return nil
}

// scrubEnv drops hxoad's own secrets from a child's environment.
func scrubEnv(env []string) []string {
	out := env[:0:0]
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(k, "HXOA_") || strings.HasPrefix(k, "CF_") || k == "TUNNEL_TOKEN" || k == "NGROK_AUTHTOKEN" {
			continue
		}
		out = append(out, e)
	}
	return out
}
