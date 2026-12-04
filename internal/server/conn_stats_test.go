package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

func TestParseNet(t *testing.T) {
	r := parseNet("rtt=230;fail=2;why=timeout")
	if r.RTT != 230 || r.Fail != 2 || r.Why != "timeout" {
		t.Fatalf("%+v", r)
	}
	if r := parseNet("rtt=-5;fail=x;junk"); r.RTT != -1 || r.Fail != 0 {
		t.Fatalf("bad input must be ignored: %+v", r)
	}
}

// Requests through the agent API land in the stats of their own token, with
// the client's report on its previous request and the server time header.
func TestConnStatsThroughAPI(t *testing.T) {
	s, _ := remoteServer(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o644)
	ws, err := s.Store.AddWorkspace("W", dir, false, false)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Store.AddToken(ws.ID, "a")
	b, _ := s.Store.AddToken(ws.ID, "b")
	s.Conns = NewConnStats(t.TempDir())
	do := func(secret, path, net string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+secret)
		if net != "" {
			r.Header.Set(proto.NetHeader, net)
		}
		s.AgentHandler().ServeHTTP(w, r)
		return w
	}
	if w := do(a.Secret, "/v1/hello", ""); w.Header().Get(proto.TookHeader) == "" {
		t.Fatal("no took header")
	}
	do(a.Secret, "/v1/read?path=a.txt", "rtt=300")
	do(a.Secret, "/v1/read?path=missing.txt", "rtt=500;fail=1;why=timeout")
	do(b.Secret, "/v1/hello", "")
	rep := s.Conns.Report(s.Store, 24)
	if len(rep) != 2 {
		t.Fatalf("want 2 connections, got %+v", rep)
	}
	var va ConnView
	for _, v := range rep {
		if v.Label == "a" {
			va = v
		}
	}
	if va.N != 3 || va.Err != 0 || va.Fail != 1 || va.NetN != 2 || va.LastFail != "timeout" {
		t.Fatalf("a: %+v", va)
	}
	if va.OKRate != 0.75 { // a missing file is a normal answer; 3 answered out of 3 requests + 1 unanswered
		t.Fatalf("ok rate %v", va.OKRate)
	}
	if len(va.Hours) != 1 || va.Hours[0].Bad != 1 {
		t.Fatalf("hours %+v", va.Hours)
	}
	s.Conns.Flush()
	if again := NewConnStats(filepath.Dir(s.Conns.path)).Report(s.Store, 24); len(again) != 2 {
		t.Fatalf("not persisted: %+v", again)
	}
}
