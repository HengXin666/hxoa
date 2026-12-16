package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

var t0 = time.Date(2026, 12, 5, 22, 0, 0, 0, time.Local)

func findAgent(t *testing.T, a Activity, id string) AgentActivity {
	t.Helper()
	for _, x := range a.Agents {
		if x.ID == id {
			return x
		}
	}
	t.Fatalf("no agent %s in %+v", id, a.Agents)
	return AgentActivity{}
}

func TestActivityStates(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1", Label: "hark", Agent: "w1", WS: "proj"}
	a.op(w, t0, "read", "", "a.go", "")
	for _, c := range []struct {
		after time.Duration
		want  actState
	}{{time.Minute, stateWorking}, {5 * time.Minute, stateIdle}, {40 * time.Minute, stateQuiet}} {
		if got := findAgent(t, a.snapshot(t0.Add(c.after)), "t1:w1").State; got != c.want {
			t.Errorf("after %v: %s, want %s", c.after, got, c.want)
		}
	}
	// a long command keeps it working however long ago it started
	id := a.execStart(w, t0, "sleep 900", "", false)
	x := findAgent(t, a.snapshot(t0.Add(10*time.Minute)), "t1:w1")
	if x.State != stateWorking || x.Current == nil || x.Current.Target != "sleep 900" || !x.Current.Since.Equal(t0) {
		t.Fatalf("running exec: %+v %+v", x.State, x.Current)
	}
	a.execEnd(w.key(), id, t0.Add(15*time.Minute), 15*time.Minute, execOK)
	x = findAgent(t, a.snapshot(t0.Add(16*time.Minute)), "t1:w1")
	if x.Current != nil || x.State != stateWorking {
		t.Fatalf("after exec end: %s %+v", x.State, x.Current)
	}
	if r := x.Recent[0]; r.Op != "exec" || r.Dur == nil || *r.Dur != (15*time.Minute).Milliseconds() || r.OK == nil || !*r.OK {
		t.Fatalf("exec recent: %+v", r)
	}
	// idle past the lane ttl: gone
	if n := len(a.snapshot(t0.Add(16*time.Minute + actLaneTTL + time.Minute)).Agents); n != 0 {
		t.Fatalf("stale entry kept: %d", n)
	}
}

func TestActivityPlanProgress(t *testing.T) {
	var a activity
	w := actWho{Tok: "t1", Label: "hark"}
	plan := func() *ActPlan { return findAgent(t, a.snapshot(t0), "t1:").Plan }
	a.ckpt(w, t0, Ckpt{Phase: "impl", Decision: "x", Step: 2}, nil)
	if plan() != nil {
		t.Fatal("step without a plan made one")
	}
	a.ckpt(w, t0, Ckpt{Phase: "plan", Decision: "a; b; c", Steps: []string{"a", "b", "c"}}, nil)
	a.ckpt(w, t0, Ckpt{Phase: "impl", Decision: "did b", Step: 2}, nil)
	a.ckpt(w, t0, Ckpt{Phase: "impl", Decision: "late a", Step: 1}, nil)
	if p := plan(); p.Done != 2 || !reflect.DeepEqual(p.Steps, []string{"a", "b", "c"}) {
		t.Fatalf("done is the highest step seen: %+v", p)
	}
	a.ckpt(w, t0, Ckpt{Phase: "verify", Decision: "all", Step: 9, Result: "ok"}, nil)
	if p := plan(); p.Done != 3 {
		t.Fatalf("done capped at step count: %+v", p)
	}
	x := findAgent(t, a.snapshot(t0), "t1:")
	if x.Ckpt == nil || x.Ckpt.Phase != "verify" || x.Ckpt.Result != "ok" {
		t.Fatalf("last ckpt: %+v", x.Ckpt)
	}
	a.ckpt(w, t0, Ckpt{Phase: "plan", Decision: "d; e", Steps: []string{"d", "e"}}, nil)
	if p := plan(); p.Done != 0 || len(p.Steps) != 2 {
		t.Fatalf("new plan resets progress: %+v", p)
	}
}

func TestActivityOrderFilesSpark(t *testing.T) {
	var a activity
	busy := actWho{Tok: "t1", Label: "hark", Agent: "w1"}
	old := actWho{Tok: "t1", Label: "hark", Agent: "w2"}
	other := actWho{Tok: "t2", Label: "codex"}
	a.op(old, t0.Add(-10*time.Minute), "read", "", "x", "")
	a.op(other, t0.Add(-5*time.Minute), "read", "", "y", "")
	a.execStart(busy, t0.Add(-20*time.Minute), "sleep 2000", "", true)
	var ids []string
	for _, x := range a.snapshot(t0).Agents {
		ids = append(ids, x.ID)
	}
	if want := []string{"t1:w1", "t1:w2", "t2:"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("order %v, want %v", ids, want)
	}
	// new ops and state changes leave the order alone
	a.op(other, t0.Add(time.Minute), "read", "", "y", "")
	ids = ids[:0]
	for _, x := range a.snapshot(t0.Add(10 * time.Minute)).Agents {
		ids = append(ids, x.ID)
	}
	if want := []string{"t1:w1", "t1:w2", "t2:"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("order after more ops %v, want %v", ids, want)
	}

	for _, f := range []string{"a.go", "b.go", "a.go"} {
		a.op(other, t0, "write", "patch", f, f)
	}
	x := findAgent(t, a.snapshot(t0), "t2:")
	if !reflect.DeepEqual(x.Files, []string{"a.go", "b.go"}) || x.Writes != 3 || x.Ops != 5 {
		t.Fatalf("files %v writes %d ops %d", x.Files, x.Writes, x.Ops)
	}
	if len(x.Spark) != actSparkMins || x.Spark[actSparkMins-1] != 3 || x.Spark[actSparkMins-6] != 1 {
		t.Fatalf("spark %v", x.Spark)
	}
	if b := findAgent(t, a.snapshot(t0), "t1:w1"); b.Recent[0].Act != "bg" || b.Current == nil {
		t.Fatalf("bg exec: %+v", b)
	}
}

func TestActivityReplay(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ev := func(ago time.Duration, e Event) Event {
		e.TS, e.Tok, e.Label, e.WS = now.Add(-ago), "t1", "hark", "proj"
		return e
	}
	evs := []Event{
		ev(3*time.Minute, Event{Agent: "w1", Op: "write", Act: "write", Path: "a.go", Repo: &RepoRef{Area: "apps", Name: "R"}}),
		ev(2*time.Minute, Event{Agent: "w1", Op: "ckpt", Ckpt: &Ckpt{Phase: "plan", Decision: "a; b", Steps: []string{"a", "b"}}}),
		ev(time.Minute, Event{Agent: "w1", Op: "ckpt", Ckpt: &Ckpt{Phase: "impl", Decision: "a done", Step: 1}}),
		// one exec that read two tracked files is two events but one op
		ev(50*time.Second, Event{Agent: "w2", Op: "exec", Path: "AGENTS.md", Cmd: "cat AGENTS.md x/AGENTS.md"}),
		ev(50*time.Second, Event{Agent: "w2", Op: "exec", Path: "x/AGENTS.md", Cmd: "cat AGENTS.md x/AGENTS.md"}),
	}
	var sb strings.Builder
	for _, e := range evs {
		b, _ := json.Marshal(e)
		sb.Write(append(b, '\n'))
	}
	os.WriteFile(filepath.Join(dir, now.Format("2006-01-02")+".jsonl"), []byte(sb.String()), 0o600)

	var a activity
	a.replay(dir, nil, now)
	snap := a.snapshot(now)
	w1 := findAgent(t, snap, "t1:w1")
	if w1.Plan == nil || w1.Plan.Done != 1 || w1.Writes != 1 || !reflect.DeepEqual(w1.Files, []string{"a.go"}) ||
		!reflect.DeepEqual(w1.Repos, []string{"apps/R"}) || w1.Ckpt.Decision != "a done" || w1.Ops != 3 {
		t.Fatalf("w1 after replay: %+v", w1)
	}
	if w2 := findAgent(t, snap, "t1:w2"); w2.Ops != 1 || w2.Recent[0].Op != "exec" {
		t.Fatalf("w2 after replay: %+v", w2)
	}
}

func TestAgentHeader(t *testing.T) {
	for h, want := range map[string]string{"w1": "w1", "": "", "bad name": "", "-x": "", strings.Repeat("a", 40): ""} {
		r := httptest.NewRequest("GET", "/v1/hello", nil)
		if h != "" {
			r.Header.Set(proto.AgentHeader, h)
		}
		if got := agentOf(r); got != want {
			t.Errorf("header %q: got %q want %q", h, got, want)
		}
	}
}

// Requests through the agent API show up on /v1/admin/activity, split by
// X-Hxoa-Agent, with the plan, writes and a running background command.
func TestActivityEndpoint(t *testing.T) {
	s, root := remoteServer(t)
	ws, _ := s.Store.AddWorkspace("proj", root, false, true)
	tok, _ := s.Store.AddToken(ws.ID, "hark")
	adm, _, _ := s.Store.AddAdminToken("ops")
	do := func(agent, method, path, body string) map[string]any {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok.Secret)
		if agent != "" {
			r.Header.Set(proto.AgentHeader, agent)
		}
		w := httptest.NewRecorder()
		s.AgentHandler().ServeHTTP(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return out
	}
	do("w1", "POST", "/v1/write", `{"path":"a.txt","content":"x\n","if_match":"new"}`)
	do("w1", "POST", "/v1/ckpt", `{"phase":"plan","decision":"写; 测","steps":["写","测"]}`)
	do("w1", "POST", "/v1/ckpt", `{"phase":"impl","decision":"写完","step":1}`)
	job := do("w2", "POST", "/v1/exec", `{"cmd":"sleep 1","bg":true}`)["job"].(string)
	do("bad name", "GET", "/v1/hello", "")

	get := func() Activity {
		w, _ := adminDo(s, "GET", "/v1/admin/activity", adm, "")
		if w.Code != 200 {
			t.Fatalf("activity: %d %s", w.Code, w.Body)
		}
		var a Activity
		json.Unmarshal(w.Body.Bytes(), &a)
		return a
	}
	a := get()
	w1 := findAgent(t, a, tok.ID+":w1")
	if w1.Label != "hark" || w1.WS != "proj" || w1.Writes != 1 || w1.Plan == nil || w1.Plan.Done != 1 || len(w1.Files) != 1 || w1.Files[0] != "a.txt" {
		t.Fatalf("w1: %+v", w1)
	}
	w2 := findAgent(t, a, tok.ID+":w2")
	if w2.Current == nil || w2.Current.Target != "sleep 1" || w2.State != stateWorking {
		t.Fatalf("w2 while running: %+v", w2)
	}
	if bare := findAgent(t, a, tok.ID+":"); bare.Agent != "" || bare.Recent[0].Op != "connect" {
		t.Fatalf("invalid header goes to the bare token: %+v", bare)
	}
	jobStatus(tok.ID, job, 10, false)
	w2 = findAgent(t, get(), tok.ID+":w2")
	if w2.Current != nil || w2.Recent[0].Dur == nil || *w2.Recent[0].Dur < 900 {
		t.Fatalf("w2 after the job: %+v", w2)
	}
}

// Idle lanes go after the lane ttl, finished execs leave recent 30m after they end, a
// running exec stays until its job must be gone (past the exec time limit).
func TestActivityReclaim(t *testing.T) {
	var a activity
	idle := actWho{Tok: "t1", Agent: "idle"}
	ran := actWho{Tok: "t1", Agent: "ran"}
	long := actWho{Tok: "t1", Agent: "long"}
	a.op(idle, t0, "read", "", "a.go", "")
	// the other lanes start late enough that idle reaches the ttl while they are fresh
	t1 := t0.Add(actLaneTTL - 2*time.Hour)
	id := a.execStart(ran, t1, "make", "", false)
	a.execEnd(ran.key(), id, t1.Add(time.Minute), time.Minute, execOK)
	a.op(ran, t1.Add(90*time.Minute), "read", "", "b.go", "")
	a.execStart(long, t1.Add(100*time.Minute), "sleep 1700", "", true)

	ids := func(s Activity) (out []string) {
		for _, x := range s.Agents {
			out = append(out, x.Agent)
		}
		sort.Strings(out)
		return out
	}
	s := a.snapshot(t1.Add(119 * time.Minute))
	if got := ids(s); !reflect.DeepEqual(got, []string{"idle", "long", "ran"}) {
		t.Fatalf("before the lane ttl: %v", got)
	}
	r := findAgent(t, s, "t1:ran").Recent
	if len(r) != 1 || r[0].Op != "read" {
		t.Fatalf("finished exec kept past 30m: %+v", r)
	}
	if l := findAgent(t, s, "t1:long"); l.Current == nil || len(l.Recent) != 1 {
		t.Fatalf("running exec dropped: %+v", l)
	}
	if got := ids(a.snapshot(t1.Add(150 * time.Minute))); !reflect.DeepEqual(got, []string{"long", "ran"}) {
		t.Fatalf("after the lane ttl: %v", got)
	}
	// its job hit the 30m limit over 30m ago, so it is gone; the lane then idles out
	for range 2 {
		s = a.snapshot(t1.Add(3 * time.Hour))
		if l := findAgent(t, s, "t1:long"); l.Current != nil || len(l.Recent) != 0 || len(s.Agents) != 2 {
			t.Fatalf("exec past its time limit kept: %+v", s.Agents)
		}
	}
	if got := ids(a.snapshot(t1.Add(100*time.Minute + actLaneTTL + time.Hour))); len(got) != 0 {
		t.Fatalf("all idle: %v", got)
	}
}
