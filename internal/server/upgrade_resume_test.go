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
