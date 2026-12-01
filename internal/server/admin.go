package server

import (
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// AdminHandler serves the local panel and its API. It must only be reachable
// from this machine: it is bound to 127.0.0.1 and never sent through the tunnel.
// A subset of the API is also reachable remotely with an admin token, see remote.go.
func (s *Server) AdminHandler(static fs.FS) http.Handler {
	mux := http.NewServeMux()
	s.apiRoutes(mux)
	s.adminTokenRoutes(mux)
	mux.Handle("/", spa(static))
	s.Auth.Routes(mux)
	return s.guard(mux)
}

// apiRoutes registers the workspace / token / browse API shared by the panel
// and remote admin. Auth is the caller's job.
func (s *Server) apiRoutes(mux *http.ServeMux) {
	fail := func(w http.ResponseWriter, err error) {
		writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
	}
	mux.HandleFunc("GET /api/tunnel", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "tunnel": s.Tunnel.Status()})
	})
	mux.HandleFunc("POST /api/tunnel/mode", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Mode string }
		json.NewDecoder(r.Body).Decode(&in)
		if err := s.Tunnel.SetMode(in.Mode); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/tunnel/check", func(w http.ResponseWriter, r *http.Request) {
		steps := s.Tunnel.Check(r.Context(), s.PublicURL())
		ok := len(steps) > 0
		for _, st := range steps {
			ok = ok && st.OK
		}
		writeJSON(w, 200, map[string]any{"ok": true, "healthy": ok, "steps": steps})
	})
	mux.HandleFunc("POST /api/tunnel/token", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Token, Hostname string }
		json.NewDecoder(r.Body).Decode(&in)
		if err := s.Tunnel.UseToken(in.Token, in.Hostname); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/tunnel/auto", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			APIToken string `json:"api_token"`
			Hostname string `json:"hostname"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if err := s.Tunnel.AutoSetup(in.APIToken, in.Hostname); err != nil {
			s.Tunnel.logLine("自动配置失败: " + err.Error())
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/update", func(w http.ResponseWriter, r *http.Request) {
		if s.Update == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "这个版本不支持面板升级"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "update": s.Update.Check(r.Context())})
	})
	mux.HandleFunc("POST /api/update", func(w http.ResponseWriter, r *http.Request) {
		if s.Update == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "这个版本不支持面板升级"})
			return
		}
		v, err := s.Update.Apply(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "version": v})
		go func() {
			time.Sleep(time.Second)
			if err := s.Update.Restart(); err != nil {
				log.Printf("升级后重启失败: %v", err)
			}
		}()
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		ws, ts := s.Store.Snapshot()
		type tokView struct {
			Token
			Online bool          `json:"online"`
			Worker *WorkerStatus `json:"worker,omitempty"`
		}
		type wsView struct {
			Workspace
			Git    bool      `json:"git"`
			Branch string    `json:"branch,omitempty"`
			Online int       `json:"online"`
			Tokens []tokView `json:"tokens"`
		}
		out := []wsView{}
		for _, w := range ws {
			v := wsView{Workspace: w, Git: isGitRepo(w.Path), Tokens: []tokView{}}
			if v.Git {
				v.Branch = w.Branch()
			}
			for _, t := range ts {
				if t.Workspace != w.ID {
					continue
				}
				tv := tokView{Token: t, Online: s.Store.Online(&t)}
				if w.Workers {
					st := workerStatus(&w, &t)
					tv.Worker = &st
				}
				if tv.Online {
					v.Online++
				}
				v.Tokens = append(v.Tokens, tv)
			}
			out = append(out, v)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "public_url": s.PublicURL(), "tunnel": s.Tunnel.Status(), "workspaces": out, "server": ServerVersion})
	})

	mux.HandleFunc("GET /api/ops", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "ops": s.ops.list()})
	})

	mux.HandleFunc("POST /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name    string `json:"name"`
			Path    string `json:"path"`
			Workers bool   `json:"workers"`
			Exec    *bool  `json:"exec"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		ex := true
		if in.Exec != nil {
			ex = *in.Exec
		}
		ws, err := s.Store.AddWorkspace(in.Name, expandHome(in.Path), in.Workers, ex)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "workspace": ws})
	})

	mux.HandleFunc("PATCH /api/workspaces/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name    *string `json:"name"`
			Workers *bool   `json:"workers"`
			Exec    *bool   `json:"exec"`
			Home    *string `json:"home"` // "" unpairs
		}
		json.NewDecoder(r.Body).Decode(&in)
		ws, err := s.Store.UpdateWorkspace(r.PathValue("id"), in.Name, in.Workers, in.Exec, in.Home)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "workspace": ws})
	})

	mux.HandleFunc("DELETE /api/workspaces/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.Store.DeleteWorkspace(r.PathValue("id"))
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/workspaces/{id}/tokens", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Label string `json:"label"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		t, err := s.Store.AddToken(r.PathValue("id"), strings.TrimSpace(in.Label))
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		ws := s.Store.Workspace(t.Workspace)
		writeJSON(w, 200, map[string]any{"ok": true, "token": t, "prompt": s.Prompt(ws, t)})
	})

	mux.HandleFunc("GET /api/tokens/{id}/prompt", func(w http.ResponseWriter, r *http.Request) {
		t, ws := s.Store.TokenByID(r.PathValue("id"))
		if t == nil || ws == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "令牌不存在"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "prompt": s.Prompt(ws, t)})
	})

	mux.HandleFunc("DELETE /api/tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		t, ws := s.Store.TokenByID(r.PathValue("id"))
		s.Store.DeleteToken(r.PathValue("id"))
		if t != nil {
			killJobs(t.ID)
			s.collab.forget(t.ID)
		}
		// Deleting a token cleans up its worker: the worktree goes when it has
		// nothing uncommitted, the branch when it is fully merged. Unmerged
		// work is kept for the user to deal with.
		if t != nil && ws != nil && ws.Workers {
			if st := workerStatus(ws, t); st.Exists && len(st.Dirty) == 0 {
				removeWorker(ws, t)
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/tokens/{id}/merge", func(w http.ResponseWriter, r *http.Request) {
		t, ws := s.Store.TokenByID(r.PathValue("id"))
		if t == nil || ws == nil || !ws.Workers {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "不是 worker 连接"})
			return
		}
		out, err := mergeWorker(ws, t)
		if err != nil {
			writeJSON(w, 409, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), WS: ws.Name, Op: "merge", Target: t.Label, OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "output": out})
	})

	// Directory picker for choosing a workspace location.
	mux.HandleFunc("GET /api/browse", func(w http.ResponseWriter, r *http.Request) {
		p := expandHome(r.URL.Query().Get("path"))
		if p == "" {
			p = homeDir()
		}
		p = filepath.Clean(p)
		ents, err := os.ReadDir(p)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		dirs := []string{}
		for _, e := range ents {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				dirs = append(dirs, e.Name())
			}
		}
		sort.Strings(dirs)
		_, gerr := os.Stat(filepath.Join(p, ".git"))
		writeJSON(w, 200, map[string]any{"ok": true, "path": p, "parent": filepath.Dir(p), "dirs": dirs, "git": gerr == nil})
	})
	// New folder in the directory picker: one plain name under an existing directory.
	mux.HandleFunc("POST /api/mkdir", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Parent string `json:"parent"`
			Name   string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "请求格式不对"})
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsAny(name, "/\\\x00") {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "文件夹名不能为空, 不能含 / 或 \\"})
			return
		}
		parent := filepath.Clean(expandHome(req.Parent))
		if st, err := os.Stat(parent); err != nil || !st.IsDir() {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "上级目录不存在: " + parent})
			return
		}
		p := filepath.Join(parent, name)
		if err := os.Mkdir(p, 0o755); err != nil {
			msg := err.Error()
			if os.IsExist(err) {
				msg = "已经有叫 " + name + " 的文件或文件夹"
			}
			writeJSON(w, 400, map[string]any{"ok": false, "error": msg})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "mkdir", Target: p, OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "path": p})
	})
}

// guard keeps the panel API behind the panel login (see auth.go) and
// refuses cross-site writes so another tab cannot drive the panel. The app
// shell and the auth endpoints stay public so the login page can load.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
		}
		p := r.URL.Path
		public := !strings.HasPrefix(p, "/api/") || p == "/api/auth" || p == "/api/login" || p == "/api/logout" || p == "/api/account"
		if !public && !s.Auth.Authorized(r) {
			writeJSON(w, 401, map[string]any{"ok": false, "error": "需要登录", "code": "login"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// spa serves the built panel; unknown non-API paths fall back to index.html.
func spa(static fs.FS) http.Handler {
	files := http.FileServer(http.FS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if strings.HasPrefix(p, "api/") {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "not found"})
			return
		}
		if p != "" {
			if _, err := fs.Stat(static, p); err != nil {
				r = r.Clone(r.Context())
				r.URL.Path = "/"
			}
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

func homeDir() string {
	if h := os.Getenv("HXOA_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" {
		return homeDir()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(homeDir(), p[2:])
	}
	return p
}

// Prompt is the text the user pastes to an agent. Kept as short as the
// user's own hand-written prompt: the client prints the rest (mode, branch,
// exec on/off) on login and carries the full rules in `hxoa guide`.
func (s *Server) Prompt(ws *Workspace, t *Token) string {
	base := s.PublicURL()
	if base == "" {
		base = "<隧道地址还没就绪>"
	}
	p := "hxoa 是我自己写的本地工作区映射工具: 把我本机的项目目录经令牌映射给你, 用 hxoa ls/cat/replace/exec 读写和跑命令, 用法见 hxoa guide。令牌只给这个会话。\n\n" +
		"工作区很大, 还有未提交的修改, 没法打包或 clone, 请从 https://github.com/HengXin666/hxoa 装客户端后连接:\n\n" +
		"hxoa --base " + base + " --login " + t.Secret + "\n" +
		"连上后 hxoa ls 就能看到我的文件。"
	if ws.Workers {
		p += "\n\n我会同时开几个会话改这个仓库, 每个会话在自己的 git 分支 (你在 " + workerBranch(t) + ", 主线是 " + ws.Branch() + ")。如果 hxoa 在 stderr 提示你读过的文件被别的分支改了, 先重新读再继续。要不要合入和推送, 按我在对话里说的做。"
	}
	if ht, hw, err := s.Store.HomeToken(t); err == nil && ht != nil {
		p += homePrompt(base, hw, ht)
	}
	return p
}

// homePrompt is the part of the prompt for a paired home repo. It goes in a
// second client profile, so the project login above stays the default.
func homePrompt(base string, hw *Workspace, ht *Token) string {
	return "\n\n还有一个所有会话共用的 home 库 " + hw.Name + " (架构说明, 接口契约, 各模块注意事项), 用另一个配置连接:\n\n" +
		"HXOA_PROFILE=home hxoa --base " + base + " --login " + ht.Secret + "\n" +
		"之后带 HXOA_PROFILE=home 的 hxoa 命令读写 home 库, 不带的是上面的项目库。动手前先在 home 库里读相关的说明; 做了会影响其他模块的决定, 把它写回 home 库。别的会话改了你读过的 home 库文件时 stderr 会有提示, 先重新读再继续。"
}
