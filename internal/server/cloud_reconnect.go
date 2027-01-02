package server

import (
	"net/http"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/proto"
)

// cloudReprompt renders a linked token's connection prompt again: the same
// token while it exists and is not due for recycling, else a new one on the
// same workspace with the same paths and read only.
func (s *Server) cloudReprompt(tokenID string, sc cloudagent.LinkScope) (cloudagent.InitPrompt, error) {
	var ip cloudagent.InitPrompt
	if t, ws := s.Store.TokenByID(tokenID); t != nil && ws != nil {
		if at := s.Store.recycleAt(t); at == nil || time.Now().Before(*at) {
			ip.TokenID = t.ID
			ip.Text, ip.Warn = s.cloudPrompt(ws, t)
			return ip, nil
		}
	}
	if sc.WS == "" {
		return ip, errf(proto.CodeNotFound, "令牌 "+tokenID+" 已删, 也没记下它的工作区, 重接不了: 用 hxoa cloud new 开新会话")
	}
	ws := s.Store.Workspace(sc.WS)
	if ws == nil {
		return ip, errf(proto.CodeNotFound, "令牌 "+tokenID+" 的工作区 "+sc.WS+" 已删, 重接不了")
	}
	t, err := s.mintCloudScoped(ws, sc.Paths, sc.RO, sc.Agent)
	if err != nil {
		return ip, err
	}
	ip.TokenID = t.ID
	ip.Undo = func() { s.Store.DeleteToken(t.ID) }
	ip.Scope = cloudagent.LinkScope{WS: ws.ID, Paths: t.Paths, RO: t.RO, Agent: sc.Agent}
	ip.Text, ip.Warn = s.cloudPrompt(ws, t)
	return ip, nil
}

// cloudReconnect serves POST /v1/cloud/reconnect: the same targets and checks as send.
func (s *Server) cloudReconnect(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
	if r.Method != http.MethodPost {
		return "", errf(proto.CodeBadRequest, "用 POST")
	}
	var req proto.CloudReconnectReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	if err := cc.mayUse(svc, req.Gateway, req.Account, req.Session); err != nil {
		return req.Session, err
	}
	t, err := svc.ReconnectTarget(r.Context(), req)
	if err != nil {
		return firstOf(req.Agent, req.Account), err
	}
	if err := cc.mayUse(svc, t.Gateway.ID, t.Account, t.Session); err != nil {
		return t.Session, err
	}
	out, err := svc.Reconnect(r.Context(), t, c.tok.ID, false)
	if err != nil {
		return t.Account + "/" + t.Session, err
	}
	writeJSON(w, 200, out)
	return t.Account + "/" + t.Session, nil
}

// cloudReconnectAdmin serves the panel's POST /api/cloud-agent/reconnect {gateway, account, session}.
func (s *Server) cloudReconnectAdmin(mux *http.ServeMux, fail func(http.ResponseWriter, error)) {
	mux.HandleFunc("POST /api/cloud-agent/reconnect", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloudOn()
		if err != nil {
			fail(w, err)
			return
		}
		var in struct {
			Gateway string `json:"gateway"`
			Account string `json:"account"`
			Session string `json:"session"`
		}
		if decodeJSON(r, &in) != nil {
			fail(w, errf(proto.CodeBadRequest, "要给 {\"gateway\", \"account\", \"session\"}"))
			return
		}
		t, err := svc.ReconnectTarget(r.Context(), proto.CloudReconnectReq{Gateway: in.Gateway, Account: in.Account, Session: in.Session})
		if err == nil {
			var out proto.CloudReconnected
			if out, err = svc.Reconnect(r.Context(), t, "", false); err == nil {
				s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "reconnect " + t.Account + "/" + t.Session, OK: true})
				writeJSON(w, 200, out)
				return
			}
		}
		fail(w, err)
	})
}

// reconnectState is the automatic reconnect setting as the panel shows it, in minutes.
func reconnectState(svc *cloudagent.Service) map[string]any {
	after, cool := svc.Store.ReconnectTimes()
	return map[string]any{"reconnect_after_min": int(after / time.Minute), "reconnect_cooldown_min": int(cool / time.Minute)}
}
