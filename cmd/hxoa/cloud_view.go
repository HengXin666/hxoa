package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// table prints rows under a header, columns aligned by display width; a
// row {"", note} is a note under the row before it, outside the columns.
func table(head string, rows [][]string) {
	rows = append([][]string{strings.Fields(head)}, rows...)
	note := func(r []string) bool { return len(r) == 2 && r[0] == "" }
	var w []int
	for _, r := range rows {
		if note(r) {
			continue
		}
		for i, c := range r {
			if i >= len(w) {
				w = append(w, 0)
			}
			w[i] = max(w[i], width(c))
		}
	}
	for _, r := range rows {
		if note(r) {
			fmt.Println("    " + r[1])
			continue
		}
		var b strings.Builder
		for i, c := range r {
			b.WriteString(c)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", w[i]-width(c)+2))
			}
		}
		fmt.Println(b.String())
	}
}

// width counts wide (CJK and fullwidth) runes as two columns.
func width(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x1100 && (r <= 0x115f || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 || r >= 0xf900 && r <= 0xfaff || r >= 0xfe30 && r <= 0xfe4f || r >= 0xff00 && r <= 0xff60 || r >= 0xffe0 && r <= 0xffe6) {
			n++
		}
	}
	return n
}

func (cc *cloudCmd) gateways() error {
	var r struct{ Gateways []proto.CloudGateway }
	if done, err := cc.do("GET", "/v1/cloud/gateways", nil, nil, &r); done || err != nil {
		return err
	}
	if len(r.Gateways) == 0 {
		meta("还没有网关: 到面板「云 Agent」页 添加")
		return nil
	}
	var rows [][]string
	for _, g := range r.Gateways {
		rows = append(rows, []string{g.ID, g.Name, g.Base})
	}
	table("ID 名字 地址", rows)
	return nil
}

// agentList is the agents of -g, or of every gateway without it.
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
	if len(r.Agents) == 0 {
		meta("没有可调度的云 Agent")
		return nil
	}
	many := false
	for _, a := range r.Agents {
		many = many || a.Gateway != ""
	}
	var rows [][]string
	for _, a := range r.Agents {
		at := a.Account
		if a.Session != "" {
			at += "/" + a.Session
		}
		if a.SessionNew {
			at += " (新建)"
		}
		row := []string{a.ID, a.Name, a.Platform, at, firstNonEmpty(a.Status, "idle"), firstNonEmpty(a.Group, "-"), firstNonEmpty(a.SessionTitle, "-")}
		if many {
			row = append([]string{a.GatewayName}, row...)
		}
		rows = append(rows, row)
	}
	head := "ID 名字 平台 账号/当前会话 状态 分组 会话标题"
	if many {
		head = "网关 " + head
	}
	table(head, rows)
	return nil
}

func (cc *cloudCmd) sessions() error {
	if len(cc.f.pos) < 1 {
		return usage("cloud sessions <账号|Agent>; 账号见 hxoa cloud agents")
	}
	q := cc.q()
	q.Set("account", cc.f.pos[0])
	var r struct{ Sessions []proto.CloudSession }
	if done, err := cc.do("GET", "/v1/cloud/sessions", q, nil, &r); done || err != nil {
		return err
	}
	if len(r.Sessions) == 0 {
		meta("这个账号还没有会话")
		return nil
	}
	var rows [][]string
	for _, s := range r.Sessions {
		rows = append(rows, []string{s.ID, firstNonEmpty(s.Status, "-"), firstNonEmpty(s.Title, "-")})
	}
	table("会话 状态 标题", rows)
	return nil
}

// logLines is how many lines of a message log shows without --full.
const logLines = 3

func (cc *cloudCmd) log() error {
	if len(cc.f.pos) < 1 {
		return usage("cloud log <目标> [-n 条] [--full]")
	}
	t, err := parseCloudTarget(cc.f.pos[0])
	if err == nil {
		t, err = cc.session(t)
	}
	if err != nil {
		return err
	}
	q := cc.at(t)
	q.Set("limit", strconv.Itoa(cc.f.num(20, "n")))
	var r struct{ Messages []proto.CloudMessage }
	if done, err := cc.do("GET", "/v1/cloud/messages", q, nil, &r); done || err != nil {
		return err
	}
	full := cc.f.has("full")
	for _, m := range r.Messages {
		who := "云端"
		if m.Role == "user" {
			who = "我方"
		}
		at := ""
		if m.CreatedAt > 0 {
			at = " " + time.UnixMilli(m.CreatedAt).Local().Format("01-02 15:04")
		}
		fmt.Printf("── %s%s  %s\n%s\n", who, at, m.ID, clipLines(m.Text, full))
		for _, tl := range m.Tools {
			fmt.Printf("  [工具 %s %s] %s\n", tl.Name, tl.Status, tl.Summary)
		}
	}
	return nil
}

// clipLines keeps the first logLines lines unless full.
func clipLines(s string, full bool) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if full || len(lines) <= logLines {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:logLines], "\n") + fmt.Sprintf("\n… (+%d 行, --full 看全文)", len(lines)-logLines)
}
