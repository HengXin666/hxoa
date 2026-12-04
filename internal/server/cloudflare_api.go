package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const cfAPI = "https://api.cloudflare.com/client/v4"

type cfClient struct {
	token string
	http  *http.Client
}

type cfResp struct {
	Success bool            `json:"success"`
	Errors  []cfErr         `json:"errors"`
	Result  json.RawMessage `json:"result"`
}

type cfErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *cfClient) do(method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, cfAPI+path, rd)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var r cfResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("Cloudflare 返回 HTTP %d", resp.StatusCode)
	}
	if !r.Success {
		var msgs []string
		for _, e := range r.Errors {
			msgs = append(msgs, fmt.Sprintf("%d %s", e.Code, e.Message))
		}
		return errors.New("Cloudflare: " + strings.Join(msgs, "; "))
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// AutoSetup creates (or reuses) a remotely-managed tunnel named
// hxoa-<hostname>, routes hostname to the agent API, points DNS at it, and
// switches hxoad to run it. The API token is used once and not stored.
// Token permissions: Account › Cloudflare Tunnel › Edit, Zone › DNS › Edit, Zone › Zone › Read.
func (m *TunnelManager) AutoSetup(apiToken, hostname string) error {
	hostname = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(hostname, "https://"), "http://")))
	hostname = strings.TrimRight(hostname, "/")
	if apiToken == "" || !strings.Contains(hostname, ".") {
		return errors.New("需要 API 令牌和完整域名, 如 oa.example.com")
	}
	c := &cfClient{token: strings.TrimSpace(apiToken), http: &http.Client{Timeout: 30 * time.Second}}

	// 1. zone: try the hostname's parents until one is a zone in this account
	type zone struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
	}
	var z *zone
	labels := strings.Split(hostname, ".")
	for i := 0; i+1 < len(labels) && z == nil; i++ {
		var zs []zone
		if err := c.do("GET", "/zones?name="+strings.Join(labels[i:], "."), nil, &zs); err != nil {
			return err
		}
		if len(zs) > 0 {
			z = &zs[0]
		}
	}
	if z == nil {
		return errors.New("这个令牌看不到 " + hostname + " 所在的域名 (需要 Zone:Read 权限, 且域名托管在 Cloudflare)")
	}
	acc := z.Account.ID
	m.logLine("域名 " + z.Name + " / 账号 " + acc)

	// 2. tunnel: reuse by name or create
	name := "hxoa-" + strings.ReplaceAll(hostname, ".", "-")
	type tunnel struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var ts []tunnel
	if err := c.do("GET", "/accounts/"+acc+"/cfd_tunnel?is_deleted=false&name="+name, nil, &ts); err != nil {
		return err
	}
	var tun tunnel
	if len(ts) > 0 {
		tun = ts[0]
		m.logLine("复用隧道 " + tun.Name)
	} else {
		if err := c.do("POST", "/accounts/"+acc+"/cfd_tunnel", map[string]any{"name": name, "config_src": "cloudflare"}, &tun); err != nil {
			return err
		}
		m.logLine("已创建隧道 " + tun.Name)
	}

	// 3. ingress: hostname -> local agent API
	ingress := map[string]any{"config": map[string]any{"ingress": []map[string]any{
		{"hostname": hostname, "service": m.target},
		{"service": "http_status:404"},
	}}}
	if err := c.do("PUT", "/accounts/"+acc+"/cfd_tunnel/"+tun.ID+"/configurations", ingress, nil); err != nil {
		return err
	}

	// 4. DNS CNAME, created or updated
	target := tun.ID + ".cfargotunnel.com"
	type rec struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Content string `json:"content"`
	}
	var recs []rec
	if err := c.do("GET", "/zones/"+z.ID+"/dns_records?name="+hostname, nil, &recs); err != nil {
		return err
	}
	body := map[string]any{"type": "CNAME", "name": hostname, "content": target, "proxied": true, "comment": "hxoa"}
	if len(recs) > 0 {
		r := recs[0]
		if r.Type != "CNAME" || !strings.HasSuffix(r.Content, ".cfargotunnel.com") {
			return errors.New(hostname + " 已有一条 " + r.Type + " 记录指向 " + r.Content + ", 为了不破坏它, 请换个子域名或先手动删除")
		}
		if err := c.do("PUT", "/zones/"+z.ID+"/dns_records/"+r.ID, body, nil); err != nil {
			return err
		}
	} else if err := c.do("POST", "/zones/"+z.ID+"/dns_records", body, nil); err != nil {
		return err
	}
	m.logLine("DNS " + hostname + " -> " + target)

	// 5. run token
	var tok string
	if err := c.do("GET", "/accounts/"+acc+"/cfd_tunnel/"+tun.ID+"/token", nil, &tok); err != nil {
		return err
	}
	cfg := m.store.Tunnel()
	cfg.Mode, cfg.Token, cfg.Hostname, cfg.TunnelID = "token", tok, hostname, tun.ID
	m.store.SetTunnel(cfg)
	m.Start()
	return nil
}

// tokenHostname is best effort: a pasted tunnel token does not say which
// hostname routes to it, so the user types it.
func (m *TunnelManager) UseToken(token, hostname string) error {
	token = strings.TrimSpace(token)
	if strings.HasPrefix(token, "cloudflared ") || strings.Contains(token, "--token") {
		if i := strings.LastIndex(token, " "); i >= 0 {
			token = token[i+1:]
		}
	}
	hostname = strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(hostname), "https://"), "http://"), "/")
	if len(token) < 40 || hostname == "" {
		return errors.New("需要隧道 token 和它对应的域名")
	}
	cfg := m.store.Tunnel()
	cfg.Mode, cfg.Token, cfg.Hostname, cfg.TunnelID = "token", token, hostname, ""
	m.store.SetTunnel(cfg)
	m.Start()
	return nil
}
