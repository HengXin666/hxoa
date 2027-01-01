package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

const cloudUsage = `hxoa cloud gateways
hxoa cloud agents [-g 网关]
hxoa cloud sessions <账号>
hxoa cloud new <Agent|账号> [--title T] [--workspace] [--no-init] [--wait 秒] [消息]
hxoa cloud send <目标> <消息> [--wait 秒]       消息为 - 时读 stdin
hxoa cloud reply <目标> <message_id> [--wait 秒]
hxoa cloud log <目标> [-n 条]
hxoa cloud stop <目标>
目标是 Agent id (它当前的会话) 或 <账号>/<会话>; 都可加 -g 网关 与 --json`

// cloudTarget is what a command names: an agent, or an account and a session.
type cloudTarget struct {
	agent, account, session string
}

func parseCloudTarget(s string) (cloudTarget, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return cloudTarget{}, usage("要给目标: Agent id, 或 <账号>/<会话>")
	}
	if a, sess, ok := strings.Cut(s, "/"); ok {
		if a == "" || sess == "" || strings.Contains(sess, "/") {
			return cloudTarget{}, usage("目标 " + s + " 不对: 写成 <账号>/<会话>, 或只写 Agent id")
		}
		return cloudTarget{account: a, session: sess}, nil
	}
	return cloudTarget{agent: s}, nil
}

func (t cloudTarget) String() string {
	if t.agent != "" {
		return t.agent
	}
	return t.account + "/" + t.session
}

type cloudCmd struct {
	c    *config
	f    *flags
	gw   string
	json bool
}

func cmdCloud(c *config, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(cloudUsage)
		return nil
	}
	f := parse(args[1:], "g", "gw", "wait", "w", "title", "n")
	cc := &cloudCmd{c: c, f: f, gw: f.str("g", "gw"), json: f.has("json")}
	switch args[0] {
	case "gateways":
		return cc.gateways()
	case "agents":
		return cc.agents()
	case "sessions":
		return cc.sessions()
	case "new":
		return cc.newSession()
	case "send":
		return cc.send()
	case "reply":
		return cc.reply()
	case "log":
		return cc.log()
	case "stop":
		return cc.stop()
	}
	return usage("未知子命令 cloud " + args[0] + "\n" + cloudUsage)
}

func (cc *cloudCmd) q() url.Values {
	q := url.Values{}
	if cc.gw != "" {
		q.Set("gw", cc.gw)
	}
	return q
}

// get decodes into out, or prints the raw JSON with --json and returns done.
func (cc *cloudCmd) do(method, path string, q url.Values, body, out any) (bool, error) {
	var raw json.RawMessage
	if err := call(cc.c, method, path, q, body, &raw); err != nil {
		return false, err
	}
	if cc.json {
		fmt.Println(string(raw))
		return true, nil
	}
	return false, json.Unmarshal(raw, out)
}

func (cc *cloudCmd) gateways() error {
	var r struct{ Gateways []proto.CloudGateway }
	if done, err := cc.do("GET", "/v1/cloud/gateways", nil, nil, &r); done || err != nil {
		return err
	}
	if len(r.Gateways) == 0 {
		meta("还没有网关: 到面板「云 Agent」页 添加")
	}
	for _, g := range r.Gateways {
		fmt.Printf("%s\t%s\t%s\n", g.ID, g.Name, g.Base)
	}
	return nil
}

func (cc *cloudCmd) agentList() ([]proto.CloudAgent, error) {
	var r struct{ Agents []proto.CloudAgent }
	if err := call(cc.c, "GET", "/v1/cloud/agents", cc.q(), nil, &r); err != nil {
		return nil, err
	}
	return r.Agents, nil
}

func (cc *cloudCmd) agents() error {
	var r struct{ Agents []proto.CloudAgent }
	if done, err := cc.do("GET", "/v1/cloud/agents", cc.q(), nil, &r); done || err != nil {
		return err
	}
	for _, a := range r.Agents {
		at := a.Account
		if a.Session != "" {
			at += "/" + a.Session
		}
		fmt.Printf("%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, a.Name, a.Platform, at, firstNonEmpty(a.Status, "idle"), a.SessionTitle)
	}
	return nil
}

func (cc *cloudCmd) sessions() error {
	if len(cc.f.pos) < 1 {
		return usage("cloud sessions <账号>; 账号见 hxoa cloud agents 第四列")
	}
	q := cc.q()
	q.Set("account", cc.f.pos[0])
	var r struct{ Sessions []proto.CloudSession }
	if done, err := cc.do("GET", "/v1/cloud/sessions", q, nil, &r); done || err != nil {
		return err
	}
	for _, s := range r.Sessions {
		fmt.Printf("%s\t%s\t%s\n", s.ID, firstNonEmpty(s.Status, "-"), s.Title)
	}
	return nil
}

// session turns an agent target into its current account and session.
func (cc *cloudCmd) session(t cloudTarget) (cloudTarget, error) {
	if t.agent == "" {
		return t, nil
	}
	list, err := cc.agentList()
	if err != nil {
		return t, err
	}
	var ids []string
	for _, a := range list {
		if a.ID == t.agent || a.Name == t.agent {
			if a.Session == "" {
				return t, &exitErr{1, "云 Agent " + t.agent + " 现在没有打开的会话: 用 <账号>/<会话> 指定, 会话见 hxoa cloud sessions " + a.Account}
			}
			return cloudTarget{account: a.Account, session: a.Session}, nil
		}
		ids = append(ids, a.ID)
	}
	return t, &exitErr{4, "没有云 Agent " + t.agent + ", 可用的: " + strings.Join(ids, ", ")}
}

func (cc *cloudCmd) text(args []string) (string, error) {
	msg := strings.Join(args, " ")
	if msg == "-" {
		return readStdin()
	}
	return msg, nil
}

func (cc *cloudCmd) newSession() error {
	if len(cc.f.pos) < 1 {
		return usage("cloud new <Agent|账号> [--title T] [--workspace] [--no-init] [--wait 秒] [消息]")
	}
	text, err := cc.text(cc.f.pos[1:])
	if err != nil {
		return err
	}
	wait := cc.f.num(0, "wait", "w")
	req := proto.CloudNewReq{Gateway: cc.gw, Title: cc.f.str("title"), Workspace: cc.f.has("workspace"), Text: text, Wait: min(wait, proto.CloudWaitMax)}
	if cc.f.has("no-init") {
		no := false
		req.Init = &no
	}
	who := strings.TrimSpace(cc.f.pos[0])
	if who == "" || strings.Contains(who, "/") {
		return usage("cloud new 接 Agent id 或账号, 不接会话")
	}
	req.Agent = who // hxoad takes it as an account when no agent has this id
	return cc.sent("/v1/cloud/sessions", req, wait)
}

func (cc *cloudCmd) send() error {
	if len(cc.f.pos) < 2 {
		return usage("cloud send <目标> <消息> [--wait 秒]")
	}
	t, err := parseCloudTarget(cc.f.pos[0])
	if err != nil {
		return err
	}
	text, err := cc.text(cc.f.pos[1:])
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return usage("消息是空的")
	}
	wait := cc.f.num(0, "wait", "w")
	req := proto.CloudSendReq{Gateway: cc.gw, Agent: t.agent, Account: t.account, Session: t.session, Text: text, Wait: min(wait, proto.CloudWaitMax)}
	return cc.sent("/v1/cloud/send", req, wait)
}

// sent posts a send or a new session, then waits past the server's 50s by polling reply.
func (cc *cloudCmd) sent(path string, body any, wait int) error {
	start := time.Now()
	var r proto.CloudSent
	if err := call(cc.c, "POST", path, nil, body, &r); err != nil {
		return err
	}
	if r.TokenID != "" {
		meta("给云 Agent 建了连接令牌 %s, 不用时到面板删掉", r.TokenID)
	}
	target := r.Account + "/" + r.Session
	if r.MessageID == "" {
		if cc.json {
			return printJSON(r)
		}
		meta("会话 %s 已建好, 没有发消息", target)
		fmt.Println(target)
		return nil
	}
	reply := r.CloudReply
	if wait > 0 && reply.Pending {
		var err error
		reply, err = cc.waitReply(cloudTarget{account: r.Account, session: r.Session}, r.MessageID, wait-int(time.Since(start).Seconds()))
		if err != nil {
			return err
		}
	}
	r.CloudReply = reply
	if cc.json {
		if err := printJSON(r); err != nil {
			return err
		}
	} else {
		meta("会话 %s, message_id %s", target, r.MessageID)
	}
	return cc.finish(target, r.MessageID, reply, wait > 0)
}

// waitReply polls reply in rounds of at most 50s until left seconds pass.
func (cc *cloudCmd) waitReply(t cloudTarget, mid string, left int) (proto.CloudReply, error) {
	deadline := time.Now().Add(time.Duration(left) * time.Second)
	var r proto.CloudReply
	r.Pending = true
	for {
		sec := int(time.Until(deadline).Seconds())
		if sec <= 0 {
			return r, nil
		}
		q := cc.q()
		q.Set("account", t.account)
		q.Set("session", t.session)
		q.Set("message_id", mid)
		q.Set("wait", strconv.Itoa(min(sec, proto.CloudWaitMax)))
		if err := call(cc.c, "GET", "/v1/cloud/reply", q, nil, &r); err != nil {
			return r, err
		}
		if !r.Pending {
			return r, nil
		}
	}
}

// finish prints the reply; still pending after a wait is exit 5 with the message_id.
func (cc *cloudCmd) finish(target, mid string, r proto.CloudReply, waited bool) error {
	if !cc.json && r.Reply != nil {
		for _, t := range r.Reply.Tools {
			meta("工具 %s %s %s", t.Name, t.Status, t.Summary)
		}
		if !r.Pending {
			fmt.Println(r.Reply.Text)
			return nil
		}
	}
	if !r.Pending {
		return nil
	}
	if !cc.json {
		fmt.Println(mid)
	}
	next := "hxoa cloud reply " + target + " " + mid + " --wait 120"
	if waited {
		return &exitErr{5, "还没等到回复, 用 " + next + " 续等 (目标要是发这条时打印的 <账号>/<会话>)"}
	}
	meta("已发出, 还没回复; 取回复: %s", next)
	return nil
}

func (cc *cloudCmd) reply() error {
	if len(cc.f.pos) < 2 {
		return usage("cloud reply <目标> <message_id> [--wait 秒]")
	}
	t, err := parseCloudTarget(cc.f.pos[0])
	if err == nil {
		t, err = cc.session(t)
	}
	if err != nil {
		return err
	}
	mid, wait := cc.f.pos[1], cc.f.num(0, "wait", "w")
	var r proto.CloudReply
	if wait > 0 {
		r, err = cc.waitReply(t, mid, wait)
	} else {
		q := cc.q()
		q.Set("account", t.account)
		q.Set("session", t.session)
		q.Set("message_id", mid)
		err = call(cc.c, "GET", "/v1/cloud/reply", q, nil, &r)
	}
	if err != nil {
		return err
	}
	if cc.json {
		if err := printJSON(r); err != nil {
			return err
		}
	}
	return cc.finish(t.String(), mid, r, wait > 0)
}

func (cc *cloudCmd) log() error {
	if len(cc.f.pos) < 1 {
		return usage("cloud log <目标> [-n 条]")
	}
	t, err := parseCloudTarget(cc.f.pos[0])
	if err == nil {
		t, err = cc.session(t)
	}
	if err != nil {
		return err
	}
	q := cc.q()
	q.Set("account", t.account)
	q.Set("session", t.session)
	q.Set("limit", strconv.Itoa(cc.f.num(20, "n")))
	var r struct{ Messages []proto.CloudMessage }
	if done, err := cc.do("GET", "/v1/cloud/messages", q, nil, &r); done || err != nil {
		return err
	}
	for _, m := range r.Messages {
		who := "云端"
		if m.Role == "user" {
			who = "我方"
		}
		at := ""
		if m.CreatedAt > 0 {
			at = " " + time.UnixMilli(m.CreatedAt).Format("01-02 15:04")
		}
		fmt.Printf("── %s%s  %s\n%s\n", who, at, m.ID, m.Text)
		for _, tl := range m.Tools {
			fmt.Printf("  [工具 %s %s] %s\n", tl.Name, tl.Status, tl.Summary)
		}
	}
	return nil
}

func (cc *cloudCmd) stop() error {
	if len(cc.f.pos) < 1 {
		return usage("cloud stop <目标>")
	}
	t, err := parseCloudTarget(cc.f.pos[0])
	if err == nil {
		t, err = cc.session(t)
	}
	if err != nil {
		return err
	}
	var r proto.CloudStopped
	if done, err := cc.do("POST", "/v1/cloud/stop", nil, proto.CloudStopReq{Gateway: cc.gw, Account: t.account, Session: t.session}, &r); done || err != nil {
		return err
	}
	if r.Unsupported {
		return &exitErr{1, "这个 BotArk 不支持停止会话 (没有 stop 接口), 在 BotArk 里手动停"}
	}
	fmt.Println("已停止 " + t.String())
	return nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
