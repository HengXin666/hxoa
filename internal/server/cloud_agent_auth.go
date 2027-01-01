package server

import (
	"net"
	"net/http"
	"strings"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/proto"
)

// cloudBarred keeps a dispatched cloud agent's token (identity cloud-*, or
// one the plugin minted) off the plugin: it must not read other sessions
// or mint tokens for other workspaces.
func cloudBarred(c *reqCtx, svc *cloudagent.Service) error {
	if strings.HasPrefix(c.tok.Label, "cloud-") || svc.Linked(c.tok.ID) {
		return errf(proto.CodeDenied, "云 Agent 的连接令牌 (身份 cloud-*) 不能用云 Agent 插件: 派它的人才能调度云 Agent")
	}
	return nil
}

func cloudPath(p string) bool {
	return strings.HasPrefix(p, "/v1/cloud/") || strings.HasPrefix(p, "/a2a/")
}

// directLoopback is a request from this machine that no proxy or tunnel relayed.
func directLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback() && r.Header.Get("Cf-Connecting-Ip") == "" && r.Header.Get("X-Forwarded-For") == ""
}

// cloudNoAuth answers a plugin request whose token did not authenticate: the
// agent card for a local caller, else 401 that tells a missing token apart.
func (s *Server) cloudNoAuth(w http.ResponseWriter, r *http.Request, secret string) bool {
	if !cloudPath(r.URL.Path) {
		return false
	}
	if strings.HasSuffix(r.URL.Path, cloudagent.CardPath) && r.Method == http.MethodGet && directLoopback(r) {
		_, a, err := s.cloudOn()
		if err == nil {
			var gw, agent string
			if _, gw, agent, _, err = a2aPath(r); err == nil {
				err = s.a2aCard(w, r, a, gw, agent)
			}
		}
		if err != nil {
			writeErr(w, err)
		}
		return true
	}
	if secret == "" {
		writeJSON(w, 401, proto.Error{Error: "缺少 Bearer 令牌: 请求头带 Authorization: Bearer <hxoa 连接令牌>", Code: proto.CodeAuth})
		return true
	}
	return false
}
