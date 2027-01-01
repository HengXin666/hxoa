package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/HengXin666/hxoa/prompts"
)

// The connection prompt is base + (copy unless the workspace turned it off) +
// (home or standalone) + (pstack when the connection's level is hint or
// enforce) + (parallel when the workspace has workers), each section a
// template file with {{name}} holes.

// PromptSection is one template file.
type PromptSection struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
}

var promptSections = []PromptSection{
	{"base", "基础", "每个连接都有: 工具介绍和登录命令"},
	{"copy", "容器副本", "接在基础后面: 让 Agent 在自己容器的副本里改和测; 工作区关了「提示 Agent 用容器副本」时不带"},
	{"standalone", "单独工作区", "没有关联 home 库时接在基础 (和容器副本) 后面"},
	{"home", "接入 home 库", "关联了 home 库时接在基础 (和容器副本) 后面, 替代单独工作区"},
	{"pstack", "pstack 流程", "连接的 pstack 级别是提示或强制时接在后面"},
	{"parallel", "并行工作区", "开了并行编辑时追加在最后"},
	{"cloud", "云 Agent 初始化", "不进连接提示: hxoa cloud new 新建云 Agent 会话时发的第一条消息"},
}

// PromptVar is one placeholder the templates may use.
type PromptVar struct {
	Key    string `json:"key"`
	Desc   string `json:"desc"`
	Sample string `json:"sample"`
}

var promptVars = []PromptVar{
	{"public_url", "公网地址", "https://hxoa.example.com"},
	{"secret", "连接令牌", "hx_0123456789abcdef"},
	{"project_name", "工作区名", "my-project"},
	{"home_name", "home 库名", "HX-Home"},
	{"worker_branch", "这个连接的 worker 分支", "hxoa/hark"},
	{"main_branch", "工作区当前分支", "main"},
	{"pstack_level", "这个连接的 pstack 级别", "强制"},
	{"agent_name", "云 Agent 名 (只用于云 Agent 初始化)", "Hark"},
	{"session_title", "云 Agent 会话标题 (只用于云 Agent 初始化)", "修登录页"},
	{"connect", "给云 Agent 的 hxoa 连接提示, 带 --workspace 时才有 (只用于云 Agent 初始化)", "hxoa --base https://hxoa.example.com --login hx_0123456789abcdef"},
}

func isPromptSection(name string) bool {
	for _, p := range promptSections {
		if p.Name == name {
			return true
		}
	}
	return false
}

// promptMix says which optional sections a connection's prompt carries.
type promptMix struct{ copy, home, pstack, parallel bool }

// composePrompt joins the sections that apply and fills the placeholders.
func composePrompt(t map[string]string, vars map[string]string, m promptMix) string {
	names := []string{"base"}
	if m.copy {
		names = append(names, "copy")
	}
	if m.home {
		names = append(names, "home")
	} else {
		names = append(names, "standalone")
	}
	if m.pstack {
		names = append(names, "pstack")
	}
	if m.parallel {
		names = append(names, "parallel")
	}
	var parts []string
	for _, n := range names {
		if s := strings.Trim(strings.ReplaceAll(t[n], "\r\n", "\n"), "\n"); s != "" {
			parts = append(parts, s)
		}
	}
	var pairs []string
	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(pairs...).Replace(strings.Join(parts, "\n\n"))
}

var blankRuns = regexp.MustCompile(`\n{3,}`)

// cloudPrompt fills the cloud section; an empty hole leaves no blank run behind.
func cloudPrompt(t string, vars map[string]string) string {
	var pairs []string
	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	out := strings.NewReplacer(pairs...).Replace(strings.ReplaceAll(t, "\r\n", "\n"))
	return strings.TrimSpace(blankRuns.ReplaceAllString(out, "\n\n"))
}

// Prompt is the text the user pastes to an agent. Kept short: the client
// prints the rest on login and carries the full rules in `hxoa guide`.
func (s *Server) Prompt(ws *Workspace, t *Token) string {
	base := s.PublicURL()
	if base == "" {
		base = "<隧道地址还没就绪>"
	}
	return s.promptAt(ws, t, base)
}

// promptAt is Prompt with the address the agent connects to.
func (s *Server) promptAt(ws *Workspace, t *Token, base string) string {
	vars := map[string]string{"public_url": base, "secret": t.Secret, "project_name": ws.Name}
	hw := s.homeWorkspace(ws)
	if hw != nil {
		vars["home_name"] = hw.Name
	}
	if ws.Workers {
		vars["worker_branch"] = workerBranch(t)
		vars["main_branch"] = ws.Branch()
	}
	lvl := s.pstackLevel(ws, t)
	vars["pstack_level"] = pstackLabels[lvl]
	return composePrompt(s.promptTemplates(), vars, promptMix{!ws.NoCopyHint, hw != nil, lvl != PstackOff, ws.Workers}) + scopeNote(t)
}

// scopeNote tells the agent up front what its token may not do. It is not a
// template section: the limits are enforced, so the text must not drift.
func scopeNote(t *Token) string {
	var lines []string
	if t.RO {
		lines = append(lines, "这个连接是只读的: 只能 ls, grep, cat, pull, 不能写, 删, 移动, 建目录, 执行命令或合并。")
	}
	if len(t.Paths) > 0 {
		lines = append(lines, "这个连接只开放了 "+strings.Join(t.Paths, ", ")+": 别的路径会被拒绝 (denied), 根目录的 ls / grep / pull 只列出这些, 不能执行命令。")
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(lines, "\n")
}

// tokenPrompt is what the panel copies for t. A home-side token paired to a
// project session only stands for it (agents log in with the session's
// secret and reach the home library with -H), so it copies that session's.
func (s *Server) tokenPrompt(ws *Workspace, t *Token) string {
	wss, ts := s.Store.Snapshot()
	for _, p := range ts {
		if p.Home != t.ID {
			continue
		}
		for _, w := range wss {
			if w.ID == p.Workspace {
				return s.Prompt(&w, &p)
			}
		}
	}
	return s.Prompt(ws, t)
}

// promptStore says where saved templates go: the prompts/ dir of the source
// checkout, so they travel through git, or an override dir in the data dir.
func (s *Server) promptStore() (dir, mode string) {
	if s.Update != nil {
		if src, _ := s.Update.sourceDir(); src != "" {
			return filepath.Join(src, "prompts"), "source"
		}
	}
	return filepath.Join(s.Store.DataDir(), "prompts"), "data"
}

func shippedPrompt(name string) string {
	b, _ := fs.ReadFile(prompts.FS, name+".md")
	return string(b)
}

// promptTemplates reads every section: the saved file if there is one, else
// the copy shipped in this binary.
func (s *Server) promptTemplates() map[string]string {
	dir, _ := s.promptStore()
	out := map[string]string{}
	for _, p := range promptSections {
		if b, err := os.ReadFile(filepath.Join(dir, p.Name+".md")); err == nil {
			out[p.Name] = string(b)
		} else {
			out[p.Name] = shippedPrompt(p.Name)
		}
	}
	return out
}

// savePromptTemplates writes the given sections. In the data dir a section
// equal to the shipped one drops its override instead.
func (s *Server) savePromptTemplates(in map[string]string) error {
	dir, mode := s.promptStore()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, text := range in {
		if !isPromptSection(name) {
			return errors.New("没有这一段: " + name)
		}
		text = strings.ReplaceAll(text, "\r\n", "\n")
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		p := filepath.Join(dir, name+".md")
		if mode == "data" && text == shippedPrompt(name) {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}
