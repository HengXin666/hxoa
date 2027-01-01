package cloudagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Timeout bounds one call to BotArk.
const Timeout = 20 * time.Second

const apiPrefix = "/api/v1"

// Error is an answer for the caller: an HTTP status and a code.
type Error struct {
	Status   int
	Code     string
	Msg      string
	Upstream string // BotArk's own error code, when it answered one
	HTTP     int    // the status BotArk (or the gateway in front of it) answered
	noAnswer bool   // the call got no answer at all
}

func (e *Error) Error() string { return e.Msg }

// HTTPStatus is the status the reply carries.
func (e *Error) HTTPStatus() int { return e.Status }

// ErrCode is the code the reply carries.
func (e *Error) ErrCode() string { return e.Code }

func notFound(msg string) *Error   { return &Error{Status: 404, Code: proto.CodeNotFound, Msg: msg} }
func badRequest(msg string) *Error { return &Error{Status: 400, Code: proto.CodeBadRequest, Msg: msg} }

// passed are BotArk statuses relayed as they are; others become 502.
var passed = map[int]bool{400: true, 401: true, 403: true, 404: true, 409: true, 429: true}

// Client talks to one gateway.
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

func (g Gateway) client(hc *http.Client) *Client {
	return &Client{Base: g.Base, Token: g.Token, HTTP: hc}
}

type obj = map[string]any

// GetRetries are the waits before each extra try of a GET that met a gateway
// error or no answer; POSTs are never sent twice, since the first may have
// created a session or sent a message. Tests shorten them.
var GetRetries = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

// gatewayStatus is a status the gateway in front of BotArk (Cloudflare)
// answers when BotArk itself did not: bad gateway, unavailable, timeouts.
func gatewayStatus(code int) bool {
	return code == 502 || code == 503 || code == 504 || code >= 520 && code <= 530
}

// Gateway reports an error from the gateway in front of BotArk, or no answer at all.
func (e *Error) Gateway() bool { return e.Upstream == "" && (e.noAnswer || gatewayStatus(e.HTTP)) }

// do calls BotArk and decodes its JSON; a failure never carries the token.
// A GET that meets a gateway error or no answer is tried again, per GetRetries.
func (c *Client) do(ctx context.Context, method, path string, body any) (obj, error) {
	for i := 0; ; i++ {
		out, err := c.do1(ctx, method, path, body)
		e, ok := err.(*Error)
		if err == nil || method != http.MethodGet || !ok || !e.Gateway() || i >= len(GetRetries) || ctx.Err() != nil {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, err
		case <-time.After(GetRetries[i]):
		}
	}
}

func (c *Client) do1(ctx context.Context, method, path string, body any) (obj, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.Base+apiPrefix+path, rd)
	if err != nil {
		return nil, &Error{Status: 502, Code: proto.CodeCloudAgent, Msg: "请求云端失败: " + err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, &Error{Status: 502, Code: proto.CodeCloudAgent, noAnswer: true, Msg: "连不上云端: " + strings.ReplaceAll(err.Error(), c.Token, "***")}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	var out obj
	jerr := json.Unmarshal(raw, &out)
	if resp.StatusCode < 300 && jerr == nil && out["ok"] != false {
		return out, nil
	}
	e := &Error{Status: 502, Code: proto.CodeCloudAgent, HTTP: resp.StatusCode}
	msg := ""
	if eo, ok := out["error"].(map[string]any); ok {
		msg, e.Upstream = str(eo["message"]), str(eo["code"])
	} else if s := str(out["error"]); s != "" {
		msg = s
	}
	if passed[resp.StatusCode] {
		e.Status = resp.StatusCode
	}
	e.Msg = fmt.Sprintf("云端接口返回 %d", resp.StatusCode)
	if msg != "" {
		e.Msg += ": " + msg
	} else if jerr != nil && gatewayStatus(resp.StatusCode) {
		// not BotArk's JSON: the gateway in front of it (Cloudflare "error code: 502") answered
		e.Msg = fmt.Sprintf("BotArk 前面的网关返回 HTTP %d", resp.StatusCode)
		if t := strings.TrimSpace(string(raw)); t != "" && len(t) <= 80 && !strings.Contains(t, "<") {
			e.Msg += " (" + t + ")"
		}
	}
	if resp.StatusCode < 300 {
		e.Msg = "云端回复不是预期的 JSON"
	}
	return nil, e
}

func esc(s string) string { return url.PathEscape(s) }

// Health reads /health; version is "" when BotArk gives none.
func (c *Client) Health(ctx context.Context) (string, error) {
	out, err := c.do(ctx, "GET", "/health", nil)
	if err != nil {
		return "", err
	}
	return str(out["version"]), nil
}

// Workspace reads /workspace: bots, accounts and groups; it proves the token is valid.
func (c *Client) Workspace(ctx context.Context) (obj, error) {
	out, err := c.do(ctx, "GET", "/workspace", nil)
	if err != nil {
		return nil, err
	}
	return asObj(out["workspace"]), nil
}

// Groups reads /workspace/groups.
func (c *Client) Groups(ctx context.Context) ([]obj, error) {
	out, err := c.do(ctx, "GET", "/workspace/groups", nil)
	if err != nil {
		return nil, err
	}
	return objs(out["groups"]), nil
}

// Quota reads /quota: one row per account, {accountId, quota} or {accountId, error}.
func (c *Client) Quota(ctx context.Context) ([]obj, error) {
	out, err := c.do(ctx, "GET", "/quota", nil)
	if err != nil {
		return nil, err
	}
	return objs(out["quotas"]), nil
}

// AccountQuota reads one account's /accounts/{id}/quota answer.
func (c *Client) AccountQuota(ctx context.Context, account string) (any, error) {
	out, err := c.do(ctx, "GET", "/accounts/"+esc(account)+"/quota", nil)
	if err != nil {
		return nil, err
	}
	return out["quota"], nil
}

// Bots lists the raw bots.
func (c *Client) Bots(ctx context.Context) ([]obj, error) {
	out, err := c.do(ctx, "GET", "/bots", nil)
	if err != nil {
		return nil, err
	}
	return objs(out["bots"]), nil
}

// Projects lists an account's sessions.
func (c *Client) Projects(ctx context.Context, account string) ([]obj, error) {
	out, err := c.do(ctx, "GET", "/accounts/"+esc(account)+"/projects", nil)
	if err != nil {
		return nil, err
	}
	return objs(out["projects"]), nil
}

// CreateProject opens a session and returns its id.
func (c *Client) CreateProject(ctx context.Context, account, title string) (string, error) {
	body := obj{}
	if title != "" {
		body["title"] = title
	}
	out, err := c.do(ctx, "POST", "/accounts/"+esc(account)+"/projects", body)
	if err != nil {
		return "", err
	}
	id := str(asObj(out["project"])["id"])
	if id == "" {
		return "", &Error{Status: 502, Code: proto.CodeCloudAgent, Msg: "云端新建会话没有返回 id"}
	}
	return id, nil
}

// Messages reads the newest limit messages of a session.
func (c *Client) Messages(ctx context.Context, account, session string, limit int) ([]obj, error) {
	out, err := c.do(ctx, "GET", "/accounts/"+esc(account)+"/projects/"+esc(session)+"/messages?limit="+strconv.Itoa(limit), nil)
	if err != nil {
		return nil, err
	}
	return objs(out["messages"]), nil
}

// sent is what BotArk answers a send with.
type sent struct{ account, session, messageID string }

func sentOf(out obj, account, session string) sent {
	s := sent{account: str(out["accountId"]), session: str(out["projectId"]), messageID: str(out["messageId"])}
	if s.account == "" {
		s.account = account
	}
	if s.session == "" {
		s.session = session
	}
	return s
}

// PostProject sends text to a session of an account.
func (c *Client) PostProject(ctx context.Context, account, session, text string) (sent, error) {
	out, err := c.do(ctx, "POST", "/accounts/"+esc(account)+"/projects/"+esc(session)+"/messages", obj{"text": text})
	if err != nil {
		return sent{}, err
	}
	return sentOf(out, account, session), nil
}

// PostBot sends text to a bot, to session or else its current one.
func (c *Client) PostBot(ctx context.Context, bot, session, text string) (sent, error) {
	body := obj{"text": text}
	if session != "" {
		body["projectId"] = session
	}
	out, err := c.do(ctx, "POST", "/bots/"+esc(bot)+"/messages", body)
	if err != nil {
		return sent{}, err
	}
	return sentOf(out, "", session), nil
}

// Stop asks BotArk to stop a session's turn; ok false means it has no such route.
func (c *Client) Stop(ctx context.Context, account, session string) (bool, error) {
	_, err := c.do(ctx, "POST", "/accounts/"+esc(account)+"/projects/"+esc(session)+"/stop", obj{})
	if e, ok := err.(*Error); ok && unsupported(e) {
		return false, nil
	}
	return err == nil, err
}

// unsupported is BotArk's answer to a route it does not have.
func unsupported(e *Error) bool {
	return e.Status == 404 && (e.Upstream == "not_found" || e.Upstream == "") || strings.Contains(e.Msg, "返回 405") || strings.Contains(e.Msg, "返回 501")
}

func str(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func asObj(v any) obj {
	o, _ := v.(map[string]any)
	if o == nil {
		return obj{}
	}
	return o
}

func objs(v any) []obj {
	a, _ := v.([]any)
	out := make([]obj, 0, len(a))
	for _, x := range a {
		if o, ok := x.(map[string]any); ok {
			out = append(out, o)
		}
	}
	return out
}
