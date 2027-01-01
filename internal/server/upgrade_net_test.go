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
	if a := hxpxyAddr(); a != "127.0.0.1:17897" {
		t.Fatal(a)
	}
	writeActive(t, "port: 17899\nsocks-port: 17898\nmixed-port: 27897\n")
	if a := hxpxyAddr(); a != "127.0.0.1:27897" {
		t.Fatal(a)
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
	if nt.note() != "直连" {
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
	if !bytes.Equal(got, body) || direct.Load() != 1 || hits.Load() != 1 || !strings.Contains(log.String(), "直连卡住, 改经 HX-PXY http://"+addr) {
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
	if nt.note() != "直连" {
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
	if !bytes.Equal(got, body) || direct.Load() != 1 || hits.Load() != 1 || !strings.Contains(log.String(), "直连出错") || !strings.Contains(log.String(), "改经 HX-PXY http://"+addr) {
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
