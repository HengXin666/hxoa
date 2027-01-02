package server

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/proto"
)

// cloudAgent is the plugin, opened on first use from the data dir.
type cloudAgent struct {
	once sync.Once
	svc  *cloudagent.Service
	a2a  *cloudagent.A2A
	err  error
}

func (s *Server) cloud() (*cloudagent.Service, *cloudagent.A2A, error) {
	s.cloudAg.once.Do(func() {
		s.cloudAg.svc, s.cloudAg.err = cloudagent.New(s.Store.DataDir())
		if s.cloudAg.err == nil {
			s.cloudAg.svc.Notify = s.collab.push
			s.cloudAg.svc.Reprompt = s.cloudReprompt
			s.cloudAg.svc.Aioa.SetTransport(s.aioaTransport())
			s.cloudAg.a2a = &cloudagent.A2A{Svc: s.cloudAg.svc}
			s.tempCloudTokens(s.cloudAg.svc)
		}
	})
	return s.cloudAg.svc, s.cloudAg.a2a, s.cloudAg.err
}

// cloudOn is the plugin when it is on, else the error agents get.
func (s *Server) cloudOn() (*cloudagent.Service, *cloudagent.A2A, error) {
	svc, a, err := s.cloud()
	if err != nil {
		return nil, nil, errf(proto.CodeBadRequest, "云 Agent 配置读不出来: "+err.Error())
	}
	if !svc.Enabled() {
		return nil, nil, cloudagent.Off
	}
	return svc, a, nil
}

// cloudAgentAdminRoutes serve the panel's switch and gateway list.
func (s *Server) cloudAgentAdminRoutes(mux *http.ServeMux) {
	fail := func(w http.ResponseWriter, err error) {
		status, code := 400, proto.CodeBadRequest
		if e, ok := err.(*cloudagent.Error); ok {
			status, code = e.Status, e.Code
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error(), "code": code})
	}
	state := func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "enabled": svc.Enabled(), "gateways": svc.PanelStatus(r.Context(), r.URL.Query().Get("health") == "1"), "reconnect": reconnectState(svc)})
	}
	mux.HandleFunc("GET /api/cloud-agent", state)
	s.aioaSyncRoutes(mux, fail)
	mux.HandleFunc("PUT /api/cloud-agent", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		var in struct {
			Enabled *bool `json:"enabled"`
			cloudagent.ReconnectConfig
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Enabled == nil && in.AfterMin == nil && in.CooldownMin == nil {
			fail(w, errf(proto.CodeBadRequest, "要给 {\"enabled\": true|false}, 或 reconnect_after_min / reconnect_cooldown_min (分钟, 0 关自动重接, -1 回默认)"))
			return
		}
		if in.AfterMin != nil || in.CooldownMin != nil {
			if err := svc.Store.SetReconnect(in.ReconnectConfig); err != nil {
				fail(w, err)
				return
			}
			s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "reconnect", OK: true})
		}
		if in.Enabled != nil {
			if err := svc.Store.SetEnabled(*in.Enabled); err != nil {
				fail(w, err)
				return
			}
			s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "enabled=" + strconv.FormatBool(*in.Enabled), OK: true})
		}
		state(w, r)
	})
	s.cloudReconnectAdmin(mux, fail)
	mux.HandleFunc("POST /api/cloud-agent/gateways", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		var in struct{ Name, Base, Token string }
		json.NewDecoder(r.Body).Decode(&in)
		g, err := svc.AddGateway(r.Context(), in.Name, in.Base, in.Token)
		if err != nil {
			fail(w, err)
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "add " + g.Name + " " + g.Base, OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "gateway": g})
	})
	mux.HandleFunc("PATCH /api/cloud-agent/gateways/{id}", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		var in cloudagent.GatewayPatch
		json.NewDecoder(r.Body).Decode(&in)
		g, err := svc.PatchGateway(r.Context(), r.PathValue("id"), in)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "gateway": g})
	})
	mux.HandleFunc("GET /api/cloud-agent/gateways/{id}/workspace", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		v, err := svc.PanelWorkspace(r.Context(), r.PathValue("id"), r.URL.Query().Get("refresh") == "1")
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("PUT /api/cloud-agent/gateways/{id}/groups", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		var in map[string]json.RawMessage
		var groups []string
		json.NewDecoder(r.Body).Decode(&in)
		raw, ok := in["groups"]
		if !ok || json.Unmarshal(raw, &groups) != nil {
			fail(w, errf(proto.CodeBadRequest, "要给 {\"groups\": [分组 id, ...]} 或 {\"groups\": null} (不限分组)"))
			return
		}
		v, err := svc.SetGroups(r.Context(), r.PathValue("id"), groups)
		if err != nil {
			fail(w, err)
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "groups " + r.PathValue("id") + " " + string(raw), OK: true})
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /api/cloud-agent/gateways/{id}", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		if err := svc.Store.Delete(r.PathValue("id")); err != nil {
			fail(w, err)
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "delete " + r.PathValue("id"), OK: true})
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}

var labelBad = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// cloudLabel is cloud-<agent name> in the letters a token label allows.
func cloudLabel(name string) string {
	n := strings.Trim(labelBad.ReplaceAllString(name, "-"), "-.")
	if n == "" {
		n = "agent"
	}
	l := "cloud-" + n
	if len(l) > 32 {
		l = strings.TrimRight(l[:32], "-.")
	}
	return l
}

// cloudWorkspace is the workspace a new session's agent gets a token for:
// nil for none, the caller's own for ".", else any workspace by name or id,
// except that a caller held to some paths, or a dispatched cloud agent, may
// only hand out its own.
func (s *Server) cloudWorkspace(c *reqCtx, cc cloudCaller, sel proto.WorkspaceSel) (*Workspace, error) {
	key := strings.TrimSpace(string(sel))
	if key == "" || sel == proto.WorkspaceNone {
		return nil, nil
	}
	if key == "." || key == c.ws.ID || key == c.ws.Name {
		return c.ws, nil
	}
	list, _ := s.Store.Snapshot()
	for _, byName := range []bool{false, true} {
		for i := range list {
			if !byName && list[i].ID == key || byName && list[i].Name == key {
				if cc.cloud {
					return nil, errf(proto.CodeDenied, "云 Agent 的令牌只能把自己的工作区交给它派的云 Agent: 去掉 -C, 或用 -C .")
				}
				if c.limited {
					return nil, errf(proto.CodeDenied, "你的连接只开放了部分目录, 只能给云 Agent 本工作区的令牌: 用 --workspace .")
				}
				return &list[i], nil
			}
		}
	}
	return nil, errf(proto.CodeNotFound, "没有工作区 "+key+": hxoa cloud workspaces 列出能选的")
}

// cloudWorkspaces lists what --workspace can name for c's caller.
func (s *Server) cloudWorkspaces(c *reqCtx, cc cloudCaller) []proto.CloudWorkspace {
	list, _ := s.Store.Snapshot()
	names := map[string]string{}
	for _, w := range list {
		names[w.ID] = w.Name
	}
	out := []proto.CloudWorkspace{}
	for _, w := range list {
		own := w.ID == c.ws.ID
		if (c.limited || cc.cloud) && !own {
			continue
		}
		mode := "rw"
		if c.ro {
			mode = "ro"
		}
		if w.Exec && !c.ro && !(own && c.limited) {
			mode += " exec"
		}
		if own && c.limited {
			mode += " paths=" + strings.Join(c.scope, ",")
		}
		if w.Strict {
			mode += " strict"
		}
		home := names[w.Home]
		if w.HomeLib {
			home = "(home 库)"
		}
		out = append(out, proto.CloudWorkspace{ID: w.ID, Name: w.Name, Mode: mode, Home: home, Own: own})
	}
	return out
}

// cloudInit renders the first message of a new session for c's caller: with
// a workspace it mints a token there, read only when the caller is, and held
// to the caller's paths in its own workspace, and the message is that
// token's connection prompt and nothing else, the same text the panel gives
// for a new token (the task follows once the agent connects); without one
// there is no prompt and the task is the only message.
func (s *Server) cloudInit(c *reqCtx, ws *Workspace) cloudagent.InitFunc {
	return func(agentName, title string) (cloudagent.InitPrompt, error) {
		var ip cloudagent.InitPrompt
		if ws == nil {
			return ip, nil
		}
		t, err := s.mintCloudToken(c, ws, agentName)
		if err != nil {
			return ip, err
		}
		ip.TokenID = t.ID
		ip.Undo = func() { s.Store.DeleteToken(t.ID) }
		ip.Scope = cloudagent.LinkScope{WS: ws.ID, Paths: t.Paths, RO: t.RO, Agent: agentName}
		ip.Text, ip.Warn = s.cloudPrompt(ws, t)
		return ip, nil
	}
}

// cloudPrompt is token t's connection prompt, and a warning when it only works locally.
func (s *Server) cloudPrompt(ws *Workspace, t *Token) (string, string) {
	base, warn := s.PublicURL(), ""
	if base == "" && s.Tunnel != nil {
		base = s.Tunnel.Local()
		warn = "隧道还没就绪, 连接提示里用的是本机地址, 只有同机的 Agent 能连"
	}
	return s.tokenPromptAt(ws, t, firstOf(base, "<隧道地址还没就绪>")), warn
}

func (s *Server) mintCloudToken(c *reqCtx, ws *Workspace, agentName string) (*Token, error) {
	var paths []string
	if ws.ID == c.ws.ID {
		paths = append(paths, c.scope...)
	}
	return s.mintCloudScoped(ws, paths, c.ro, agentName)
}

// mintCloudScoped mints a cloud-<agent> temporary connection on ws held to
// paths, read only when ro.
func (s *Server) mintCloudScoped(ws *Workspace, paths []string, ro bool, agentName string) (*Token, error) {
	base := cloudLabel(agentName)
	var t *Token
	var err error
	for i := 1; i <= 20; i++ {
		label := base
		if i > 1 {
			sfx := "-" + strconv.Itoa(i)
			label = strings.TrimRight(base[:min(len(base), 32-len(sfx))], "-.") + sfx
		}
		if t, err = s.Store.AddToken(ws.ID, label); err == nil || !strings.Contains(err.Error(), "已经有") {
			break
		}
	}
	if err != nil {
		return nil, errf(proto.CodeBadRequest, "给云 Agent 建连接令牌失败: "+err.Error())
	}
	temp := true
	if err := s.Store.SetTokenKind(t.ID, &temp, nil); err != nil {
		s.Store.DeleteToken(t.ID)
		return nil, errf(proto.CodeBadRequest, "给云 Agent 的令牌标临时连接失败: "+err.Error())
	}
	t.Temp = true
	if ro || len(paths) > 0 {
		if err := s.Store.SetTokenScope(t.ID, &paths, &ro); err != nil {
			s.Store.DeleteToken(t.ID)
			return nil, errf(proto.CodeBadRequest, "给云 Agent 的令牌设只读与开放目录失败: "+err.Error())
		}
		t.Paths, t.RO = paths, ro
	}
	s.tokenEvent("created", t, ws)
	return t, nil
}

// cloudConnected tells the plugin a token authenticated: the first call with
// a token minted for a new session sends that session's task.
func (s *Server) cloudConnected(tokID string) {
	if svc, _, err := s.cloud(); err == nil {
		svc.Connected(tokID)
	}
}

// cloudSaw feeds a dispatched agent's hxoa calls to its dispatcher's view.
func (s *Server) cloudSaw(tokID, op, target string) {
	if op == "hello" || op == "cloud-status" {
		return
	}
	if svc, _, err := s.cloud(); err == nil && svc.Linked(tokID) {
		svc.NoteOp(tokID, op, target)
	}
}

// cloudCkpt tells a dispatched agent's dispatcher of its plan and steps.
func (s *Server) cloudCkpt(c *reqCtx, req *proto.CkptReq) {
	svc, _, err := s.cloud()
	if err != nil || !svc.Linked(c.tok.ID) {
		return
	}
	switch strings.TrimSpace(req.Phase) {
	case "plan":
		if req.Plan == nil {
			return
		}
		var steps []proto.CloudStep
		for _, it := range req.Plan.Items {
			steps = append(steps, proto.CloudStep{ID: it.ID, Title: it.Title})
		}
		svc.NotePlan(c.tok.ID, steps)
	case "step":
		svc.NoteStep(c.tok.ID, req.Item, req.Status, req.Decision)
	}
}
