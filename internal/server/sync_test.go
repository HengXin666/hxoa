package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/wsync"
)

// A client replica syncs with a real hub hxoad through its remote admin API
func TestSyncThroughRemoteAdmin(t *testing.T) {
	s, _ := remoteServer(t)
	vpsDir, pcDir := t.TempDir(), t.TempDir()
	if _, err := s.Store.AddWorkspace("HX-Home", vpsDir, false, false); err != nil {
		t.Fatal(err)
	}
	if err := wsync.SaveSettings(s.Store.DataDir(), wsync.Settings{Node: "vps", On: []string{"HX-Home"}}); err != nil {
		t.Fatal(err)
	}
	secret, _, _ := s.Store.AddAdminToken("pc")
	srv := httptest.NewServer(s.AgentHandler())
	defer srv.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := s.wsync.hubReplica("HX-Home"); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("hub replica never started: ", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	os.WriteFile(filepath.Join(vpsDir, "AGENTS.md"), []byte("vps rules"), 0o644)
	os.WriteFile(filepath.Join(pcDir, "wiki.md"), []byte("pc page"), 0o644)
	time.Sleep(600 * time.Millisecond) // the hub rescans at most every 500ms on a request
	rep, err := wsync.Open(wsync.Config{Root: pcDir, State: t.TempDir(), Node: "pc"})
	if err != nil {
		t.Fatal(err)
	}
	defer rep.Close()
	c := &wsync.Client{Rep: rep, Base: srv.URL, Token: secret, Name: "HX-Home"}
	if _, _, err := c.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(vpsDir, "wiki.md")); string(b) != "pc page" {
		t.Fatalf("vps got %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(pcDir, "AGENTS.md")); string(b) != "vps rules" {
		t.Fatalf("pc got %q", b)
	}

	bad := &wsync.Client{Rep: rep, Base: srv.URL, Token: "hxadm_wrong", Name: "HX-Home"}
	if _, _, err := bad.Cycle(context.Background()); err == nil {
		t.Fatal("wrong admin token synced")
	}
	other := &wsync.Client{Rep: rep, Base: srv.URL, Token: secret, Name: "HX-UI"}
	if _, _, err := other.Cycle(context.Background()); err == nil || !strings.Contains(err.Error(), "没开") {
		t.Fatalf("workspace without sync: %v", err)
	}
	if w, out := adminDo(s, "GET", "/v1/admin/sync", secret, ""); w.Code != 200 || out["sync"] == nil {
		t.Fatalf("status %d %v", w.Code, out)
	}
}
