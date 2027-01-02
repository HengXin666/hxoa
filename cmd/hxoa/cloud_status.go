package main

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// wait blocks until the named replies (all of this token's pending ones when
// none is named) settle, then prints each reply in full.
func (cc *cloudCmd) wait() error {
	ids := cc.f.pos
	deadline := time.Now().Add(time.Duration(cc.f.num(300, "wait", "w")) * time.Second)
	var r proto.CloudWaited
	for {
		q := url.Values{}
		if len(ids) > 0 {
			q.Set("ids", strings.Join(ids, ","))
		}
		q.Set("wait", strconv.Itoa(max(0, min(int(time.Until(deadline).Seconds()), proto.CloudWaitMax))))
		if err := call(cc.c, "GET", "/v1/cloud/wait", q, nil, &r); err != nil {
			return err
		}
		if r.Done || !time.Now().Before(deadline) {
			break
		}
		if len(ids) == 0 {
			for _, it := range r.Items {
				ids = append(ids, it.MessageID)
			}
		}
	}
	if cc.json {
		return printJSON(r)
	}
	if len(r.Items) == 0 {
		meta("没有在等的回复")
		return nil
	}
	var left []string
	for _, it := range r.Items {
		where := it.Account + "/" + it.Session
		switch it.State {
		case "replied":
			var rep proto.CloudReply
			q := cc.at(cloudTarget{account: it.Account, session: it.Session, gw: it.Gateway})
			q.Set("message_id", it.MessageID)
			text := it.Reply
			if call(cc.c, "GET", "/v1/cloud/reply", q, nil, &rep) == nil && rep.Reply != nil {
				text = rep.Reply.Text
			}
			fmt.Printf("── %s %s %s\n%s\n", it.MessageID, firstNonEmpty(it.Agent, "云 Agent"), where, text)
		case "pending":
			left = append(left, it.MessageID)
		default:
			fmt.Printf("── %s %s %s %s: %s\n", it.MessageID, firstNonEmpty(it.Agent, "云 Agent"), where, it.State, it.Error)
		}
	}
	if len(left) > 0 {
		return &exitErr{5, "还没回复: " + strings.Join(left, " ") + "; 续等 hxoa cloud wait " + strings.Join(left, " ")}
	}
	return nil
}

func ago(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.Since(time.UnixMilli(ms)).Round(time.Second).String() + " 前"
}

// clock is unix ms in this machine's zone.
func clock(ms int64, layout string) string {
	return time.UnixMilli(ms).Local().Format(layout)
}

// status prints each gateway's stream, accounts and cache, then this
// token's sent messages with the dispatched agent's progress.
func (cc *cloudCmd) status() error {
	q := url.Values{}
	if len(cc.f.pos) > 0 {
		q.Set("target", cc.f.pos[0])
	}
	var r proto.CloudStatus
	if done, err := cc.do("GET", "/v1/cloud/status", q, nil, &r); done || err != nil {
		return err
	}
	for _, g := range r.Gateways {
		line := fmt.Sprintf("网关 %s (%s): 事件流 %s", g.Name, g.ID, g.Stream)
		if g.Since > 0 {
			line += " 自 " + clock(g.Since, "15:04:05 MST")
		}
		if g.Stream != "idle" {
			line += ", 最后事件 " + ago(g.LastEvent)
		}
		if g.Version != "" {
			line += ", BotArk " + g.Version
		}
		fmt.Println(line)
		if g.Error != "" && g.Stream != "up" {
			fmt.Println("  错误: " + g.Error)
		}
		if g.Silent {
			fmt.Println("  警告: 有待回复的消息, 事件流却很久没有事件, 可能已失步")
		}
		if d := g.Desync; d != nil {
			fmt.Printf("  失步 %s (%s, 共 %d 次): %s; 缓存已清, 从上游重读\n", clock(d.At, "01-02 15:04:05 MST"), ago(d.At), d.Count, d.Detail)
		}
		for _, a := range g.Accounts {
			lock := ""
			if a.Locked {
				lock = "  锁定为仅本地, 远程发不出去"
			}
			fmt.Printf("  账号 %s %s %s %s%s%s\n", a.ID, firstNonEmpty(a.Name, "-"), firstNonEmpty(a.Platform, "-"), firstNonEmpty(a.Status, "-"), quotaLine(a), lock)
		}
		if g.OtherAccounts > 0 {
			fmt.Printf("  另有 %d 个账号没列出 (本令牌没发过, 或分组没开放); 各组账号与额度看面板「云 Agent」\n", g.OtherAccounts)
		}
		if g.Stream != "idle" {
			c := g.Cache
			var up []string
			for k, v := range c.Upstream {
				up = append(up, fmt.Sprintf("%s=%d", k, v))
			}
			sort.Strings(up)
			fmt.Printf("  缓存: 命中 %d, 合并 %d, 未命中 %d, 上游 %s, 事件 %d, 重连 %d, 会话 %d\n", c.Hits, c.Shared, c.Misses, firstNonEmpty(strings.Join(up, " "), "0"), c.Events, c.Reconnects, c.Sessions)
		}
	}
	if len(r.Items) == 0 {
		meta("本令牌没有发出过在跟踪的消息")
		return nil
	}
	fmt.Println()
	rows := [][]string{}
	for _, it := range r.Items {
		state := it.State
		if it.Connecting != 0 {
			state = "等连接 " + time.Since(time.UnixMilli(it.Connecting)).Round(time.Second).String()
		}
		if it.Unmatched {
			state += "(有未认领的回复)"
		}
		if l := it.SettledLine(); l != "" {
			state += " " + l
		}
		rows = append(rows, []string{it.MessageID, state, firstNonEmpty(it.Agent, "-"), it.Account + "/" + it.Session, clock(it.At, "15:04:05") + "(" + ago(it.At) + ")", firstNonEmpty(clipLine(firstNonEmpty(it.Reply, it.Error), 60), "-")})
		if p := it.Progress; p != nil {
			rows = append(rows, []string{"", "进度: " + firstNonEmpty(p.Line(time.Now()), "还没有 hxoa 操作")})
		} else if it.Corrections > 0 {
			rows = append(rows, []string{"", fmt.Sprintf("已纠正 %d 次", it.Corrections)})
		}
		switch {
		case strings.HasPrefix(it.Blocked, "纠正发不出去"):
			rows = append(rows, []string{"", it.Blocked})
		case it.Blocked != "":
			rows = append(rows, []string{"", fmt.Sprintf("真阻塞 (纠正 %d 次后仍放弃): %s", it.Corrections, it.Blocked)})
		}
		for _, k := range it.Children {
			rows = append(rows, []string{"", "↳ " + clipLine(strings.TrimSpace(firstNonEmpty(k.Agent, "云 Agent")+" "+k.Session+" "+k.State+": "+firstNonEmpty(k.Line, "还没有 hxoa 操作")), 100)})
		}
	}
	table("message_id 状态 Agent 会话 发出 回复", rows)
	return nil
}

// compact is 1880 as 1.88K and 9400000 as 9.4M; below 1000 the number itself.
func compact(n float64) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	unit := ""
	for _, u := range []string{"K", "M", "B"} {
		if n < 1000 {
			break
		}
		n, unit = n/1000, u
	}
	prec := 2
	if n >= 100 {
		prec = 0
	} else if n >= 10 {
		prec = 1
	}
	s := strconv.FormatFloat(n, 'f', prec, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return sign + s + unit
}

// quotaLine is "  今日额度 已用 1.88K / 2K, 剩 120" for each meter, "" without any.
func quotaLine(a proto.CloudAccount) string {
	var parts []string
	for _, m := range a.Quota {
		parts = append(parts, fmt.Sprintf("%s 已用 %s / %s, 剩 %s", m.Label, compact(m.Used), compact(m.Limit), compact(max(0, m.Limit-m.Used))))
	}
	if len(parts) == 0 && a.QuotaError == "额度读取中" {
		return "  额度读取中"
	}
	if len(parts) == 0 && a.QuotaError != "" {
		return "  额度读不出: " + clipLine(a.QuotaError, 60)
	}
	if len(parts) == 0 {
		return ""
	}
	return "  " + strings.Join(parts, "; ")
}

func clipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (cc *cloudCmd) workspaces() error {
	var r struct{ Workspaces []proto.CloudWorkspace }
	if done, err := cc.do("GET", "/v1/cloud/workspaces", nil, nil, &r); done || err != nil {
		return err
	}
	var rows [][]string
	for _, w := range r.Workspaces {
		name := w.Name
		if w.Own {
			name += " (本工作区, 即 .)"
		}
		rows = append(rows, []string{name, w.ID, w.Mode, firstNonEmpty(w.Home, "-")})
	}
	table("名字 ID 新令牌权限 home库", rows)
	return nil
}
