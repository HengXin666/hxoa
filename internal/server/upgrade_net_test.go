package server

import (
	"bytes"
	"context"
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
