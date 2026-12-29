package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUpgradeCLIHelpAndBadArgsDoNotUpgrade(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"--help"}, 0},
		{[]string{"-h"}, 0},
		{[]string{"v2.26.1", "--help"}, 0},
		{[]string{"--bogus"}, 2},
		{[]string{"latest"}, 2},
		{[]string{"v1.2.3", "v1.2.4"}, 2},
		{[]string{"v1.2.3", "--also"}, 2},
	} {
		var out bytes.Buffer
		if code := UpgradeCLI(tc.args, &out); code != tc.code || !strings.Contains(out.String(), "用法: hxoad upgrade") {
			t.Errorf("%v: code %d, out %q", tc.args, code, out.String())
		}
	}
}

// A connection that drops halfway is resumed with a Range request.
func TestDownloadResumesAfterDrop(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789abcdef"), 1<<17) // 2 MiB
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Length", "2097152")
			w.Write(body[:len(body)/2])
			return // short body: the client sees the connection end early
		}
		if !strings.HasPrefix(r.Header.Get("Range"), "bytes=") {
			t.Errorf("retry without Range")
		}
		http.ServeContent(w, r, "hxoad", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "hxoad")
	var log bytes.Buffer
	if err := downloadResume(context.Background(), srv.URL, dst, &log); err != nil {
		t.Fatal(err, log.String())
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, body) || hits.Load() != 2 {
		t.Fatalf("got %d bytes in %d requests", len(got), hits.Load())
	}
	if !strings.Contains(log.String(), "100%") {
		t.Errorf("no progress line: %q", log.String())
	}
}

// A server that stops sending fails the attempt after downloadIdle, not hangs.
func TestDownloadIdleTimeout(t *testing.T) {
	old := downloadIdle
	downloadIdle = 200 * time.Millisecond
	defer func() { downloadIdle = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "2097152")
		w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	err := downloadResume(context.Background(), srv.URL, filepath.Join(t.TempDir(), "hxoad"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "没收到数据") {
		t.Fatalf("err = %v", err)
	}
}

// --wait keeps checking until both the binary and SHA256SUMS are on the release.
func TestWaitReleaseUntilAssetsAppear(t *testing.T) {
	old := releasePoll
	releasePoll = 10 * time.Millisecond
	defer func() { releasePoll = old }()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) <= 3 || (r.URL.Path == "/SHA256SUMS" && hits.Load() <= 5) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusPartialContent)
	}))
	defer srv.Close()
	var log bytes.Buffer
	if err := waitRelease(context.Background(), srv.URL+"/", &log); err != nil {
		t.Fatal(err)
	}
	if hits.Load() < 6 || strings.Count(log.String(), "还没发布") != 1 {
		t.Fatalf("hits %d, log %q", hits.Load(), log.String())
	}
}

// SHA256SUMS briefly 404s while CI replaces it with the full list.
func TestFetchTextRetriesWhileSumsReplaced(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "abc  hxoad-linux-amd64\n")
	}))
	defer srv.Close()
	got, err := fetchText(context.Background(), srv.URL+"/SHA256SUMS")
	if err != nil || !strings.Contains(got, "hxoad-linux-amd64") {
		t.Fatalf("%q %v", got, err)
	}
}

// Parallel upgrades print whole lines, each tagged with its machine.
func TestPrefixWriterTagsWholeLines(t *testing.T) {
	var mu sync.Mutex
	var out bytes.Buffer
	w := &prefixWriter{mu: &mu, out: &out, prefix: "[vps] "}
	io.WriteString(w, "已下载 v1")
	io.WriteString(w, ".2.3\n后台切换")
	w.flush()
	if want := "[vps] 已下载 v1.2.3\n[vps] 后台切换\n"; out.String() != want {
		t.Fatalf("%q", out.String())
	}
}

// A remote runs the upgrade with the binary its running hxoad started from.
func TestRemoteUpgradeCommand(t *testing.T) {
	c := remoteUpgrade("hxoa:vps", "v1.2.3", true)
	if c.Args[0] != "hxoa" || !strings.HasSuffix(c.Args[len(c.Args)-1], `upgrade v1.2.3 --wait`) || c.Env[len(c.Env)-1] != "HXOA_PROFILE=vps" {
		t.Fatalf("%v %v", c.Args, c.Env[len(c.Env)-1])
	}
	if c := remoteUpgrade("myvps", "v1.2.3", false); c.Args[0] != "ssh" || c.Args[3] != "myvps" || !strings.Contains(c.Args[4], "/proc/$(pgrep -xo hxoad)/exe") {
		t.Fatalf("%v", c.Args)
	}
}
