package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	retryDelays = []time.Duration{0, 0, 0, 0}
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

func conflictAfter(t *testing.T, fails int32, status int) (*httptest.Server, *int32) {
	t.Helper()
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) <= fails {
			w.WriteHeader(status)
			return
		}
		w.Header().Set(proto.TookHeader, "1")
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"version mismatch","code":"` + proto.CodeConflict + `","current":"v2"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestRetryWindowOutlastsConnectorReconnect(t *testing.T) {
	var total time.Duration
	for _, d := range defaultRetryDelays {
		total += d
	}
	if total < 30*time.Second || total > 35*time.Second {
		t.Fatalf("retry window = %v, want 30s to 35s", total)
	}
}

func TestGuardedWriteRetriesEdge502(t *testing.T) {
	srv, n := flaky(t, 1, 502)
	c := testCfg(t, srv.URL)
	if err := call(c, "POST", "/v1/write", nil, &proto.WriteReq{Path: "a", Content: "x", IfMatch: "v1"}, nil); err != nil {
		t.Fatalf("guarded write after one edge 502: %v", err)
	}
	if *n != 2 {
		t.Fatalf("attempts = %d, want 2", *n)
	}
}

func TestBlindWriteNotRetried(t *testing.T) {
	srv, n := flaky(t, 1, 502)
	c := testCfg(t, srv.URL)
	if err := call(c, "POST", "/v1/write", nil, &proto.WriteReq{Path: "a", Content: "x", IfMatch: "*"}, nil); err == nil {
		t.Fatal("blind write should surface the edge 502")
	}
	if *n != 1 {
		t.Fatalf("attempts = %d, want 1", *n)
	}
}

func TestExecRetriedOnlyWhenTunnelDown(t *testing.T) {
	srv, n := flaky(t, 1, 530)
	c := testCfg(t, srv.URL)
	if err := call(c, "POST", "/v1/exec", nil, &proto.ExecReq{}, nil); err != nil {
		t.Fatalf("exec after a 530: %v", err)
	}
	srv2, n2 := flaky(t, 1, 502)
	c = testCfg(t, srv2.URL)
	if err := call(c, "POST", "/v1/exec", nil, &proto.ExecReq{}, nil); err == nil {
		t.Fatal("exec should surface an edge 502, it may have run")
	}
	if *n != 2 || *n2 != 1 {
		t.Fatalf("attempts = %d and %d, want 2 and 1", *n, *n2)
	}
}

func TestRetriedWriteConflictSaysItMayHaveLanded(t *testing.T) {
	srv, _ := conflictAfter(t, 1, 502)
	c := testCfg(t, srv.URL)
	err := call(c, "POST", "/v1/write", nil, &proto.WriteReq{Path: "a", Content: "x", IfMatch: "v1"}, nil)
	if err == nil || !strings.Contains(err.Error(), "可能已生效") {
		t.Fatalf("err = %v, want a note that the lost attempt may have landed", err)
	}
}
