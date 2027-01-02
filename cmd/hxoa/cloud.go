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

const cloudUsage = execUsage + `

如果你会用 claude -p / codex exec: -p 可省, -r/--resume 与 -c/--continue 同 claude, --output-format 同 claude, --json 与 -C/--cd 同 codex exec

hxoa cloud agents | workspaces | gateways | sessions <账号|Agent>
hxoa cloud new <Agent|账号> [--title T] [--workspace <.|工作区> | --no-workspace] [--no-init] [--wait 秒] [消息]
hxoa cloud send <目标> <消息> [--wait 秒]       消息为 - 时读 stdin
hxoa cloud wait [message_id...] [--wait 秒]     等本令牌发出的回复, 默认全部, 300 秒
hxoa cloud status [目标]                         网关, 账号, 发出的消息与对方进度
hxoa cloud reply [目标] <message_id> [--wait 秒] 不给目标时按你发出的消息找会话
hxoa cloud log <目标> [-n 条] [--full] / hxoa cloud stop <目标>
hxoa cloud reconnect <目标>                      云 Agent 丢了 hxoa 登录 (容器回收) 时重发连接提示, 连上后接着做没回的消息
hxoa cloud forget <message_id>                   不再等这条的回复 (本令牌发出的, 可给 task- 替身 id)
发送默认不等: 回复到了在你下一条 hxoa 命令的提示里; ` + cloudHint + `; 都可加 -g 网关 与 --json`

// cloudHint names the two ways to write a target.
const cloudHint = "目标写 Agent id/名字 (它当前的会话) 或 <账号>/<会话>"

// cloudTarget is what a command names: an agent, or an account and a
// session; gw is the gateway it was found on, when known.
type cloudTarget struct {
	agent, account, session, gw string
}

func parseCloudTarget(s string) (cloudTarget, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return cloudTarget{}, usage("要给目标: " + cloudHint)
	}
	if a, sess, ok := strings.Cut(s, "/"); ok {
		if a == "" || sess == "" || strings.Contains(sess, "/") {
			return cloudTarget{}, usage("目标 " + s + " 不对: " + cloudHint)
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
	if args[0] == "exec" {
		return cmdCloudExec(c, args[1:])
	}
	f := parse(args[1:], "g", "gw", "wait", "w", "title", "n", "workspace")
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
	case "reconnect":
		return cc.reconnect()
	case "forget":
		return cc.forget()
	case "wait":
		return cc.wait()
	case "status":
		return cc.status()
	case "workspaces":
		return cc.workspaces()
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

// at is the query for one session: -g, else the gateway the target was found on.
func (cc *cloudCmd) at(t cloudTarget) url.Values {
	q := cc.q()
	if cc.gw == "" && t.gw != "" {
		q.Set("gw", t.gw)
	}
	if t.account != "" {
		q.Set("account", t.account)
		q.Set("session", t.session)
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

// session turns an agent target into its current account and session,
// looking on every gateway unless -g names one.
func (cc *cloudCmd) session(t cloudTarget) (cloudTarget, error) {
	if t.agent == "" {
		return t, nil
	}
	list, err := cc.agentList()
	if err != nil {
		return t, err
	}
	hits := pickAgent(list, t.agent)
	if len(hits) == 0 {
		var ids []string
		for _, a := range list {
			ids = append(ids, a.ID+" ("+a.Name+")")
		}
		return t, &exitErr{4, "没有云 Agent " + t.agent + "; " + cloudHint + "; 可用的: " + idList(ids)}
	}
	if len(hits) > 1 {
		var gws []string
		for _, a := range hits {
			gws = append(gws, a.GatewayName+" ("+a.Gateway+")")
		}
		return t, usage("云 Agent " + t.agent + " 在多条网关上: " + strings.Join(gws, ", ") + "; 加 -g 网关")
	}
	a := hits[0]
	if a.Session == "" {
		return t, &exitErr{1, "云 Agent " + t.agent + " 现在没有打开的会话: 用 <账号>/<会话> 指定, 会话见 hxoa cloud sessions " + a.Account}
	}
	return cloudTarget{account: a.Account, session: a.Session, gw: a.Gateway}, nil
}

// pickAgent is the agents key names on each gateway: id, name, else name in any case.
func pickAgent(list []proto.CloudAgent, key string) []proto.CloudAgent {
	var out []proto.CloudAgent
	for _, match := range []func(a proto.CloudAgent) bool{
		func(a proto.CloudAgent) bool { return a.ID == key },
		func(a proto.CloudAgent) bool { return a.Name == key },
		func(a proto.CloudAgent) bool { return strings.EqualFold(a.Name, key) },
	} {
		seen := map[string]bool{}
		for _, a := range list {
			if match(a) && !seen[a.Gateway] {
				seen[a.Gateway] = true
				out = append(out, a)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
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
		return usage("cloud new <Agent|账号> [--title T] [--workspace <.|工作区>] [--no-init] [--wait 秒] [消息]")
	}
	text, err := cc.text(cc.f.pos[1:])
	if err != nil {
		return err
	}
	wait := cc.f.num(0, "wait", "w")
	req := proto.CloudNewReq{Gateway: cc.gw, Title: cc.f.str("title"), Text: text, Wait: min(wait, proto.CloudWaitMax)}
	if cc.f.has("workspace") {
		ws := strings.TrimSpace(cc.f.str("workspace"))
		if ws == "" || strings.HasPrefix(ws, "-") {
			return usage("--workspace 要带值: . 是你自己的工作区, 或工作区名 / id (hxoa cloud workspaces 列出)")
		}
		req.Workspace = proto.WorkspaceSel(ws)
	}
	req.NoWorkspace = cc.f.has("no-workspace")
	if req.NoWorkspace && req.Workspace != "" {
		return usage("--workspace 和 --no-workspace 只能选一个")
	}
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
	if r.Warning != "" {
		meta("%s", r.Warning)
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
		reply, err = cc.waitReply(cloudTarget{account: r.Account, session: r.Session, gw: cc.gw}, r.MessageID, wait-int(time.Since(start).Seconds()))
		if err != nil {
			return err
		}
	}
	if reply.MessageID != "" {
		r.MessageID = reply.MessageID // the task went out while we waited
	}
	r.CloudReply = reply
	if cc.json {
		if err := printJSON(r); err != nil {
			return err
		}
	} else if reply.Connecting != 0 {
		meta("会话 %s 已发连接提示, 任务等 Agent 连上本地工作区后发出 (最多 10 分钟); message_id %s 之后也指这条任务", target, r.MessageID)
	} else {
		meta("会话 %s, message_id %s", target, r.MessageID)
	}
	return cc.finish(target, r.MessageID, reply, wait > 0)
}

// waitReply polls reply in rounds of at most 50s until left seconds pass.
func (cc *cloudCmd) waitReply(t cloudTarget, mid string, left int) (proto.CloudReply, error) {
	deadline := time.Now().Add(time.Duration(left) * time.Second)
	asked := mid
	var r proto.CloudReply
	r.Pending = true
	for {
		sec := int(time.Until(deadline).Seconds())
		if sec <= 0 {
			return r, nil
		}
		q := cc.at(t)
		q.Set("message_id", mid)
		q.Set("wait", strconv.Itoa(min(sec, proto.CloudWaitMax)))
		if err := call(cc.c, "GET", "/v1/cloud/reply", q, nil, &r); err != nil {
			return r, err
		}
		if r.MessageID != "" {
			mid = r.MessageID
		}
		if mid != asked {
			r.MessageID = mid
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
	if waited {
		return &exitErr{5, "还没等到回复, 用 hxoa cloud wait " + mid + " 续等"}
	}
	meta("已发出, 不等回复: 回复到了会在你下一条 hxoa 命令的提示里; 要等就 hxoa cloud wait %s", mid)
	return nil
}

// reply reads the reply to one message: [目标] <message_id>; without a
// target the session comes from the caller's own sent messages.
func (cc *cloudCmd) reply() error {
	var t cloudTarget
	var mid string
	var err error
	switch len(cc.f.pos) {
	case 1:
		mid = cc.f.pos[0]
		t, err = cc.sentTo(mid)
	case 2:
		mid = cc.f.pos[1]
		if t, err = parseCloudTarget(cc.f.pos[0]); err == nil {
			t, err = cc.session(t)
		}
	default:
		return usage("cloud reply [目标] <message_id> [--wait 秒]")
	}
	if err != nil {
		return err
	}
	wait := cc.f.num(0, "wait", "w")
	var r proto.CloudReply
	if wait > 0 {
		r, err = cc.waitReply(t, mid, wait)
	} else {
		q := cc.at(t)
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
	if !r.Pending {
		return cc.finish(t.String(), mid, r, false)
	}
	if !cc.json {
		meta("还没回复%s; hxoa cloud wait %s", running(r.Reply), mid)
	}
	return &exitErr{5, ""}
}

// running is " (search 进行中)" for the reply's running tools, "" when none.
func running(m *proto.CloudMessage) string {
	if m == nil {
		return ""
	}
	var names []string
	for _, t := range m.Tools {
		if t.Status == "running" {
			names = append(names, t.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " (" + strings.Join(names, ", ") + " 进行中)"
}

// sentTo is the session a message this token sent went to.
func (cc *cloudCmd) sentTo(mid string) (cloudTarget, error) {
	var st proto.CloudStatus
	if err := call(cc.c, "GET", "/v1/cloud/status", url.Values{"target": {mid}}, nil, &st); err != nil {
		return cloudTarget{}, err
	}
	for _, it := range st.Items {
		if it.MessageID == strings.TrimPrefix(mid, "hark_") {
			return cloudTarget{account: it.Account, session: it.Session, gw: it.Gateway}, nil
		}
	}
	return cloudTarget{}, &exitErr{4, "没有在跟踪 message_id " + mid + " (只认本令牌发出的): 写 hxoa cloud reply <目标> " + mid + "; " + cloudHint}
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
	if done, err := cc.do("POST", "/v1/cloud/stop", nil, proto.CloudStopReq{Gateway: firstNonEmpty(cc.gw, t.gw), Account: t.account, Session: t.session}, &r); done || err != nil {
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
