package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type CheckStep struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	MS     int64  `json:"ms,omitempty"`
}

// probeClient opens a new connection per probe like a hxoa client process does;
// a pooled one left idle between probes is often already cut by a proxy on the path.
var probeClient = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	return &http.Client{Transport: t}
}()

// probeHello fetches url as the hxoa client would and returns status, body head and latency.
func probeHello(ctx context.Context, url string) (int, string, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set("User-Agent", "hxoa/2") // the client's UA; some zones block others
	req.Header.Set("Cache-Control", "no-cache")
	t0 := time.Now()
	r, err := probeClient.Do(req)
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		return 0, "", ms, err
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	return r.StatusCode, string(b), ms, nil
}

// isAgent: a healthy agent answers /v1/hello without a token with 401 and code "auth".
func isAgent(code int, body string) bool {
	return code == 401 && strings.Contains(body, `"code"`) && strings.Contains(body, "令牌")
}

// Check verifies the path an AI client takes: the local agent API, then
// the public URL end to end.
func (m *TunnelManager) Check(ctx context.Context, public string) []CheckStep {
	steps := []CheckStep{}
	code, body, ms, err := probeHello(ctx, m.target+"/v1/hello")
	switch {
	case err != nil:
		return append(steps, CheckStep{Name: "本机 agent", Detail: "连不上 " + m.target + ": " + shortErr(err)})
	case !isAgent(code, body):
		return append(steps, CheckStep{Name: "本机 agent", Detail: fmt.Sprintf("%s 返回 %d, 不像 hxoad", m.target, code)})
	}
	steps = append(steps, CheckStep{Name: "本机 agent", OK: true, Detail: m.target + " 正常", MS: ms})
	if public == "" {
		return append(steps, CheckStep{Name: "公网地址", Detail: "还没有公网地址, 先开启隧道或配置固定域名"})
	}
	s := m.probePublic(ctx, public)
	m.reach.Record(m.via(), s)
	return append(steps, s)
}

// probePublic checks that public reaches this hxoad, explaining failures in one sentence.
func (m *TunnelManager) probePublic(ctx context.Context, public string) CheckStep {
	code, body, ms, err := probeHello(ctx, strings.TrimRight(public, "/")+"/v1/hello")
	s := CheckStep{Name: "公网访问", MS: ms}
	switch {
	case err != nil:
		s.Detail = "访问 " + public + " 失败: " + shortErr(err)
	case isAgent(code, body):
		s.OK, s.Detail = true, "从公网能连到这台 hxoad"
	case code == 530 || strings.Contains(body, "1033"):
		s.Detail = "Cloudflare 找不到在线的隧道 (530/1033): cloudflared 没连上或已退出"
	case code == 404 && strings.Contains(body, "ngrok"):
		s.Detail = "ngrok 上没有这个地址的在线会话 (404)"
	case code == 404:
		s.Detail = "域名通了, 但 /v1/ 没转到 agent (" + strings.TrimPrefix(m.target, "http://") + ")"
	case code == 403 && (strings.Contains(body, "Just a moment") || strings.Contains(body, "challenge-platform")):
		s.Detail = "被 Cloudflare 质询拦截 (403): 关闭该域名的 Bot Fight 模式, 或在安全事件里找到拦截规则给 /v1/ 加跳过"
	case code == 403:
		s.Detail = "被防火墙或 WAF 拦截 (403), 给 hxoa 客户端放行 /v1/"
	case code == 502 || code == 503 || code == 504:
		s.Detail = fmt.Sprintf("反代或隧道连不上本机 agent (%d)", code)
	default:
		s.Detail = fmt.Sprintf("返回 %d, 不是 hxoad", code)
	}
	return s
}
