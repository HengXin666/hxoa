package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// legacyPrompt spells out the shipped templates by hand; composing them
// must reproduce it exactly.
func legacyPrompt(s *Server, ws *Workspace, t *Token) string {
	base := s.PublicURL()
	if base == "" {
		base = "<隧道地址还没就绪>"
	}
	hw := s.homeWorkspace(ws)
	p := "hxoa 是我自己写的本地工作区映射工具: 把我本机的项目目录经令牌映射给你, 用法见 hxoa guide。令牌只给这个会话。issue / PR 里要放图片时用 hxoa gh attach 上传到图床仓库 (链接固定到提交), 不要引用分支文件; 每个 issue 至少放一张 SVG 流程图或架构图。\n\n" +
		"工作区很大, 还有未提交的修改, 不要 git clone, 请从 https://github.com/HengXin666/hxoa 装最新客户端后连接:\n\n" +
		"hxoa --base " + base + " --login " + t.Secret + "\n\n"
	if !ws.NoCopyHint {
		p += "改代码和跑测试别占我本机。你有自己的机器或容器 (能跑命令, 有磁盘) 时, 都在你那边的副本里做:\n" +
			"- 连上后 hxoa pull <空目录> 建副本, 之后用你自己的工具读和改\n" +
			"- 测试和检查用 hxoa run -- <命令> 在副本里跑, 结果记进当前步骤\n" +
			"- 改完 hxoa push 推回, 或一直开着 hxoa sync --watch\n" +
			"- 提交, 推送和 gh 仍在我本机: hxoa git, hxoa exec\n" +
			"- 只有你那边跑不了的 (比如安卓构建) 才用 hxoa exec 在我本机跑\n" +
			"没有自己的机器时, 用 hxoa ls/cat/replace/exec 直接读写我本机。\n\n"
	}
	if hw != nil {
		p += "令牌能读写两处, 路径相对自己的根目录:\n" +
			"- home 库 " + hw.Name + ": 所有会话共用的架构说明, 接口契约, 各模块注意事项。命令前加 -H, 如 hxoa -H cat AGENTS.md\n" +
			"- 项目库 " + ws.Name + ": 这次要改的代码。命令不加参数, 如 hxoa ls\n\n" +
			"连接时后, 动手顺序:\n" +
			"1. 按 home 库 AGENTS.md, 用 hxoa -H 读和这次任务相关的契约与说明\n" +
			"2. 按项目库 AGENTS.md 的规则做; 进子目录或别的仓库前, 先读那里的 AGENTS.md\n" +
			"3. 做了会影响其他模块的决定, 用 hxoa -H 写回 home 库\n\n" +
			"hxoa 会在 stderr 用 \"# ...\" 提示你读过的文件被别人改了 (两处都算); 看到就重读那个文件再改。"
	} else {
		p += "连上后 hxoa ls 就能看到我的文件; 进入任何目录, 必须读取并严格遵从 AGENTS.md 规范 (除非用户明确要求拒绝)"
	}
	if ws.Workers {
		p += "\n\n我会同时开几个会话改这个仓库, 每个会话在自己的 git 分支 (你在 " + workerBranch(t) + ", 主线是 " + ws.Branch() + ")"
	}
	return p
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
}

// The shipped templates give the same text as before for all four mixes.
func TestPromptMatchesLegacy(t *testing.T) {
	s, root := remoteServer(t)
	for _, d := range []string{"home", "solo", "solo-w", "proj", "proj-w"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	gitInit(t, filepath.Join(root, "solo-w"))
	gitInit(t, filepath.Join(root, "proj-w"))
	home, _ := s.Store.AddWorkspaceKind("home", filepath.Join(root, "home"), false, true, true)
	str := func(v string) *string { return &v }
	cases := []struct {
		name          string
		workers, home bool
	}{{"solo", false, false}, {"solo-w", true, false}, {"proj", false, true}, {"proj-w", true, true}}
	for _, c := range cases {
		w, err := s.Store.AddWorkspace(c.name, filepath.Join(root, c.name), c.workers, true)
		if err != nil {
			t.Fatal(err)
		}
		if c.home {
			if _, err := s.Store.UpdateWorkspace(w.ID, nil, nil, nil, str(home.ID)); err != nil {
				t.Fatal(err)
			}
		}
		tok, _ := s.Store.AddToken(w.ID, "hark")
		for _, on := range []bool{true, false} {
			if _, err := s.Store.PatchWorkspace(w.ID, WorkspacePatch{CopyHint: &on}); err != nil {
				t.Fatal(err)
			}
			ws := s.Store.Workspace(w.ID)
			got, want := s.Prompt(ws, tok), legacyPrompt(s, ws, tok)
			if got != want {
				t.Fatalf("%s copy=%v:\ngot:\n%q\nwant:\n%q", c.name, on, got, want)
			}
			if c.workers && !strings.Contains(got, "主线是 main") {
				t.Fatalf("%s: no branch:\n%s", c.name, got)
			}
			if strings.Contains(got, "hxoa pull <空目录>") != on {
				t.Fatalf("%s copy=%v:\n%s", c.name, on, got)
			}
		}
	}
	ht, _ := s.Store.AddToken(home.ID, "own")
	if got, want := s.Prompt(s.Store.Workspace(home.ID), ht), legacyPrompt(s, s.Store.Workspace(home.ID), ht); got != want {
		t.Fatalf("home lib:\n%s", got)
	}
}

// Saved sections override the shipped ones; saving the shipped text back
// drops the override in the data dir.
func TestPromptSaveDataDir(t *testing.T) {
	s, root := remoteServer(t)
	os.MkdirAll(filepath.Join(root, "p"), 0o755)
	w, _ := s.Store.AddWorkspace("p", filepath.Join(root, "p"), false, true)
	tok, _ := s.Store.AddToken(w.ID, "a")
	if err := s.savePromptTemplates(map[string]string{"standalone": "自己看 {{project_name}}"}); err != nil {
		t.Fatal(err)
	}
	if p := s.Prompt(s.Store.Workspace(w.ID), tok); !strings.HasSuffix(p, "直接读写我本机。\n\n自己看 p") {
		t.Fatalf("prompt:\n%s", p)
	}
	dir, mode := s.promptStore()
	if mode != "data" || !strings.HasPrefix(dir, s.Store.DataDir()) {
		t.Fatal(dir, mode)
	}
	if err := s.savePromptTemplates(map[string]string{"standalone": shippedPrompt("standalone")}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "standalone.md")); !os.IsNotExist(err) {
		t.Fatal("override kept", err)
	}
	if err := s.savePromptTemplates(map[string]string{"nope": "x"}); err == nil {
		t.Fatal("unknown section saved")
	}
	if pv := s.promptPreviews(map[string]string{"parallel": "并行 {{worker_branch}}"}); len(pv) != 8 || pv[7].Key != "cloud" || !strings.HasSuffix(pv[3].Text, "并行 hxoa/hark") || strings.Contains(pv[2].Text, "并行") ||
		!strings.Contains(pv[4].Text, "hxoa ckpt mode") || strings.Contains(pv[3].Text, "hxoa ckpt mode") || !strings.HasSuffix(pv[5].Text, "并行 hxoa/hark") ||
		!strings.Contains(pv[2].Text, "hxoa pull <空目录>") || strings.Contains(pv[6].Text, "hxoa pull <空目录>") {
		t.Fatalf("previews: %+v", pv)
	}
}

// With a source checkout the templates are read from and saved to its prompts/ dir.
func TestPromptSaveSourceDir(t *testing.T) {
	s, _ := remoteServer(t)
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "web", "ui"), 0o755)
	os.WriteFile(filepath.Join(src, "go.mod"), []byte(moduleLine+"\n"), 0o644)
	os.WriteFile(filepath.Join(src, "web", "ui", "package.json"), []byte("{}"), 0o644)
	gitInit(t, src)
	t.Setenv("HXOA_SOURCE_DIR", src)
	s.Update = &Updater{DataDir: s.Store.DataDir(), Store: s.Store}
	if err := s.savePromptTemplates(map[string]string{"base": "你好 {{secret}}"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "prompts", "base.md")); err != nil || string(b) != "你好 {{secret}}\n" {
		t.Fatal(string(b), err)
	}
	st := s.promptState()
	if st["store"].(map[string]any)["mode"] != "source" || st["store"].(map[string]any)["dirty"] == nil {
		t.Fatalf("%+v", st["store"])
	}
}

func TestPstackPrompt(t *testing.T) {
	s, ws, tok := pstackWS(t, true)
	if p := s.Prompt(ws, tok); !strings.Contains(p, "hxoad 设为「强制」") || !strings.Contains(p, "hxoa ckpt mode") {
		t.Fatalf("enforce prompt lacks the pstack section:\n%s", p)
	}
	s.Store.SetTokenPstack(tok.ID, PstackOff)
	t2, w2 := s.Store.TokenByID(tok.ID)
	if got, want := s.Prompt(w2, t2), legacyPrompt(s, w2, t2); got != want {
		t.Fatalf("off prompt changed:\n%s", got)
	}
}

// A home-side token paired to a project session stands for it: the home
// library page copies that session's full prompt; the library's own
// connections keep the home-only one.
func TestHomeSidePromptIsSessions(t *testing.T) {
	s, ws, tok := pstackWS(t, true)
	yes := true
	if _, err := s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Workers: &yes}); err != nil {
		t.Fatal(err)
	}
	ht, home, err := s.Store.HomeToken(tok)
	if err != nil || ht == nil {
		t.Fatal(ht, err)
	}
	own, _ := s.Store.AddToken(home.ID, "direct")
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	h := s.AdminHandler(os.DirFS(t.TempDir()))
	get := func(path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var out struct{ Prompt string }
		json.Unmarshal(w.Body.Bytes(), &out)
		return out.Prompt
	}
	w := s.Store.Workspace(ws.ID)
	for _, c := range []struct {
		path string
		want string
	}{
		{"/api/tokens/" + ht.ID + "/prompt", s.Prompt(w, tok)},
		{"/api/tokens/" + own.ID + "/prompt", s.Prompt(home, own)},
	} {
		if got := get(c.path); got != c.want {
			t.Fatalf("%s:\ngot:\n%s\nwant:\n%s", c.path, got, c.want)
		}
	}
	p := get("/api/tokens/" + ht.ID + "/prompt")
	for _, k := range []string{tok.Secret, "home 库 home", "hxoa ckpt mode", "自己的 git 分支"} {
		if !strings.Contains(p, k) {
			t.Fatalf("home-side prompt lacks %q:\n%s", k, p)
		}
	}
	if strings.Contains(p, ht.Secret) {
		t.Fatal("home-side prompt hands out the internal paired secret")
	}
}
