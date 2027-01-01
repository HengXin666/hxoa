package server

import (
	"encoding/json"
	"io/fs"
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
	s.updateRoutes(mux)  // panel only: never reachable through /v1/admin/*
	s.observeRoutes(mux) // panel only: baseline settings
	s.promptRoutes(mux)  // panel only
	s.tunnelRoutes(mux)  // panel only
	s.maskRoutes(mux)    // panel only: desensitization rules
	s.strictRoutes(mux)  // panel only: strict mode's temporary global switch
	s.maskRemoteRoutes(mux)
	s.gitDisguiseRoutes(mux)     // panel only: per path git disguise
	s.ghAppRoutes(mux)           // panel only: GitHub App status and off
	s.cloudAgentAdminRoutes(mux) // panel only: cloud agent switch and gateways
	s.traceRoute(mux)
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
	s.activityRoute(mux)
	s.monitorRoutes(mux)
	s.diagramRoute(mux)
	s.observeRoute(mux)
	s.pushRoutes(mux)
	s.watchRoutes(mux)
	s.pstoreRoutes(mux)
	s.mailHoldRoutes(mux)
	s.syncRoutes(mux)
	s.mirrorRoutes(mux)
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
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		ws, ts := s.Store.Snapshot()
		remote := isRemote(r)
		type tokView struct {
			Token
			// Secret shadows the token's: only the local panel gets it,
			// remote admin never sees connection secrets.
			Secret      string        `json:"secret,omitempty"`
			Online      bool          `json:"online"`
			Worker      *WorkerStatus `json:"worker,omitempty"`
			PstackLevel PstackLevel   `json:"pstack_level"` // resolved
			// Kind is "temp" for an agent's temporary connection, else "user";
			// RecycleAt is when a temp one is reclaimed if it stays idle
			Kind      string     `json:"kind"`
			RecycleAt *time.Time `json:"recycle_at,omitempty"`
		}
		type wsView struct {
			Workspace
			PstackDefault PstackLevel `json:"pstack_default"` // resolved
			Git           bool        `json:"git"`
			Branch        string      `json:"branch,omitempty"`
			Online        int         `json:"online"`
			Tokens        []tokView   `json:"tokens"`
			Kind          string      `json:"kind"`        // user | temp (the workspace itself)
			TempTokens    int         `json:"temp_tokens"` // how many of Tokens are temp
		}
		// a paired auto token is temp only when the token it pairs is
		pairTemp := map[string]bool{}
		for _, t := range ts {
			if t.Home != "" && t.looksTemp() {
				pairTemp[t.Home] = true
			}
		}
		out := []wsView{}
		for _, w := range ws {
			v := wsView{Workspace: w, PstackDefault: s.pstackDefault(&w), Git: isGitRepo(w.Path), Tokens: []tokView{}, Kind: "user"}
			if w.Temp {
				v.Kind = "temp"
			}
			if v.Git {
				v.Branch = w.Branch()
			}
			for _, t := range ts {
				if t.Workspace != w.ID {
					continue
				}
				tv := tokView{Token: t, Online: s.Store.Online(&t), PstackLevel: s.pstackLevel(&w, &t), Kind: "user"}
				if !t.Auto {
					tv.RecycleAt = s.Store.recycleAt(&t)
				}
				if t.looksTemp() || (t.Auto && pairTemp[t.ID]) {
					tv.Kind = "temp"
					v.TempTokens++
				}
				if !remote {
					tv.Secret = t.Secret
				}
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
		s.wsync.mu.Lock()
		phs := s.wsync.placeholdersLocked(s.Store)
		s.wsync.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true, "public_url": s.PublicURL(), "tunnel": s.Tunnel.Status(), "reach": s.reachBrief(), "workspaces": out, "placeholders": phs, "server": ServerVersion, "home_sync": homeSyncStatus(), "recycle": s.Store.Recycle()})
	})

	s.recycleRoutes(mux)

	mux.HandleFunc("GET /api/ops", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "ops": s.ops.list()})
	})

	mux.HandleFunc("POST /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name    string `json:"name"`
			Path    string `json:"path"`
			Workers bool   `json:"workers"`
			Exec    *bool  `json:"exec"`
			HomeLib bool   `json:"home_lib"` // register as a home library
			Temp    bool   `json:"temp"`     // an agent's own, recyclable (recycle.go)
		}
		json.NewDecoder(r.Body).Decode(&in)
		ex := true
		if in.Exec != nil {
			ex = *in.Exec
		}
		ws, err := s.Store.AddWorkspaceKind(in.Name, expandHome(in.Path), in.Workers, ex, in.HomeLib)
		if err == nil && in.Temp {
			err = s.Store.SetWorkspaceTemp(ws.ID, true)
			ws.Temp = true
		}
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "workspace": ws})
	})

	mux.HandleFunc("PATCH /api/workspaces/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name     *string `json:"name"`
			Workers  *bool   `json:"workers"`
			Exec     *bool   `json:"exec"`
			Attach   *bool   `json:"attach"`    // gh attach, on unless set false
			CopyHint *bool   `json:"copy_hint"` // container copy section in the prompt, on unless set false
			Home     *string `json:"home"`      // "" unpairs
			HomeLib  *bool   `json:"home_lib"`  // register / unregister as a home library
			Pstack   *string `json:"pstack"`    // "" is automatic
			Path     *string `json:"path"`      // move the workspace to this existing directory
			Map      *bool   `json:"map"`       // offered to the hub as a placeholder, on unless set false
			Strict   *bool   `json:"strict"`    // strict mode; the local panel only
		}
		json.NewDecoder(r.Body).Decode(&in)
		p := WorkspacePatch{Name: in.Name, Workers: in.Workers, Exec: in.Exec, Attach: in.Attach, CopyHint: in.CopyHint, Home: in.Home, HomeLib: in.HomeLib, Path: in.Path, Map: in.Map}
		if in.Strict != nil {
			if isRemote(r) {
				writeJSON(w, 403, map[string]any{"ok": false, "error": "严格模式只能在本机面板里改"})
				return
			}
			p.Strict = in.Strict
		}
		if in.Pstack != nil {
			l, err := parsePstack(*in.Pstack)
			if err != nil {
				fail(w, err)
				return
			}
			p.Pstack = &l
		}
		ws, err := s.Store.PatchWorkspace(r.PathValue("id"), p)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if in.Path != nil {
			repairWorkers(ws.Path)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "workspace": ws})
	})

	mux.HandleFunc("DELETE /api/workspaces/{id}", func(w http.ResponseWriter, r *http.Request) {
		if ws := s.Store.Workspace(r.PathValue("id")); ws != nil && ws.Mirror != nil {
			s.wsync.turnOff(ws.Name)
		}
		s.Store.DeleteWorkspace(r.PathValue("id"))
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/workspaces/{id}/tokens", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Label  string   `json:"label"`
			Pstack string   `json:"pstack"` // "" inherits the workspace
			Paths  []string `json:"paths"`  // workspace-relative prefixes; empty is everything
			RO     bool     `json:"ro"`
			Temp   bool     `json:"temp"` // an agent's temporary connection (recycle.go)
			Keep   bool     `json:"keep"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if strings.TrimSpace(in.Label) == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "缺少 label: 连接的身份名, 字母数字 . _ -, 最长 32"})
			return
		}
		lvl, err := parsePstack(in.Pstack)
		if err != nil {
			fail(w, err)
			return
		}
		paths, err := normPaths(in.Paths)
		if err != nil {
			fail(w, err)
			return
		}
		t, err := s.Store.AddToken(r.PathValue("id"), strings.TrimSpace(in.Label))
		if err == nil && lvl != PstackInherit {
			err = s.Store.SetTokenPstack(t.ID, lvl)
			t.Pstack = lvl
		}
		if err == nil && (len(paths) > 0 || in.RO) {
			err = s.Store.SetTokenScope(t.ID, &paths, &in.RO)
			t.Paths, t.RO = paths, in.RO
		}
		if err == nil && (in.Temp || in.Keep) {
			err = s.Store.SetTokenKind(t.ID, &in.Temp, &in.Keep)
			t.Temp, t.Keep = in.Temp, in.Keep
		}
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		ws := s.Store.Workspace(t.Workspace)
		s.tokenEvent("created", t, ws)
		writeJSON(w, 200, map[string]any{"ok": true, "token": t, "prompt": s.Prompt(ws, t), "reach": s.reachBrief()})
	})

	mux.HandleFunc("GET /api/tokens/{id}/prompt", func(w http.ResponseWriter, r *http.Request) {
		t, ws := s.Store.TokenByID(r.PathValue("id"))
		if t == nil || ws == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "令牌不存在"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "prompt": s.tokenPrompt(ws, t), "reach": s.reachBrief()})
	})

	// Each field is optional: only the ones sent change.
	mux.HandleFunc("PATCH /api/tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Pstack *string   `json:"pstack"` // "" inherits the workspace
			Paths  *[]string `json:"paths"`  // [] opens the whole workspace again
			RO     *bool     `json:"ro"`
			Temp   *bool     `json:"temp"`
			Keep   *bool     `json:"keep"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		id := r.PathValue("id")
		if t, _ := s.Store.TokenByID(id); t == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "令牌不存在"})
			return
		}
		var err error
		if in.Paths != nil {
			var p []string
			if p, err = normPaths(*in.Paths); err == nil {
				in.Paths = &p
			}
		}
		var lvl PstackLevel
		if err == nil && in.Pstack != nil {
			lvl, err = parsePstack(*in.Pstack)
		}
		if err == nil && (in.Paths != nil || in.RO != nil) {
			err = s.Store.SetTokenScope(id, in.Paths, in.RO)
		}
		if err == nil && in.Pstack != nil {
			err = s.Store.SetTokenPstack(id, lvl)
		}
		if err == nil && (in.Temp != nil || in.Keep != nil) {
			err = s.Store.SetTokenKind(id, in.Temp, in.Keep)
		}
		if err != nil {
			fail(w, err)
			return
		}
		t, _ := s.Store.TokenByID(id)
		writeJSON(w, 200, map[string]any{"ok": true, "token": tokenPublic(t)})
	})

	mux.HandleFunc("DELETE /api/tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		// Deleting a token cleans up its worker: the worktree goes when it has
		// nothing uncommitted, the branch when it is fully merged. Unmerged
		// work is kept for the user to deal with.
		if t, ws := s.Store.TokenByID(r.PathValue("id")); t != nil {
			s.dropToken(t, ws, false)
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

// homeWorkspace is the workspace's paired home library, if any.
func (s *Server) homeWorkspace(ws *Workspace) *Workspace {
	if ws == nil || ws.HomeLib || ws.Home == "" {
		return nil
	}
	return s.Store.Workspace(ws.Home)
}

func (s *Server) homeName(ws *Workspace) string {
	if h := s.homeWorkspace(ws); h != nil {
		return h.Name
	}
	return ""
}
