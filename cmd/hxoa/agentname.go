package main

import (
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// agentName is sent as X-Hxoa-Agent on every request; "" sends none.
var agentName string

// globals strips the leading global flags (-H, --as <name>) and settles the
// sub-agent name: --as wins over the HXOA_AGENT value in env.
func globals(args []string, env string) (rest []string, home bool, agent string, err error) {
	as, set := "", false
loop:
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "-H" || a == "--home":
			home, args = true, args[1:]
		case a == "--as":
			if len(args) < 2 {
				return nil, false, "", usage("--as 后面接子 Agent 名, 如 hxoa --as w1 exec ...")
			}
			as, set, args = args[1], true, args[2:]
		case strings.HasPrefix(a, "--as="):
			as, set, args = strings.TrimPrefix(a, "--as="), true, args[1:]
		default:
			break loop
		}
	}
	agent = env
	if set {
		agent = as
	}
	if agent != "" && !proto.ValidAgent(agent) {
		return nil, false, "", usage("子 Agent 名 " + agent + " 不合法: 1 到 32 个字母, 数字, . _ -, 以字母或数字开头")
	}
	return args, home, agent, nil
}
