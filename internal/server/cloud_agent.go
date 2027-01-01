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
			s.cloudAg.a2a = &cloudagent.A2A{Svc: s.cloudAg.svc}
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
		writeJSON(w, 200, map[string]any{"ok": true, "enabled": svc.Enabled(), "gateways": svc.Status(r.Context(), r.URL.Query().Get("health") == "1")})
	}
	mux.HandleFunc("GET /api/cloud-agent", state)
	mux.HandleFunc("PUT /api/cloud-agent", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Enabled == nil {
			fail(w, errf(proto.CodeBadRequest, "要给 {\"enabled\": true|false}"))
			return
		}
		if err := svc.Store.SetEnabled(*in.Enabled); err != nil {
			fail(w, err)
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "enabled=" + strconv.FormatBool(*in.Enabled), OK: true})
		state(w, r)
	})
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

// cloudInit renders the cloud section for c's caller; with workspace it mints a
// token for the caller's own workspace, copying its read only flag and paths.
func (s *Server) cloudInit(c *reqCtx, workspace bool) cloudagent.InitFunc {
	return func(agentName, title string) (cloudagent.InitPrompt, error) {
		var ip cloudagent.InitPrompt
		connect := ""
		if workspace {
			t, err := s.mintCloudToken(c, agentName)
			if err != nil {
				return ip, err
			}
			ip.TokenID = t.ID
			ip.Undo = func() { s.Store.DeleteToken(t.ID) }
			connect = s.Prompt(c.ws, t)
		}
		ip.Text = cloudPrompt(s.promptTemplates()["cloud"], map[string]string{"agent_name": agentName, "session_title": firstOf(title, "未命名"), "connect": connect})
		return ip, nil
	}
}

func (s *Server) mintCloudToken(c *reqCtx, agentName string) (*Token, error) {
	base := cloudLabel(agentName)
	var t *Token
	var err error
	for i := 1; i <= 20; i++ {
		label := base
		if i > 1 {
			sfx := "-" + strconv.Itoa(i)
			label = strings.TrimRight(base[:min(len(base), 32-len(sfx))], "-.") + sfx
		}
		if t, err = s.Store.AddToken(c.ws.ID, label); err == nil || !strings.Contains(err.Error(), "已经有") {
			break
		}
	}
	if err != nil {
		return nil, errf(proto.CodeBadRequest, "给云 Agent 建连接令牌失败: "+err.Error())
	}
	if c.tok.RO || len(c.tok.Paths) > 0 {
		paths, ro := append([]string(nil), c.tok.Paths...), c.tok.RO
		if err := s.Store.SetTokenScope(t.ID, &paths, &ro); err != nil {
			s.Store.DeleteToken(t.ID)
			return nil, errf(proto.CodeBadRequest, "给云 Agent 的令牌设只读与开放目录失败: "+err.Error())
		}
		t.Paths, t.RO = paths, ro
	}
	s.tokenEvent("created", t, c.ws)
	return t, nil
}
