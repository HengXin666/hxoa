package main

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

const execUsage = `hxoa cloud exec [-a Agent] [-r <会话> | -c] [-C <.|工作区> | --no-workspace] [--title T]
                [--output-format text|json|stream-json | --json] [--timeout 秒] [--bg] "<提示词>"
提示词为 - 或省略且有管道输入时读 stdin; 等到这一回合结束, 回复打到 stdout, 进度打到 stderr
退出码: 0 完成, 1 出错, 2 用法, 5 超时 (默认 1800 秒)`

// execOpts is the flag set of cloud exec, named like claude -p and codex exec.
type execOpts struct {
	agent, resume, ws, title, format string
	cont, noWS, bg                   bool
	timeout                          int
	prompt                           string
}

// parseExec reads exec's flags; the prompt comes from the rest or stdin.
func parseExec(args []string, stdin func() (string, bool, error)) (execOpts, *flags, error) {
	f := parse(args, "a", "agent", "r", "resume", "C", "cd", "workspace", "title", "output-format", "timeout", "g", "gw")
	o := execOpts{agent: f.str("a", "agent"), resume: strings.TrimSpace(f.str("r", "resume")), title: f.str("title"),
		format: firstNonEmpty(f.str("output-format"), "text"), cont: f.has("c", "continue"), noWS: f.has("no-workspace"),
		bg: f.has("bg"), timeout: f.num(1800, "timeout")}
	bad := func(msg string) (execOpts, *flags, error) { return o, f, usage(msg + "\n" + execUsage) }
	if f.has("json") {
		if f.has("output-format") && o.format != "stream-json" {
			return bad("--json 就是 --output-format stream-json, 两个别一起给")
		}
		o.format = "stream-json"
	}
	switch o.format {
	case "text", "json", "stream-json":
	default:
		return bad("--output-format 只有 text, json, stream-json")
	}
	if f.has("r", "resume") && o.resume == "" {
		return bad("-r / --resume 要带会话: <账号>/<会话> 或会话 id")
	}
	if o.resume != "" && o.cont {
		return bad("-r 和 -c 只能选一个")
	}
	if f.has("C", "cd", "workspace") {
		o.ws = strings.TrimSpace(f.str("C", "cd", "workspace"))
		if o.ws == "" || strings.HasPrefix(o.ws, "-") {
			return bad("-C 要带值: . 是你自己的工作区, 或工作区名 / id (hxoa cloud workspaces 列出)")
		}
	}
	if (o.ws != "" || o.noWS) && (o.resume != "" || o.cont) {
		return bad("-C / --no-workspace 只用于新会话, 接着已有会话时去掉")
	}
	if o.ws != "" && o.noWS {
		return bad("-C 和 --no-workspace 只能选一个")
	}
	if o.timeout <= 0 {
		return bad("--timeout 要是正的秒数")
	}
	o.prompt = strings.Join(f.pos, " ")
	if o.prompt == "-" || o.prompt == "" {
		text, piped, err := stdin()
		if err != nil {
			return o, f, err
		}
		if o.prompt == "-" || piped {
			o.prompt = text
		}
	}
	if strings.TrimSpace(o.prompt) == "" {
		return bad("要给提示词")
	}
	return o, f, nil
}

// pipedStdin reads stdin when it is not a terminal.
func pipedStdin() (string, bool, error) {
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		return "", false, nil
	}
	s, err := readStdin()
	return s, true, err
}

func cmdCloudExec(c *config, args []string) error {
	o, f, err := parseExec(args, pipedStdin)
	if err != nil {
		return err
	}
	cc := &cloudCmd{c: c, f: f, gw: f.str("g", "gw")}
	return cc.exec(o)
}

// exec sends the prompt to a new or resumed session, then follows the turn
// through hxoad's cache until it ends.
func (cc *cloudCmd) exec(o execOpts) error {
	start := time.Now()
	t, name, err := cc.execTarget(o)
	if err != nil {
		return err
	}
	var r proto.CloudSent
	if t.account != "" {
		err = call(cc.c, "POST", "/v1/cloud/send", nil, proto.CloudSendReq{Gateway: firstNonEmpty(cc.gw, t.gw), Account: t.account, Session: t.session, Text: o.prompt}, &r)
	} else {
		req := proto.CloudNewReq{Gateway: firstNonEmpty(cc.gw, t.gw), Agent: t.agent, Title: o.title, Text: o.prompt, Workspace: proto.WorkspaceSel(o.ws), NoWorkspace: o.noWS}
		err = call(cc.c, "POST", "/v1/cloud/sessions", nil, req, &r)
	}
	if err != nil {
		return err
	}
	if r.TokenID != "" {
		meta("给云 Agent 建了连接令牌 %s (工作区 %s), 不用时到面板删掉", r.TokenID, firstNonEmpty(o.ws, "."))
	}
	if r.Warning != "" {
		meta("%s", r.Warning)
	}
	sid := r.Account + "/" + r.Session
	who := firstNonEmpty(name, "云 Agent")
	out := &execOut{format: o.format, sid: sid, mid: r.MessageID}
	if o.bg {
		if o.format == "text" {
			fmt.Println(r.MessageID)
		} else {
			out.put(evInit{"system", "init", sid, r.MessageID, name})
		}
		if r.Connecting != 0 {
			meta("会话 %s 已发连接提示, 任务等 %s 连上本地工作区后发出; %s 在任务发出后也指这条任务, 等回复 hxoa cloud wait %s", sid, who, r.MessageID, r.MessageID)
		} else {
			meta("会话 %s, message_id %s; 等回复 hxoa cloud wait %s", sid, r.MessageID, r.MessageID)
		}
		return nil
	}
	// the message id is the task's: while the task waits for the agent to
	// connect, the init event and this line wait with it
	connecting := r.Connecting != 0
	announce := func() {
		out.init(name)
		meta("会话 %s, message_id %s; 等 %s 回复 (最多 %d 秒)", sid, out.mid, who, o.timeout)
	}
	if connecting {
		meta("会话 %s 已发连接提示; 等 %s 连上本地工作区再发任务 (最多 10 分钟)", sid, who)
	} else {
		announce()
	}
	at := cloudTarget{account: r.Account, session: r.Session, gw: firstNonEmpty(cc.gw, t.gw)}
	deadline := start.Add(time.Duration(o.timeout) * time.Second)
	last := proto.CloudReply{Pending: true, Connecting: r.Connecting}
	for last.Pending {
		left := int(time.Until(deadline).Seconds())
		if left <= 0 {
			out.result(last, time.Since(start), "timeout")
			return &exitErr{5, fmt.Sprintf("%d 秒内没等到回复; 续等 hxoa cloud wait %s, 或接着说 hxoa cloud exec -r %s \"...\"", o.timeout, out.mid, sid)}
		}
		q := cc.at(at)
		q.Set("message_id", out.mid)
		q.Set("wait", strconv.Itoa(min(left, proto.CloudWaitMax)))
		q.Set("changed", last.FP)
		var next proto.CloudReply
		if err := call(cc.c, "GET", "/v1/cloud/reply", q, nil, &next); err != nil {
			return err
		}
		if connecting {
			if next.Connecting != 0 {
				meta("仍在等 %s 连上本地工作区 (已 %s)", who, time.Since(time.UnixMilli(next.Connecting)).Round(time.Second))
				last = next
				continue
			}
			connecting = false
			if next.MessageID != "" {
				out.mid = next.MessageID
			}
			meta("%s 已连上 (或等够了), 任务已发出", who)
			announce()
		}
		out.step(last, next)
		last = next
	}
	out.result(last, time.Since(start), "")
	if last.Error != "" {
		return &exitErr{1, "云 Agent 这一回合出错: " + last.Error}
	}
	return nil
}

// execTarget is the session to resume (account set) or the agent for a new one.
func (cc *cloudCmd) execTarget(o execOpts) (cloudTarget, string, error) {
	if a, s, ok := strings.Cut(o.resume, "/"); ok {
		t, err := parseCloudTarget(o.resume)
		if err == nil && (a == "" || s == "") {
			err = usage("--resume " + o.resume + " 不对: 写 <账号>/<会话>")
		}
		name := ""
		var st proto.CloudStatus
		if err == nil && call(cc.c, "GET", "/v1/cloud/status", url.Values{"target": {o.resume}}, nil, &st) == nil && len(st.Items) > 0 {
			name = st.Items[0].Agent
		}
		return t, name, err
	}
	if o.resume != "" {
		return cc.bareSession(o.resume)
	}
	list, err := cc.agentList()
	if err != nil {
		return cloudTarget{}, "", err
	}
	a, err := defaultAgent(list, o.agent)
	if err != nil {
		return cloudTarget{}, "", err
	}
	if !o.cont {
		return cloudTarget{agent: a.ID, gw: a.Gateway}, a.Name, nil
	}
	var st proto.CloudStatus
	if err := call(cc.c, "GET", "/v1/cloud/status", nil, nil, &st); err != nil {
		return cloudTarget{}, "", err
	}
	for _, it := range st.Items { // newest first
		if strings.EqualFold(it.Agent, a.Name) && (a.Gateway == "" || it.Gateway == a.Gateway) {
			return cloudTarget{account: it.Account, session: it.Session, gw: it.Gateway}, it.Agent, nil
		}
	}
	return cloudTarget{}, "", &exitErr{4, "本令牌还没和 " + a.Name + " 开过会话 (或已过了保留时间): 去掉 -c 开新会话"}
}

// defaultAgent is the agent -a names, or the only one there is.
func defaultAgent(list []proto.CloudAgent, key string) (proto.CloudAgent, error) {
	var ids []string
	for _, a := range list {
		ids = append(ids, a.ID+" ("+a.Name+")")
	}
	if key == "" {
		switch len(list) {
		case 0:
			return proto.CloudAgent{}, &exitErr{1, "没有可调度的云 Agent: 到面板「云 Agent」页 加网关并勾选分组"}
		case 1:
			return list[0], nil
		}
		return proto.CloudAgent{}, usage("有多个云 Agent, 用 -a 选一个: " + idList(ids))
	}
	hits := pickAgent(list, key)
	switch len(hits) {
	case 0:
		return proto.CloudAgent{}, &exitErr{4, "没有云 Agent " + key + "; 可用的: " + idList(ids)}
	case 1:
		return hits[0], nil
	}
	return proto.CloudAgent{}, usage("云 Agent " + key + " 在多条网关上, 加 -g 网关")
}

// bareSession finds the account of a session id among this token's sessions, then agents' current ones.
func (cc *cloudCmd) bareSession(id string) (cloudTarget, string, error) {
	var st proto.CloudStatus
	if err := call(cc.c, "GET", "/v1/cloud/status", nil, nil, &st); err != nil {
		return cloudTarget{}, "", err
	}
	found := map[string]cloudTarget{}
	names := map[string]string{}
	for _, it := range st.Items {
		if it.Session == id && (cc.gw == "" || it.Gateway == cc.gw) {
			k := it.Gateway + " " + it.Account
			found[k], names[k] = cloudTarget{account: it.Account, session: id, gw: it.Gateway}, it.Agent
		}
	}
	if len(found) == 0 {
		list, err := cc.agentList()
		if err != nil {
			return cloudTarget{}, "", err
		}
		for _, a := range list {
			if a.Session == id {
				k := a.Gateway + " " + a.Account
				found[k], names[k] = cloudTarget{account: a.Account, session: id, gw: a.Gateway}, a.Name
			}
		}
	}
	var where []string
	for k, t := range found {
		if len(found) == 1 {
			return t, names[k], nil
		}
		where = append(where, t.account+"/"+id)
	}
	if len(where) == 0 {
		return cloudTarget{}, "", &exitErr{4, "找不到会话 " + id + ": 写 --resume <账号>/<会话> (hxoa cloud status 列出你开过的)"}
	}
	return cloudTarget{}, "", usage("会话 " + id + " 在多个账号上: " + strings.Join(where, ", ") + "; 写 --resume <账号>/<会话>")
}

// idList names at most 10 agents, then how many more; a BotArk may have hundreds.
func idList(ids []string) string {
	if len(ids) <= 10 {
		return strings.Join(ids, ", ")
	}
	return strings.Join(ids[:10], ", ") + fmt.Sprintf(" 等 %d 个 (hxoa cloud agents 列出全部)", len(ids))
}
