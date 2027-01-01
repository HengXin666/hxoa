package server

import (
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/proto"
)

// cloudCaller is what the plugin lets a token do: a dispatched cloud agent
// (identity cloud-*, or a token the plugin minted) may dispatch in turn, but
// only into its own workspace, only on sessions it made, and MaxDepth deep.
type cloudCaller struct {
	tok   string
	cloud bool
	depth int
}

func callerOf(c *reqCtx, svc *cloudagent.Service) cloudCaller {
	d := svc.Depth(c.tok.ID)
	cloud := strings.HasPrefix(c.tok.Label, "cloud-") || d > 0
	if cloud && d == 0 {
		d = 1
	}
	return cloudCaller{tok: c.tok.ID, cloud: cloud, depth: d}
}

// mayDispatch refuses a new session past MaxDepth.
func (cc cloudCaller) mayDispatch() error {
	if cc.depth+1 > cloudagent.MaxDepth {
		return errf(proto.CodeDenied, fmt.Sprintf("派发已到第 %d 层 (上限 %d): 你这一层的云 Agent 不能再派云 Agent, 自己把活做完, 回复派你的人", cc.depth, cloudagent.MaxDepth))
	}
	return nil
}

// mayUse refuses a dispatched agent a session it did not make.
func (cc cloudCaller) mayUse(svc *cloudagent.Service, gw, account, session string) error {
	if !cc.cloud || svc.Owns(cc.tok, gw, account, session) {
		return nil
	}
	if session == "" {
		return errf(proto.CodeDenied, "云 Agent 的令牌只能发到自己开的会话: 写 <账号>/<会话>, 或 hxoa cloud exec 开新的")
	}
	return errf(proto.CodeDenied, "会话 "+firstOf(account+"/", "")+session+" 不是这个令牌开的: 云 Agent 的令牌只能用自己开的会话 (hxoa cloud status 列出)")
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
