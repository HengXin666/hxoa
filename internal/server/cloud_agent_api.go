package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/proto"
)

type routeFn = func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error)

// cloudAgentRoutes register /v1/cloud/* and /a2a/ behind the hxoa token.
func (s *Server) cloudAgentRoutes(h func(path, op string, fn routeFn)) {
	on := func(fn func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error)) routeFn {
		return func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
			svc, _, err := s.cloudOn()
			if err != nil {
				return "", err
			}
			return fn(w, r, c, svc, callerOf(c, svc))
		}
	}
	method := func(r *http.Request, m string) error {
		if r.Method != m {
			return errf(proto.CodeBadRequest, "用 "+m)
		}
		return nil
	}
	h("/v1/cloud/gateways", "cloud-gateways", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		writeJSON(w, 200, map[string]any{"gateways": svc.Gateways()})
		return "", nil
	}))
	h("/v1/cloud/agents", "cloud-agents", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		gw := r.URL.Query().Get("gw")
		list, err := svc.Agents(r.Context(), gw)
		if err != nil {
			return gw, err
		}
		writeJSON(w, 200, map[string]any{"agents": list})
		return gw, nil
	}))
	h("/v1/cloud/sessions", "cloud-sessions", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		if r.Method == http.MethodPost {
			return s.cloudNew(w, r, c, svc, cc)
		}
		q := r.URL.Query()
		list, err := svc.Sessions(r.Context(), q.Get("gw"), q.Get("account"))
		if err != nil {
			return q.Get("account"), err
		}
		if cc.cloud {
			mine := list[:0]
			for _, x := range list {
				if svc.Owns(cc.tok, q.Get("gw"), "", x.ID) {
					mine = append(mine, x)
				}
			}
			list = mine
		}
		writeJSON(w, 200, map[string]any{"sessions": list})
		return q.Get("account"), nil
	}))
	h("/v1/cloud/send", "cloud-send", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		if err := method(r, http.MethodPost); err != nil {
			return "", err
		}
		var req proto.CloudSendReq
		if err := decodeJSON(r, &req); err != nil {
			return "", err
		}
		if err := cc.mayUse(svc, req.Gateway, req.Account, req.Session); err != nil {
			return req.Session, err
		}
		out, err := svc.Send(r.Context(), req, c.tok.ID)
		if err != nil {
			return firstOf(req.Agent, req.Account), err
		}
		writeJSON(w, 200, out)
		return out.Account + "/" + out.Session, nil
	}))
	h("/v1/cloud/reconnect", "cloud-reconnect", on(s.cloudReconnect))
	h("/v1/cloud/reply", "cloud-reply", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		q := r.URL.Query()
		t, err := svc.Session(r.Context(), q.Get("gw"), q.Get("account"), q.Get("session"))
		if err != nil {
			return "", err
		}
		mid := q.Get("message_id")
		if err := cc.mayUse(svc, t.Gateway.ID, t.Account, t.Session); err != nil {
			return mid, err
		}
		if err := svc.CheckReply(r.Context(), c.tok.ID, t, mid); err != nil {
			return mid, err
		}
		wait, _ := strconv.Atoi(q.Get("wait"))
		if q.Has("changed") {
			out, err := svc.Changed(r.Context(), c.tok.ID, t, mid, q.Get("changed"), cloudagent.WaitFor(wait))
			if err != nil {
				return mid, err
			}
			writeJSON(w, 200, out)
			return mid, nil
		}
		var o cloudagent.Outcome
		if wait > 0 {
			o, err = svc.Wait(r.Context(), t, mid, cloudagent.WaitFor(wait), true)
		} else {
			o, err = svc.Reply(r.Context(), t, mid)
		}
		if err != nil {
			return mid, err
		}
		writeJSON(w, 200, o.Wire())
		return mid, nil
	}))
	h("/v1/cloud/messages", "cloud-messages", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		q := r.URL.Query()
		t, err := svc.Session(r.Context(), q.Get("gw"), q.Get("account"), q.Get("session"))
		if err != nil {
			return "", err
		}
		if err := cc.mayUse(svc, t.Gateway.ID, t.Account, t.Session); err != nil {
			return t.Session, err
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		list, err := svc.Messages(r.Context(), t, limit)
		if err != nil {
			return t.Session, err
		}
		writeJSON(w, 200, map[string]any{"messages": list})
		return t.Account + "/" + t.Session, nil
	}))
	h("/v1/cloud/stop", "cloud-stop", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		if err := method(r, http.MethodPost); err != nil {
			return "", err
		}
		var req proto.CloudStopReq
		if err := decodeJSON(r, &req); err != nil {
			return "", err
		}
		t, err := svc.Session(r.Context(), req.Gateway, req.Account, req.Session)
		if err != nil {
			return "", err
		}
		if err := cc.mayUse(svc, t.Gateway.ID, t.Account, t.Session); err != nil {
			return t.Session, err
		}
		out, err := svc.Stop(r.Context(), t)
		if err != nil {
			return t.Session, err
		}
		writeJSON(w, 200, out)
		return t.Account + "/" + t.Session, nil
	}))
	h("/v1/cloud/wait", "cloud-wait", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		q := r.URL.Query()
		var ids []string
		for _, id := range strings.Split(q.Get("ids"), ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		wait, _ := strconv.Atoi(q.Get("wait"))
		out, err := svc.WaitItems(r.Context(), c.tok.ID, ids, cloudagent.WaitFor(wait))
		if err != nil {
			return q.Get("ids"), err
		}
		writeJSON(w, 200, out)
		return q.Get("ids"), nil
	}))
	h("/v1/cloud/forget", "cloud-forget", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		if err := method(r, http.MethodPost); err != nil {
			return "", err
		}
		var req proto.CloudForgetReq
		if err := decodeJSON(r, &req); err != nil {
			return "", err
		}
		it, err := svc.Forget(c.tok.ID, req.MessageID)
		if err != nil {
			return req.MessageID, err
		}
		writeJSON(w, 200, it)
		return req.MessageID, nil
	}))
	h("/v1/cloud/status", "cloud-status", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		t := r.URL.Query().Get("target")
		writeJSON(w, 200, svc.Status(r.Context(), c.tok.ID, t))
		return t, nil
	}))
	h("/v1/cloud/workspaces", "cloud-workspaces", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
		writeJSON(w, 200, map[string]any{"workspaces": s.cloudWorkspaces(c, cc)})
		return "", nil
	}))
	h("/a2a/", "cloud-a2a", s.cloudA2A)
}

func (s *Server) cloudNew(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service, cc cloudCaller) (string, error) {
	var req proto.CloudNewReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	if err := cc.mayDispatch(); err != nil {
		return firstOf(req.Agent, req.Account), err
	}
	req.Workspace = req.Workspace.Effective(req.NoWorkspace, req.Init == nil || *req.Init)
	ws, err := s.cloudWorkspace(c, cc, req.Workspace)
	if err != nil {
		return string(req.Workspace), err
	}
	out, err := svc.NewSession(r.Context(), req, s.cloudInit(c, ws), c.tok.ID)
	if err != nil {
		return firstOf(req.Agent, req.Account), err
	}
	writeJSON(w, 200, out)
	return out.Account + "/" + out.Session, nil
}

// cloudA2A serves /a2a/{gw}/{agent} and its agent card.
func (s *Server) cloudA2A(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	svc, a, err := s.cloudOn()
	if err != nil {
		return "", err
	}
	cc := callerOf(c, svc)
	rest, gw, agent, card, err := a2aPath(r)
	if err != nil {
		return rest, err
	}
	if card {
		return rest, s.a2aCard(w, r, a, gw, agent)
	}
	call := cloudagent.Call{Gateway: gw, Agent: agent, Tok: c.tok.ID, URL: s.a2aBase(r) + "/a2a/" + gw + "/" + agent, Init: func(sel proto.WorkspaceSel) cloudagent.InitFunc {
		ws, err := s.cloudWorkspace(c, cc, sel)
		if err != nil {
			return func(string, string) (cloudagent.InitPrompt, error) { return cloudagent.InitPrompt{}, err }
		}
		return s.cloudInit(c, ws)
	}, MayNew: cc.mayDispatch, MayUse: func(gw, session string) error { return cc.mayUse(svc, gw, "", session) }}
	if r.Method != http.MethodPost {
		return rest, errf(proto.CodeBadRequest, "A2A 用 POST JSON-RPC; Agent Card 在 "+call.URL+cloudagent.CardPath)
	}
	if c.mw != nil {
		call.Stream = c.mw.streamed
		call.Out = func(b []byte) []byte {
			if out, ok := c.mask.mapReplyJSON(b, map[int]bool{}); ok {
				return out
			}
			return b
		}
	}
	a.Serve(w, r, call)
	return rest, nil
}

// a2aPath splits /a2a/{gw}/{agent}[/.well-known/agent-card.json].
func a2aPath(r *http.Request) (rest, gw, agent string, card bool, err error) {
	rest = strings.TrimPrefix(r.URL.Path, "/a2a/")
	card = strings.HasSuffix(rest, cloudagent.CardPath)
	rest = strings.TrimSuffix(rest, cloudagent.CardPath)
	gw, agent, ok := strings.Cut(strings.Trim(rest, "/"), "/")
	if !ok || gw == "" || agent == "" || strings.Contains(agent, "/") {
		return rest, "", "", false, errf(proto.CodeNotFound, "A2A 端点是 /a2a/<网关>/<云 Agent>, 网关与云 Agent 用 hxoa cloud gateways / agents 列出")
	}
	return rest, gw, agent, card, nil
}

// a2aCard answers the agent card.
func (s *Server) a2aCard(w http.ResponseWriter, r *http.Request, a *cloudagent.A2A, gw, agent string) error {
	if r.Method != http.MethodGet {
		return errf(proto.CodeBadRequest, "Agent Card 用 GET")
	}
	v, err := a.Card(r.Context(), cloudagent.Call{Gateway: gw, Agent: agent, URL: s.a2aBase(r) + "/a2a/" + gw + "/" + agent})
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
}

// a2aBase is the address agents reach hxoad at: the tunnel, else this request's host.
func (s *Server) a2aBase(r *http.Request) string {
	if u := s.PublicURL(); u != "" {
		return strings.TrimRight(u, "/")
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
