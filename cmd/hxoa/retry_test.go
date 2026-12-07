package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

func flaky(t *testing.T, fails int32, status int) (*httptest.Server, *int32) {
	t.Helper()
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) <= fails {
			w.WriteHeader(status)
			w.Write([]byte("error code: 502"))
			return
		}
		w.Header().Set(proto.TookHeader, "1")
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func testCfg(t *testing.T, base string) *config {
	t.Setenv("HOME", t.TempDir())
	os.MkdirAll(filepath.Dir(mainCfgPath()), 0o700)
	retryDelays = []time.Duration{0, 0, 0}
	return &config{Base: base, Token: "x"}
}

func TestReadRetriesEdge502(t *testing.T) {
	srv, n := flaky(t, 2, 502)
	c := testCfg(t, srv.URL)
	if err := call(c, "GET", "/v1/read", nil, nil, nil); err != nil {
		t.Fatalf("read after two edge 502s: %v", err)
	}
	if *n != 3 {
		t.Fatalf("attempts = %d, want 3", *n)
	}
}

func TestWriteNotRetried(t *testing.T) {
	srv, n := flaky(t, 1, 502)
	c := testCfg(t, srv.URL)
	if err := call(c, "POST", "/v1/write", nil, map[string]string{"a": "b"}, nil); err == nil {
		t.Fatal("write should surface the edge 502")
	}
	if *n != 1 {
		t.Fatalf("attempts = %d, want 1", *n)
	}
}

func TestReadGivesUpAfterRetries(t *testing.T) {
	srv, n := flaky(t, 100, 530)
	c := testCfg(t, srv.URL)
	if err := call(c, "GET", "/v1/ls", nil, nil, nil); err == nil {
		t.Fatal("want error after all retries fail")
	}
	if *n != int32(len(retryDelays)+1) {
		t.Fatalf("attempts = %d, want %d", *n, len(retryDelays)+1)
	}
}
