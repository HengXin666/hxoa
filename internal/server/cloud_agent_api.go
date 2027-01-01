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
	on := func(fn func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error)) routeFn {
		return func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
			svc, _, err := s.cloudOn()
			if err != nil {
				return "", err
			}
			return fn(w, r, c, svc)
		}
	}
	method := func(r *http.Request, m string) error {
		if r.Method != m {
			return errf(proto.CodeBadRequest, "用 "+m)
		}
		return nil
	}
	h("/v1/cloud/gateways", "cloud-gateways", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
		writeJSON(w, 200, map[string]any{"gateways": svc.Gateways()})
		return "", nil
	}))
	h("/v1/cloud/agents", "cloud-agents", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
		gw := r.URL.Query().Get("gw")
		list, err := svc.Agents(r.Context(), gw)
		if err != nil {
			return gw, err
		}
		writeJSON(w, 200, map[string]any{"agents": list})
		return gw, nil
	}))
	h("/v1/cloud/sessions", "cloud-sessions", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
		if r.Method == http.MethodPost {
			return s.cloudNew(w, r, c, svc)
		}
		q := r.URL.Query()
		list, err := svc.Sessions(r.Context(), q.Get("gw"), q.Get("account"))
		if err != nil {
			return q.Get("account"), err
		}
		writeJSON(w, 200, map[string]any{"sessions": list})
		return q.Get("account"), nil
	}))
	h("/v1/cloud/send", "cloud-send", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
		if err := method(r, http.MethodPost); err != nil {
			return "", err
		}
		var req proto.CloudSendReq
		if err := decodeJSON(r, &req); err != nil {
			return "", err
		}
		out, err := svc.Send(r.Context(), req)
		if err != nil {
			return firstOf(req.Agent, req.Account), err
		}
		writeJSON(w, 200, out)
		return out.Account + "/" + out.Session, nil
	}))
	h("/v1/cloud/reply", "cloud-reply", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
		q := r.URL.Query()
		t, err := svc.Session(q.Get("gw"), q.Get("account"), q.Get("session"))
		if err != nil {
			return "", err
		}
		mid := q.Get("message_id")
		wait, _ := strconv.Atoi(q.Get("wait"))
		var o cloudagent.Outcome
		if wait > 0 {
			if strings.TrimSpace(mid) == "" {
				return "", errf(proto.CodeBadRequest, "要给 message_id")
			}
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
	h("/v1/cloud/messages", "cloud-messages", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
		q := r.URL.Query()
		t, err := svc.Session(q.Get("gw"), q.Get("account"), q.Get("session"))
		if err != nil {
			return "", err
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		list, err := svc.Messages(r.Context(), t, limit)
		if err != nil {
			return t.Session, err
		}
		writeJSON(w, 200, map[string]any{"messages": list})
		return t.Account + "/" + t.Session, nil
	}))
	h("/v1/cloud/stop", "cloud-stop", on(func(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
		if err := method(r, http.MethodPost); err != nil {
			return "", err
		}
		var req proto.CloudStopReq
		if err := decodeJSON(r, &req); err != nil {
			return "", err
		}
		t, err := svc.Session(req.Gateway, req.Account, req.Session)
		if err != nil {
			return "", err
		}
		out, err := svc.Stop(r.Context(), t)
		if err != nil {
			return t.Session, err
		}
		writeJSON(w, 200, out)
		return t.Account + "/" + t.Session, nil
	}))
	h("/a2a/", "cloud-a2a", s.cloudA2A)
}

func (s *Server) cloudNew(w http.ResponseWriter, r *http.Request, c *reqCtx, svc *cloudagent.Service) (string, error) {
	var req proto.CloudNewReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	out, err := svc.NewSession(r.Context(), req, s.cloudInit(c, req.Workspace))
	if err != nil {
		return firstOf(req.Agent, req.Account), err
	}
	writeJSON(w, 200, out)
	return out.Account + "/" + out.Session, nil
}

// cloudA2A serves /a2a/{gw}/{agent} and its agent card.
func (s *Server) cloudA2A(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	_, a, err := s.cloudOn()
	if err != nil {
		return "", err
	}
	rest := strings.TrimPrefix(r.URL.Path, "/a2a/")
	card := strings.HasSuffix(rest, cloudagent.CardPath)
	rest = strings.TrimSuffix(rest, cloudagent.CardPath)
	gw, agent, ok := strings.Cut(strings.Trim(rest, "/"), "/")
	if !ok || gw == "" || agent == "" || strings.Contains(agent, "/") {
		return rest, errf(proto.CodeNotFound, "A2A 端点是 /a2a/<网关>/<云 Agent>, 网关与云 Agent 用 hxoa cloud gateways / agents 列出")
	}
	call := cloudagent.Call{Gateway: gw, Agent: agent, URL: s.a2aBase(r) + "/a2a/" + gw + "/" + agent, Init: s.cloudInit(c, false)}
	if card {
		if r.Method != http.MethodGet {
			return rest, errf(proto.CodeBadRequest, "Agent Card 用 GET")
		}
		v, err := a.Card(r.Context(), call)
		if err != nil {
			return rest, err
		}
		writeJSON(w, 200, v)
		return rest, nil
	}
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
