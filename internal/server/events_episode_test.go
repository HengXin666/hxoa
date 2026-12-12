package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEpisodes(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	ok, bad := 0, 1
	entry := Event{Op: "read", Real: "/h/.agents/pstack/skills/poteto-mode/SKILL.md", Class: &Class{Kind: "skill", Skill: "poteto-mode", Role: "skill_md"}}
	read := func(m int) Event { return Event{TS: at(m), Op: "read", Path: "a.go", Real: "/r/a.go"} }
	evs := []Event{
		{TS: at(0), Op: "connect", Via: "hello"},
		{TS: at(0), Op: "connect", Via: "login"}, // before any write: same task
		entry,
		{TS: at(1), Op: "read", Real: "/h/.agents/pstack/skills/poteto-mode/playbooks/feature.md", Class: &Class{Kind: "skill", Skill: "poteto-mode", Role: "reference"}},
		{TS: at(2), Op: "write", Path: "a.go", Real: "/r/a.go", Repo: &RepoRef{Name: "r"}},
		{TS: at(3), Op: "run", Act: "verify", Cmd: "go test ./...", Code: &ok},
		{TS: at(4), Op: "commit", Cmd: `git add -A && git commit -qm "feat(r): 加 a" && git push`, Code: &ok, SHA: "0123456789abcdef"},
		{TS: at(4), Op: "run", Act: "ship", Cmd: "git push", Code: &ok},
		// a write after the commit starts the next task
		{TS: at(5), Op: "write", Path: "a.go", Real: "/r/a.go", Repo: &RepoRef{Name: "r"}},
		read(6), read(6), read(7),
		{TS: at(7), Op: "conflict", Act: "patch", Path: "a.go"},
		{TS: at(8), Op: "run", Act: "verify", Cmd: "go test ./...", Code: &bad},
		{TS: at(8), Op: "ckpt", Ckpt: &Ckpt{Phase: "design", Decision: "修 a 的边界"}},
		// idle gap: a third, read-only task
		{TS: at(30), Op: "read", WS: "R", Path: "AGENTS.md", Real: "/r/AGENTS.md"},
	}
	entry.TS = at(1)
	evs[2] = entry
	ss := Sessionize(evs, SessionGap)
	if len(ss) != 1 {
		t.Fatalf("sessions %d", len(ss))
	}
	eps := ss[0].Episodes
	var got []string
	for _, e := range eps {
		var kinds []string
		for _, p := range e.Problems {
			kinds = append(kinds, p.Kind)
		}
		got = append(got, e.Title+"|"+e.Outcome+"|"+strings.Join(kinds, ","))
	}
	want := []string{"feat(r): 加 a|shipped|", "修 a 的边界|unverified|reread,conflict,fail", "浏览 R|read_only|"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("episodes:\n got %q\nwant %q", got, want)
	}
	if eps[0].From != 0 || eps[0].To != 8 || eps[2].From != 15 || eps[0].Playbook != "feature" || eps[0].Commits[0] != "0123456" {
		t.Fatalf("ranges %+v", eps)
	}

	// writing before any pstack step is flagged on the task where it happened
	flagged := Sessionize([]Event{{TS: at(0), Op: "read", WS: "R", Path: "x", Real: "/r/x"}, {TS: at(20), Op: "write", Real: "/r/x"}}, SessionGap)
	if e := flagged[0].Episodes; len(e) != 2 || len(e[0].Problems) != 0 || e[1].Problems[0].Kind != "build_before_entry" {
		t.Fatalf("flagged %+v", e)
	}

	// the same check run again and again
	var loop []Event
	for i := 0; i < 3; i++ {
		loop = append(loop, Event{TS: at(i), Op: "run", Act: "verify", Cmd: "npm run build", Code: &ok})
	}
	if p := Sessionize(loop, SessionGap)[0].Episodes[0].Problems; len(p) != 1 || p[0].Kind != "loop" {
		t.Fatalf("loop %+v", p)
	}
}

func TestBaseline(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: store, Events: NewEventLog(t.TempDir(), store)}
	old := time.Now().Add(-time.Hour)
	s.Events.Add(func() []Event { return []Event{{TS: old, Tok: "a", Op: "read"}} })
	mux := http.NewServeMux()
	s.observeRoutes(mux)
	s.observeRoute(mux)
	do := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	sessions := func(q string) int {
		_, out := do("GET", "/api/observe"+q, "")
		return len(out["sessions"].([]any))
	}
	if sessions("") != 1 {
		t.Fatal("old session not shown before clearing")
	}
	if c, _ := do("POST", "/api/observe/baseline", `{"action":"clear"}`); c != 200 || sessions("") != 0 {
		t.Fatalf("clear: %d, %d sessions", c, sessions(""))
	}
	if sessions("?all=1") != 1 {
		t.Fatal("cleared events are gone from the store")
	}
	do("POST", "/api/observe/baseline", `{"action":"lock"}`)
	for _, a := range []string{"clear", "show"} {
		if c, _ := do("POST", "/api/observe/baseline", `{"action":"`+a+`"}`); c != 409 {
			t.Fatalf("%s while locked: %d", a, c)
		}
	}
	store.mu.Lock()
	store.saveLocked()
	store.mu.Unlock()
	again, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b := again.Baseline(); b.Cutoff == nil || !b.Locked {
		t.Fatalf("not persisted: %+v", b)
	}
	do("POST", "/api/observe/baseline", `{"action":"unlock"}`)
	if c, _ := do("POST", "/api/observe/baseline", `{"action":"show"}`); c != 200 || sessions("") != 1 {
		t.Fatal("show did not bring history back")
	}
}
