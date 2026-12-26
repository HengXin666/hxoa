package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Tests run git in temp repos; a GIT_DIR left by a git hook or rebase --exec
// would point them at the real repository.
func TestMain(m *testing.M) {
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX"} {
		os.Unsetenv(k)
	}
	os.Exit(m.Run())
}

func TestPstackResolve(t *testing.T) {
	cases := []struct {
		tok, ws PstackLevel
		home    bool
		want    PstackLevel
	}{
		{"", "", false, PstackOff},
		{"", "", true, PstackEnforce},
		{"", PstackHint, true, PstackHint},
		{PstackOff, "", true, PstackOff},
		{PstackEnforce, PstackOff, false, PstackEnforce},
	}
	for _, c := range cases {
		if got := resolvePstack(c.tok, c.ws, c.home); got != c.want {
			t.Errorf("resolve(%q, %q, %v) = %q, want %q", c.tok, c.ws, c.home, got, c.want)
		}
	}
	if _, err := parsePstack("strict"); err == nil {
		t.Fatal("bad level accepted")
	}
}

// pstackWS is a git workspace linked to a home library; withPstack puts
// .agents/pstack in the library.
func pstackWS(t *testing.T, withPstack bool) (*Server, *Workspace, *Token) {
	t.Helper()
	s, root := remoteServer(t)
	hp, pp := filepath.Join(root, "home"), filepath.Join(root, "proj")
	os.MkdirAll(hp, 0o755)
	os.MkdirAll(pp, 0o755)
	if withPstack {
		os.MkdirAll(filepath.Join(hp, ".agents", "pstack"), 0o755)
	}
	gitInit(t, pp)
	home, _ := s.Store.AddWorkspaceKind("home", hp, false, true, true)
	w, _ := s.Store.AddWorkspace("proj", pp, false, true)
	if _, err := s.Store.UpdateWorkspace(w.ID, nil, nil, nil, &home.ID); err != nil {
		t.Fatal(err)
	}
	tok, _ := s.Store.AddToken(w.ID, "hark")
	return s, s.Store.Workspace(w.ID), tok
}

func TestPstackLevelFromHome(t *testing.T) {
	s, ws, tok := pstackWS(t, true)
	if got := s.pstackLevel(ws, tok); got != PstackEnforce {
		t.Fatalf("home with pstack: %q", got)
	}
	s2, ws2, tok2 := pstackWS(t, false)
	if got := s2.pstackLevel(ws2, tok2); got != PstackOff {
		t.Fatalf("home without pstack: %q", got)
	}
	hint := PstackHint
	ws3, _ := s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Pstack: &hint})
	if got := s.pstackLevel(ws3, tok); got != PstackHint {
		t.Fatalf("workspace default: %q", got)
	}
	s.Store.SetTokenPstack(tok.ID, PstackOff)
	t2, w2 := s.Store.TokenByID(tok.ID)
	if got := s.pstackLevel(w2, t2); got != PstackOff {
		t.Fatalf("connection override: %q", got)
	}
}

func agentCall(t *testing.T, s *Server, tok *Token, path, body string) (int, string, []string) {
	t.Helper()
	return agentCallAs(t, s, tok, proto.ClientVersion, path, body)
}

// agentCallAs sends the request as the given client version; "" is a client before 2.18.0.
func agentCallAs(t *testing.T, s *Server, tok *Token, client, path, body string) (int, string, []string) {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.9:1234"
	r.Header.Set("Authorization", "Bearer "+tok.Secret)
	if client != "" {
		r.Header.Set(proto.ClientHeader, client)
	}
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	var notes []string
	if h := w.Header().Get("X-Hxoa-Notice"); h != "" {
		raw, _ := base64.StdEncoding.DecodeString(h)
		json.Unmarshal(raw, &notes)
	}
	return w.Code, w.Body.String(), notes
}

func execBody(cmd string) string {
	b, _ := json.Marshal(map[string]string{"cmd": cmd})
	return string(b)
}

func TestPstackEnforce(t *testing.T) {
	s, _, tok := pstackWS(t, true)
	write := `{"path":"a.txt","content":"x","if_match":"new"}`
	if code, body, _ := agentCall(t, s, tok, "/v1/write", write); code != 403 || !strings.Contains(body, "hxoa ckpt mode") {
		t.Fatalf("write before mode: %d %s", code, body)
	}
	if code, body, _ := agentCall(t, s, tok, "/v1/exec", execBody("echo x > b.txt")); code != 403 {
		t.Fatalf("shell write before mode: %d %s", code, body)
	}
	if code, body, _ := agentCall(t, s, tok, "/v1/exec", execBody("git status && cat AGENTS.md 2>/dev/null")); code != 200 {
		t.Fatalf("read-only exec refused: %d %s", code, body)
	}
	agentCall(t, s, tok, "/v1/ckpt", `{"phase":"design","decision":"想想"}`)
	if code, _, _ := agentCall(t, s, tok, "/v1/write", write); code != 403 {
		t.Fatal("a non-mode checkpoint unlocked writes")
	}
	for i := 0; i < 2; i++ {
		if code, body, _ := agentCall(t, s, tok, "/v1/ckpt", `{"phase":"mode","decision":"feature"}`); code != 200 {
			t.Fatalf("ckpt: %d %s", code, body)
		}
	}
	old := `{"path":"old.txt","content":"x","if_match":"new"}`
	if code, body, _ := agentCallAs(t, s, tok, "2.17.1", "/v1/write", old); code != 200 {
		t.Fatalf("a client before plan must only be warned: %d %s", code, body)
	}
	if code, body, _ := agentCall(t, s, tok, "/v1/write", write); code != 403 || !strings.Contains(body, "hxoa plan") {
		t.Fatalf("write after mode, before a plan: %d %s", code, body)
	}
	vague := `{"phase":"plan","decision":"计划 1 项","plan":{"issue":"#1","arch":"one file","items":[{"id":"a","title":"fix","how":"write it","files":["a.txt"],"check":"cat a.txt"}]}}`
	if code, body, _ := agentCall(t, s, tok, "/v1/ckpt", vague); code != 400 || !strings.Contains(body, "好:") {
		t.Fatalf("vague title under enforce: %d %s", code, body)
	}
	if code, body, _ := agentCallAs(t, s, tok, "", "/v1/ckpt", vague); code != 200 || !strings.Contains(body, "warn") {
		t.Fatalf("a client before 2.18 must only be warned about titles: %d %s", code, body)
	}
	plan := `{"phase":"plan","decision":"计划 1 项","plan":{"issue":"#1","arch":"one file","items":[{"id":"a","title":"写出 a 文件","how":"write it","files":["a.txt"],"check":"cat a.txt"}]}}`
	if code, body, _ := agentCall(t, s, tok, "/v1/ckpt", plan); code != 200 {
		t.Fatalf("plan: %d %s", code, body)
	}
	if code, body, _ := agentCall(t, s, tok, "/v1/write", write); code != 403 || !strings.Contains(body, "hxoa step") {
		t.Fatalf("write with no item started: %d %s", code, body)
	}
	if code, body, _ := agentCall(t, s, tok, "/v1/ckpt", `{"phase":"step","decision":"start","item":"zz","status":"start"}`); code != 400 {
		t.Fatalf("unknown item accepted: %d %s", code, body)
	}
	agentCall(t, s, tok, "/v1/ckpt", `{"phase":"step","decision":"start","item":"a","status":"start"}`)
	if code, body, _ := agentCall(t, s, tok, "/v1/write", write); code != 200 {
		t.Fatalf("write in an item: %d %s", code, body)
	}
	agentCall(t, s, tok, "/v1/ckpt", `{"phase":"input","decision":"也要支持 b"}`)
	if code, body, _ := agentCall(t, s, tok, "/v1/write", write); code != 403 || !strings.Contains(body, "也要支持 b") {
		t.Fatalf("write with an unrevised input: %d %s", code, body)
	}
	if code, body, _ := agentCall(t, s, tok, "/v1/ckpt", `{"phase":"plan","decision":"不变","nochange":true,"input":"也要支持 b","reason":"a 已覆盖"}`); code != 200 {
		t.Fatalf("nochange: %d %s", code, body)
	}
	for _, cmd := range []string{"git push origin main", "git push -u origin HEAD:refs/heads/main", "git push", "cd . && git push --force origin +x:master", "git checkout -q main && git push", "git switch main; git push origin HEAD"} {
		if code, body, _ := agentCall(t, s, tok, "/v1/exec", execBody(cmd)); code != 403 || !strings.Contains(body, "gh pr create") {
			t.Fatalf("%s: %d %s", cmd, code, body)
		}
	}
	for _, cmd := range []string{"true || git push origin feat/x", "true || (git -c a=b checkout -q -b feat/y && git push -u origin HEAD)"} {
		if code, body, _ := agentCall(t, s, tok, "/v1/exec", execBody(cmd)); code != 200 {
			t.Fatalf("%s: feature push refused: %d %s", cmd, code, body)
		}
	}
}

func TestPstackHint(t *testing.T) {
	s, ws, tok := pstackWS(t, true)
	hint := PstackHint
	s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Pstack: &hint})
	code, _, notes := agentCall(t, s, tok, "/v1/write", `{"path":"a.txt","content":"x","if_match":"new"}`)
	if code != 200 || len(notes) != 1 || !strings.Contains(notes[0], "pstack 提示") {
		t.Fatalf("hint: %d %q", code, notes)
	}
	if _, _, notes := agentCall(t, s, tok, "/v1/exec", execBody("echo y > a.txt")); len(notes) != 0 {
		t.Fatalf("hint repeated in one task: %q", notes)
	}
}

func TestPstackOff(t *testing.T) {
	s, _, tok := pstackWS(t, false)
	if code, body, _ := agentCall(t, s, tok, "/v1/write", `{"path":"a.txt","content":"x","if_match":"new"}`); code != 200 {
		t.Fatalf("off: %d %s", code, body)
	}
	if code, _, _ := agentCall(t, s, tok, "/v1/exec", execBody("true || git push origin main")); code != 200 {
		t.Fatal("off refused a push")
	}
}

func TestPstackTaskCuts(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	var p pstackTasks
	p.record("k", taskStep{at: t0, mode: true})
	p.record("k", taskStep{at: t0.Add(time.Minute), write: true})
	if !p.get("k", taskStep{at: t0.Add(2 * time.Minute), write: true}).mode {
		t.Fatal("mode lost inside a task")
	}
	if p.get("k", taskStep{at: t0.Add(2 * time.Minute), start: true}).mode {
		t.Fatal("entry read after a write kept the mode")
	}
	if !p.get("k", taskStep{at: t0.Add(EpisodeGap + 2*time.Minute), write: true}).mode {
		t.Fatal("waiting on CI lost the mode")
	}
	if p.get("k", taskStep{at: t0.Add(taskGap + 2*time.Minute), write: true}).mode {
		t.Fatal("idle gap kept the mode")
	}
}

func TestPstackModePerSessionAndRestart(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	a, b := taskKey("t1", &reqCtx{sess: "s1"}), taskKey("t1", &reqCtx{sess: "s2"})
	p := pstackTasks{store: st}
	p.record(a, taskStep{at: t0, mode: true})
	if p.get(b, taskStep{at: t0, write: true}).mode {
		t.Fatal("a parallel session shares the mode")
	}
	st.mu.Lock()
	st.saveLocked()
	st.mu.Unlock()
	st2, err := OpenStore(filepath.Dir(st.path))
	if err != nil {
		t.Fatal(err)
	}
	q := pstackTasks{store: st2}
	if !q.get(a, taskStep{at: t0.Add(time.Minute), write: true}).mode {
		t.Fatal("restart lost the mode")
	}
}

func gateFor(t *testing.T, dir, cmd, stdin string) string {
	t.Helper()
	return gateRun(dir, cmd, stdin, rulePRIssue)
}

func gateRun(dir, cmd, stdin string, rule func(*gateCtx) string) string {
	x := newGateCtx(&reqCtx{root: dir}, gateReq{op: "exec", cmd: cmd, stdin: stdin}, time.Now())
	x.task.mode = true
	return rule(x)
}

func TestPstackPRIssue(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "pr.md"), []byte("## Why\nCloses #6\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "bare.md"), []byte("## Why\n没有\n"), 0o644)
	refuse := []string{
		`gh pr create --title "feat: x" --body "做了 x"`,
		`gh pr create --fill`,
		`gh pr create -t x -F bare.md`,
		`gh pr create -t x --body-file missing.md`,
	}
	for _, c := range refuse {
		if gateFor(t, dir, c, "") == "" {
			t.Errorf("allowed: %s", c)
		}
	}
	allow := []string{
		`gh pr create --title "feat: x" --body "Closes #6"`,
		`gh pr create -t "feat: x (#6)" -b 改了`,
		`gh pr create -t x --body "见 https://github.com/HengXin666/hxoa/issues/6"`,
		`gh pr create -t x --body-file pr.md`,
		`gh pr create -t x --body "$(cat pr.md)"`,
		"gh pr create -t x --body-file - <<'EOF'\nCloses #6\nEOF",
		`git push -u origin feat && gh pr create --title x --body=Refs\ \#6`,
	}
	for _, c := range allow {
		if m := gateFor(t, dir, c, ""); m != "" {
			t.Errorf("refused %s: %s", c, m)
		}
	}
	if gateFor(t, dir, "gh pr create -t x --body-file -", "Closes #6") != "" {
		t.Error("stdin body refused")
	}
}

func TestPstackIssueDiagram(t *testing.T) {
	dir := t.TempDir()
	svg := "![flow.svg](https://github.com/user-attachments/assets/588d5bbb-bb14-46b0-9a27-4aecc82ccad4)"
	os.WriteFile(filepath.Join(dir, "ok.md"), []byte("## 问题\n"+svg+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "png.md"), []byte("![shot.png](https://github.com/user-attachments/assets/1af25968-e1e5-4383-962f-277950e45cda)\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "branch.md"), []byte("![flow.svg](https://github.com/o/r/blob/feat/x/docs/flow.svg)\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "raw.md"), []byte("![plan-flow.svg](https://raw.githubusercontent.com/o/hxoa-assets/5be149a8ec7648cd4a7e1cac8ef974886a953bb2/o/r/2026-12/1a2b3c4d-plan-flow.svg)\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "rawbranch.md"), []byte("![flow.svg](https://raw.githubusercontent.com/o/r/main/docs/flow.svg)\n"), 0o644)
	refuse := []string{
		`gh issue create --title x --body "没有图"`,
		`gh issue create --title x`,
		`gh issue create -t x -F png.md`,
		`gh issue create -t x -F branch.md`,
		`gh issue create -t x -F rawbranch.md`,
	}
	for _, c := range refuse {
		if gateRun(dir, c, "", ruleIssueDiagram) == "" {
			t.Errorf("allowed: %s", c)
		}
	}
	allow := []string{
		`gh issue create -t x -F ok.md`,
		`gh issue create -t x -F raw.md`,
		`gh issue create -R o/r -t x --body "$(cat ok.md)"`,
		`gh issue list`,
		`gh issue edit 3 --body x`,
	}
	for _, c := range allow {
		if m := gateRun(dir, c, "", ruleIssueDiagram); m != "" {
			t.Errorf("refused %s: %s", c, m)
		}
	}
	if gateRun(dir, "gh issue create -t x --body-file -", svg, ruleIssueDiagram) != "" {
		t.Error("stdin body refused")
	}
}

func TestIssueCreateIsNotAWrite(t *testing.T) {
	x := newGateCtx(&reqCtx{root: t.TempDir()}, gateReq{op: "exec", cmd: `gh issue create -t x -b y`}, time.Now())
	if x.step.write {
		t.Fatal("opening an issue must not need a pstack mode first")
	}
}

// hxoa#174: 合并检查读 PR 正文时照带命令里的 -R, 从别的仓库目录合并也查对仓库; 分支守卫列 PR 同样带
func TestPstackMergeKeepsRepo(t *testing.T) {
	dir := t.TempDir()
	var got [][]string
	old := ghPRView
	ghPRView = func(_ context.Context, _ string, args []string) ([]byte, error) {
		got = append(got, args)
		for i, a := range args {
			if a == "-R" && i+1 < len(args) && args[i+1] == "HengXin666/hxoa" {
				return []byte("v2.31.27: x\nCloses #166\n"), nil
			}
		}
		return nil, errors.New("not found") // 没带 -R: 按目录的仓库查不到这个 PR
	}
	defer func() { ghPRView = old }()
	for _, c := range []string{
		`gh pr merge 167 -R HengXin666/hxoa --squash`,
		`gh pr merge --repo HengXin666/hxoa 167 --squash --delete-branch`,
		`gh pr merge 167 --repo=HengXin666/hxoa -s`,
	} {
		if m := gateFor(t, dir, c, ""); m != "" {
			t.Errorf("refused %s: %s", c, m)
		}
	}
	if m := gateFor(t, dir, `gh pr merge 167 --squash`, ""); m == "" {
		t.Error("没带 -R 也放行了 (桩按目录的仓库查不到)")
	}
	want := []string{"pr", "view", "167", "-R", "HengXin666/hxoa", "--json", "title,body", "-q", `.title + "\n" + .body`}
	if len(got) == 0 || !slices.Equal(got[0], want) {
		t.Errorf("gh 参数 = %q, 要 %q", got, want)
	}
	if ops := branchOps(script{Text: "gh pr create -R HengXin666/hxoa --head hxoa/x -t t -b 'Closes #3'"}); len(ops) != 1 || ops[0].repo != "HengXin666/hxoa" || ops[0].branch != "hxoa/x" {
		t.Errorf("branchOps = %+v", ops)
	}
	if ops := branchOps(script{Text: "gh pr create --repo=a/b -t t -b x"}); len(ops) != 1 || ops[0].repo != "a/b" {
		t.Errorf("branchOps = %+v", ops)
	}
}
