package wsync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// hubServer serves a hub replica the way hxoad does under /v1/admin/sync/
func hubServer(t *testing.T, hub *Replica, down *atomic.Bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/admin/sync/{name}/push", func(w http.ResponseWriter, r *http.Request) {
		var req PushReq
		json.NewDecoder(r.Body).Decode(&req)
		json.NewEncoder(w).Encode(HubPush(hub, req))
	})
	mux.HandleFunc("GET /v1/admin/sync/{name}/pull", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		json.NewEncoder(w).Encode(HubPull(hub, q.Get("after"), q.Get("origin"), q.Get("branch"), q.Get("max")))
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "no", 401)
			return
		}
		if down != nil && down.Load() {
			hj, _ := w.(http.Hijacker)
			c, _, _ := hj.Hijack()
			c.Close()
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func cycle(t *testing.T, c *Client) {
	t.Helper()
	if _, _, err := c.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTwoDirectoriesConvergeOverHTTP(t *testing.T) {
	hub, pc := open(t, "vps", true), open(t, "pc", false)
	var down atomic.Bool
	srv := hubServer(t, hub, &down)
	c := &Client{Rep: pc, Base: srv.URL, Token: "secret", Name: "HX-AIOA"}

	write(t, hub, "README.md", "from vps", time.Time{})
	write(t, pc, "notes/todo.md", "from pc", time.Time{})
	if _, err := hub.Scan(); err != nil {
		t.Fatal(err)
	}
	cycle(t, c)
	for _, r := range []*Replica{hub, pc} {
		a, _ := read(t, r, "README.md")
		b, _ := read(t, r, "notes/todo.md")
		if a != "from vps" || b != "from pc" {
			t.Fatalf("%s: %q %q", r.cfg.Node, a, b)
		}
	}
	if st := pc.Status(); st.Pending != 0 || st.Files != 2 {
		t.Fatalf("status after a round: %+v", st)
	}

	// pc edits, vps renames, both go across in one round
	write(t, pc, "notes/todo.md", "edited on pc", time.Now().Add(time.Second))
	os.MkdirAll(filepath.Join(hub.cfg.Root, "docs"), 0o755)
	os.Rename(filepath.Join(hub.cfg.Root, "README.md"), filepath.Join(hub.cfg.Root, "docs/README.md"))
	hub.Scan()
	cycle(t, c)
	if s, _ := read(t, hub, "notes/todo.md"); s != "edited on pc" {
		t.Fatalf("hub has %q", s)
	}
	if _, ok := read(t, pc, "README.md"); ok {
		t.Fatal("rename source still on pc")
	}
	if s, _ := read(t, pc, "docs/README.md"); s != "from vps" {
		t.Fatalf("rename target on pc: %q", s)
	}

	// the link drops: local changes queue up and go out once it is back
	down.Store(true)
	write(t, pc, "offline.txt", "made offline", time.Time{})
	if _, _, err := c.Cycle(context.Background()); err == nil {
		t.Fatal("cycle over a dead link reported success")
	}
	if st := pc.Status(); st.Pending != 1 {
		t.Fatalf("pending while offline: %+v", st)
	}
	cfg := pc.cfg
	pc.Close()
	pc2 := reopen(t, cfg)
	c.Rep = pc2
	down.Store(false)
	cycle(t, c)
	if s, _ := read(t, hub, "offline.txt"); s != "made offline" {
		t.Fatalf("queued op not delivered after restart: %q", s)
	}
	if st := pc2.Status(); st.Pending != 0 {
		t.Fatalf("pending after resume: %+v", st)
	}
	// nothing loops: another round moves nothing either way
	if pushed, pulled, err := c.Cycle(context.Background()); err != nil || pushed != 0 || pulled != 0 {
		t.Fatalf("idle round moved %d/%d (%v)", pushed, pulled, err)
	}
}

func TestClockOffsetPutsClientOpsOnHubTime(t *testing.T) {
	skew := 10 * time.Minute
	hub := open(t, "vps", true)
	pc := reopen(t, Config{Root: t.TempDir(), State: t.TempDir(), Node: "pc", Now: func() time.Time { return time.Now().Add(-skew) }})
	srv := hubServer(t, hub, nil)
	c := &Client{Rep: pc, Base: srv.URL, Token: "secret", Name: "w"}
	cycle(t, c) // learns the offset
	if off := time.Duration(pc.Status().OffsetMS) * time.Millisecond; off < skew-time.Second || off > skew+time.Second {
		t.Fatalf("offset %v, want about %v", off, skew)
	}
	// the hub edits first, the slow-clocked pc edits after: pc must win
	write(t, hub, "f.txt", "hub first", time.Now().Add(-time.Second))
	hub.Scan()
	write(t, pc, "f.txt", "pc second", time.Now().Add(-skew))
	cycle(t, c)
	if s, _ := read(t, hub, "f.txt"); s != "pc second" {
		t.Fatalf("hub has %q; the later edit lost because of the skewed clock", s)
	}
}

func TestDifferentBranchesPauseSync(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	hub, pc := open(t, "vps", true), open(t, "pc", false)
	for _, r := range []*Replica{hub, pc} {
		if out, err := exec.Command("git", "-C", r.cfg.Root, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
			t.Skip("git init: " + string(out))
		}
	}
	exec.Command("git", "-C", pc.cfg.Root, "symbolic-ref", "HEAD", "refs/heads/feat/x").Run()
	write(t, pc, "a.txt", "a", time.Time{})
	c := &Client{Rep: pc, Base: hubServer(t, hub, nil).URL, Token: "secret", Name: "w"}
	_, _, err := c.Cycle(context.Background())
	if err == nil || !strings.Contains(err.Error(), "分支不同") {
		t.Fatalf("got %v", err)
	}
	if _, ok := read(t, hub, "a.txt"); ok {
		t.Fatal("file crossed between different branches")
	}
	exec.Command("git", "-C", pc.cfg.Root, "symbolic-ref", "HEAD", "refs/heads/main").Run()
	cycle(t, c)
	if _, ok := read(t, hub, "a.txt"); !ok {
		t.Fatal("sync did not resume once the branches matched")
	}
}
