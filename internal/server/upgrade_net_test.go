package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func clearProxyEnv(t *testing.T) {
	for _, k := range append(proxyEnvKeys, "NO_PROXY", "no_proxy", "HXOAD_UPGRADE_DIRECT") {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "")
	deadPort(t)
}

// deadPort points the default HX-PXY port at a port nothing listens on.
func deadPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	old := hxpxyDefaultPort
	hxpxyDefaultPort = p
	t.Cleanup(func() { hxpxyDefaultPort = old })
}

// fakePXY is an HTTP proxy like HX-PXY's mixed port: CONNECT answers 200
// (the probe), a plain GET is forwarded and marked.
func fakePXY(t *testing.T) (addr string, hits *atomic.Int32) {
	hits = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			w.WriteHeader(200)
			return
		}
		hits.Add(1)
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), nil)
		req.Header = r.Header.Clone()
		req.Header.Set("X-Via-Pxy", "1")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), hits
}

func writeActive(t *testing.T, body string) {
	dir := filepath.Join(os.Getenv("HOME"), ".local/share/hx-pxy-client/runtime")
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "active.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEnvProxyRule(t *testing.T) {
	clearProxyEnv(t)
	if u, _ := envProxy("github.com"); u != nil {
		t.Fatal(u)
	}
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:17898")
	if u, k := envProxy("github.com"); u == nil || u.Scheme != "socks5" || k != "ALL_PROXY" {
		t.Fatal("ALL_PROXY is used, as doctor says", u, k)
	}
	if p := proxyEnvProbe(); !strings.Contains(p.Detail, "hxoad upgrade 经 socks5://127.0.0.1:17898") {
		t.Fatal(p.Detail)
	}
	t.Setenv("https_proxy", "127.0.0.1:17899")
	if u, k := envProxy("github.com"); u == nil || u.String() != "http://127.0.0.1:17899" || k != "https_proxy" {
		t.Fatal("HTTPS_PROXY before ALL_PROXY", u, k)
	}
	t.Setenv("NO_PROXY", "example.org,.github.com")
	if u, _ := envProxy("github.com"); u != nil {
		t.Fatal("NO_PROXY", u)
	}
}

func TestHXPXYAddr(t *testing.T) {
	clearProxyEnv(t)
	hxpxyDefaultPort = "17897"
	if a := hxpxyAddr(); a != "127.0.0.1:17897" {
		t.Fatal(a)
	}
	writeActive(t, "port: 17899\nsocks-port: 17898\nmixed-port: 27897\n")
	if a := hxpxyAddr(); a != "127.0.0.1:27897" {
		t.Fatal(a)
	}
	if a := strings.Join(hxpxyAddrs(), ","); a != "127.0.0.1:27897,127.0.0.1:17899,127.0.0.1:17897" {
		t.Fatal("the default port is always a candidate", a)
	}
	writeActive(t, "port: '17899'\n")
	if a := hxpxyAddr(); a != "127.0.0.1:17899" {
		t.Fatal(a)
	}
}

// No proxy variables: a local HX-PXY that answers is used, and the log says so.
func TestUpgradeUsesHXPXY(t *testing.T) {
	clearProxyEnv(t)
	addr, hits := fakePXY(t)
	_, port, _ := net.SplitHostPort(addr)
	writeActive(t, "mixed-port: "+port+"\n")
	body := bytes.Repeat([]byte("x"), 2<<20)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "hxoad", time.Time{}, bytes.NewReader(body))
	}))
	defer origin.Close()
	nt := newUpgradeNet(context.Background())
	if nt.note() != "经 HX-PXY http://"+addr {
		t.Fatal(nt.note())
	}
	if err := downloadVia(context.Background(), nt, origin.URL, filepath.Join(t.TempDir(), "hxoad"), io.Discard); err != nil || hits.Load() != 1 {
		t.Fatal(err, hits.Load())
	}
	t.Setenv("HXOAD_UPGRADE_DIRECT", "1")
	if nt := newUpgradeNet(context.Background()); nt.note() != "直连 (HXOAD_UPGRADE_DIRECT=1)" || nt.stalled(context.Background(), io.Discard) {
		t.Fatal("forced direct", nt.note())
	}
}

// A direct download that stalls retries through HX-PXY once it answers.
func TestStalledDirectSwitchesToHXPXY(t *testing.T) {
	clearProxyEnv(t)
	old := downloadIdle
	downloadIdle = 200 * time.Millisecond
	defer func() { downloadIdle = old }()
	writeActive(t, "mixed-port: 1\n") // nothing there: the first pick is direct
	nt := newUpgradeNet(context.Background())
	if !strings.HasPrefix(nt.note(), "直连; HX-PXY 不通") {
		t.Fatal(nt.note())
	}
	body := bytes.Repeat([]byte("y"), 2<<20)
	var direct atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Pxy") == "" {
			direct.Add(1)
			w.Header().Set("Content-Length", "2097152")
			w.Write([]byte("y"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "hxoad", time.Time{}, bytes.NewReader(body))
	}))
	defer origin.Close()
	addr, hits := fakePXY(t)
	_, port, _ := net.SplitHostPort(addr)
	writeActive(t, "mixed-port: "+port+"\n") // HX-PXY came up meanwhile
	var log bytes.Buffer
	dst := filepath.Join(t.TempDir(), "hxoad")
	if err := downloadVia(context.Background(), nt, origin.URL, dst, &log); err != nil {
		t.Fatal(err, log.String())
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, body) || direct.Load() != 1 || hits.Load() != 1 || !strings.Contains(log.String(), "直连卡住, 改走 HX-PXY "+addr) {
		t.Fatalf("%d bytes, direct %d, proxied %d\n%s", len(got), direct.Load(), hits.Load(), log.String())
	}
}

// resetDirect is an origin that drops every direct connection at once and
// serves what HX-PXY forwards: body, or a redirect for /latest.
func resetDirect(t *testing.T, body []byte) (*httptest.Server, *atomic.Int32) {
	var direct atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Pxy") == "" {
			direct.Add(1)
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		if strings.HasSuffix(r.URL.Path, "/latest") {
			w.Header().Set("Location", "/x/releases/tag/v9.9.9")
			w.WriteHeader(302)
			return
		}
		http.ServeContent(w, r, "f", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(origin.Close)
	return origin, &direct
}

// directThenPXY is a route that starts direct, with HX-PXY up by the time it fails.
func directThenPXY(t *testing.T) (*upgradeNet, *atomic.Int32, string) {
	clearProxyEnv(t)
	writeActive(t, "mixed-port: 1\n")
	nt := newUpgradeNet(context.Background())
	if !strings.HasPrefix(nt.note(), "直连; HX-PXY 不通") {
		t.Fatal(nt.note())
	}
	addr, hits := fakePXY(t)
	_, port, _ := net.SplitHostPort(addr)
	writeActive(t, "mixed-port: "+port+"\n")
	return nt, hits, addr
}

// A direct download whose connection is refused or reset switches to HX-PXY
// at once, without burning the direct retries.
func TestDirectErrorSwitchesToHXPXY(t *testing.T) {
	nt, hits, addr := directThenPXY(t)
	body := bytes.Repeat([]byte("z"), 2<<20)
	origin, direct := resetDirect(t, body)
	var log bytes.Buffer
	dst := filepath.Join(t.TempDir(), "hxoad")
	if err := downloadVia(context.Background(), nt, origin.URL+"/hxoad", dst, &log); err != nil {
		t.Fatal(err, log.String())
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, body) || direct.Load() != 1 || hits.Load() != 1 || !strings.Contains(log.String(), "直连出错") || !strings.Contains(log.String(), "改走 HX-PXY "+addr) {
		t.Fatalf("%d bytes, direct %d, proxied %d\n%s", len(got), direct.Load(), hits.Load(), log.String())
	}
	if !transportErr(fmt.Errorf("x%w", quiet(errCutShort))) || transportErr(errors.New("下载失败 HTTP 404")) {
		t.Fatal("transportErr")
	}
}

// The latest-release lookup (its redirect read), SHA256SUMS and --wait's
// polling fall back to HX-PXY the same way.
func TestLookupAndWaitFallBackToHXPXY(t *testing.T) {
	nt, hits, _ := directThenPXY(t)
	var log bytes.Buffer
	nt.log = &log
	origin, direct := resetDirect(t, []byte("sums"))
	req, _ := http.NewRequestWithContext(context.Background(), "HEAD", origin.URL+"/x/releases/latest", nil)
	resp, err := nt.do(req, 5*time.Second, true)
	if err != nil || resp.StatusCode != 302 || !strings.HasSuffix(resp.Header.Get("Location"), "/tag/v9.9.9") {
		t.Fatal(err, resp)
	}
	resp.Body.Close()
	if direct.Load() != 1 || hits.Load() != 1 || !strings.Contains(log.String(), "直连出错") {
		t.Fatal(direct.Load(), hits.Load(), log.String())
	}

	nt, hits, _ = directThenPXY(t)
	origin, direct = resetDirect(t, []byte("sums"))
	if s, err := fetchTextVia(context.Background(), nt, origin.URL+"/SHA256SUMS"); err != nil || s != "sums" || direct.Load() != 1 {
		t.Fatal(s, err, direct.Load())
	}

	nt, hits, _ = directThenPXY(t)
	origin, direct = resetDirect(t, []byte("bin"))
	if err := waitRelease(context.Background(), nt, origin.URL+"/", io.Discard); err != nil || direct.Load() != 1 || hits.Load() != 2 {
		t.Fatal(err, direct.Load(), hits.Load())
	}
}

// socks5h (common in ALL_PROXY) is taken as socks5: Go 1.22's Transport
// would otherwise speak HTTP CONNECT to the SOCKS port on every request.
func TestSocks5hProxy(t *testing.T) {
	clearProxyEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	first := make(chan byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		b := make([]byte, 1)
		c.Read(b)
		first <- b[0]
		c.Close()
	}()
	t.Setenv("ALL_PROXY", "socks5h://"+ln.Addr().String())
	u, k := envProxy("github.com")
	if u == nil || u.Scheme != "socks5" || k != "ALL_PROXY" {
		t.Fatal(u, k)
	}
	nt := newUpgradeNet(context.Background())
	if nt.note() != "经代理 socks5://"+ln.Addr().String()+" (ALL_PROXY)" {
		t.Fatal(nt.note())
	}
	req, _ := http.NewRequest("GET", "http://example.invalid/", nil)
	nt.client(2 * time.Second).Do(req)
	select {
	case b := <-first:
		if b != 5 {
			t.Fatalf("the proxy got %q, not a SOCKS5 greeting", b)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the proxy was never dialed")
	}
}

// slowPXY is fakePXY whose CONNECT answer takes delay, like an HX-PXY busy
// starting up or picking a node.
func slowPXY(t *testing.T, delay time.Duration) (string, *atomic.Int32) {
	hits := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			time.Sleep(delay)
			w.WriteHeader(200)
			return
		}
		hits.Add(1)
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), nil)
		req.Header = r.Header.Clone()
		req.Header.Set("X-Via-Pxy", "1")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), hits
}

// stallDirect is an origin whose direct answers send one byte and then
// nothing, and that serves body to what HX-PXY forwards.
func stallDirect(t *testing.T, body []byte) (*httptest.Server, *atomic.Int32) {
	var direct atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Pxy") == "" {
			direct.Add(1)
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.Write(body[:1])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "hxoad", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(origin.Close)
	return origin, &direct
}

func shortIdle(t *testing.T) {
	old := downloadIdle
	downloadIdle = 200 * time.Millisecond
	t.Cleanup(func() { downloadIdle = old })
}

// The owner's case: no proxy variables, the probe at the start fails, the
// direct download stalls, HX-PXY answers on its usual port although
// active.yaml names another one. The first stall switches to it.
func TestStallWithStaleConfigSwitchesToDefaultPort(t *testing.T) {
	clearProxyEnv(t)
	shortIdle(t)
	deadP := hxpxyDefaultPort                 // clearProxyEnv left the default port dead
	writeActive(t, "mixed-port: "+deadP+"\n") // stale: names a port nothing listens on
	nt := newUpgradeNet(context.Background()) // HX-PXY not up yet: direct
	if !strings.HasPrefix(nt.note(), "直连; HX-PXY 不通 (127.0.0.1:"+deadP) {
		t.Fatal(nt.note())
	}
	addr, hits := fakePXY(t) // HX-PXY up on its default port, the config still stale
	_, port, _ := net.SplitHostPort(addr)
	hxpxyDefaultPort = port
	body := bytes.Repeat([]byte("s"), 2<<20)
	origin, direct := stallDirect(t, body)
	var log bytes.Buffer
	dst := filepath.Join(t.TempDir(), "hxoad")
	if err := downloadVia(context.Background(), nt, origin.URL+"/hxoad", dst, &log); err != nil {
		t.Fatal(err, log.String())
	}
	got, _ := os.ReadFile(dst)
	l := log.String()
	if !bytes.Equal(got, body) || direct.Load() != 1 || hits.Load() != 1 ||
		!strings.Contains(l, "第 1/3 次下载中断 (直连; HX-PXY 不通") ||
		!strings.Contains(l, "直连卡住, 改走 HX-PXY "+addr+" 续传") {
		t.Fatalf("%d bytes, direct %d, proxied %d\n%s", len(got), direct.Load(), hits.Load(), l)
	}
}

// An HX-PXY slower than the start's probe is still found at the switch,
// which waits longer.
func TestSwitchProbeWaitsLonger(t *testing.T) {
	clearProxyEnv(t)
	shortIdle(t)
	oldP, oldS := hxpxyProbeWait, hxpxySwitchWait
	hxpxyProbeWait, hxpxySwitchWait = 100*time.Millisecond, 2*time.Second
	defer func() { hxpxyProbeWait, hxpxySwitchWait = oldP, oldS }()
	addr, hits := slowPXY(t, 400*time.Millisecond)
	_, port, _ := net.SplitHostPort(addr)
	writeActive(t, "mixed-port: "+port+"\n")
	nt := newUpgradeNet(context.Background())
	if !strings.HasPrefix(nt.note(), "直连; HX-PXY 不通 ("+addr) {
		t.Fatal(nt.note())
	}
	body := bytes.Repeat([]byte("w"), 2<<20)
	origin, direct := stallDirect(t, body)
	var log bytes.Buffer
	if err := downloadVia(context.Background(), nt, origin.URL+"/hxoad", filepath.Join(t.TempDir(), "hxoad"), &log); err != nil {
		t.Fatal(err, log.String())
	}
	if direct.Load() != 1 || hits.Load() != 1 || !strings.Contains(log.String(), "改走 HX-PXY "+addr) {
		t.Fatal(direct.Load(), hits.Load(), log.String())
	}
}

// Nothing answers at the switch: the log says so and the direct tries go on.
func TestSwitchFailsSaysWhy(t *testing.T) {
	clearProxyEnv(t)
	shortIdle(t)
	nt := newUpgradeNet(context.Background())
	origin, direct := stallDirect(t, bytes.Repeat([]byte("n"), 2<<20))
	var log bytes.Buffer
	err := downloadVia(context.Background(), nt, origin.URL+"/hxoad", filepath.Join(t.TempDir(), "hxoad"), &log)
	if !errors.Is(err, errStalled) || direct.Load() != 3 || strings.Count(log.String(), "直连卡住, HX-PXY 不通") != 3 || !strings.Contains(log.String(), ", 仍直连") {
		t.Fatal(err, direct.Load(), log.String())
	}
}

// A release still uploading: the asset answers 404 twice, then the body.
// The 404s are waited out and use no try; nothing switches.
func TestNotYetUploadedIsWaitedOut(t *testing.T) {
	clearProxyEnv(t)
	oldW, oldP := notYetWait, notYetPoll
	notYetWait, notYetPoll = 5*time.Second, 20*time.Millisecond
	defer func() { notYetWait, notYetPoll = oldW, oldP }()
	body := bytes.Repeat([]byte("u"), 2<<20)
	var n atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= 4 {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "hxoad", time.Time{}, bytes.NewReader(body))
	}))
	defer origin.Close()
	nt := newUpgradeNet(context.Background())
	var log bytes.Buffer
	dst := filepath.Join(t.TempDir(), "hxoad")
	if err := downloadVia(context.Background(), nt, origin.URL+"/hxoad", dst, &log); err != nil {
		t.Fatal(err, log.String())
	}
	got, _ := os.ReadFile(dst)
	l := log.String()
	if !bytes.Equal(got, body) || n.Load() != 5 || strings.Count(l, "HTTP 404 (发布可能还在上传)") != 4 || strings.Contains(l, "下载中断") {
		t.Fatal(len(got), n.Load(), l)
	}
	// a 404 that never ends gives up after notYetWait with the 404
	notYetWait = 100 * time.Millisecond
	gone := httptest.NewServer(http.NotFoundHandler())
	defer gone.Close()
	err := downloadVia(context.Background(), nt, gone.URL+"/hxoad", filepath.Join(t.TempDir(), "x"), io.Discard)
	if c, ok := notYet(err); !ok || c != 404 {
		t.Fatal(err)
	}
}

// The observed sequence end to end: 404 while uploading, then direct stalls,
// HX-PXY answers: the 404 does not use up the switch.
func TestNotYetThenStallSwitches(t *testing.T) {
	nt, hits, addr := directThenPXY(t)
	shortIdle(t)
	oldP := notYetPoll
	notYetPoll = 20 * time.Millisecond
	defer func() { notYetPoll = oldP }()
	body := bytes.Repeat([]byte("q"), 2<<20)
	var n, direct atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Via-Pxy") == "" {
			direct.Add(1)
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.Write(body[:1])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "hxoad", time.Time{}, bytes.NewReader(body))
	}))
	defer origin.Close()
	var log bytes.Buffer
	dst := filepath.Join(t.TempDir(), "hxoad")
	if err := downloadVia(context.Background(), nt, origin.URL+"/hxoad", dst, &log); err != nil {
		t.Fatal(err, log.String())
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, body) || direct.Load() != 1 || hits.Load() != 1 || !strings.Contains(log.String(), "直连卡住, 改走 HX-PXY "+addr) {
		t.Fatal(len(got), direct.Load(), hits.Load(), log.String())
	}
}
