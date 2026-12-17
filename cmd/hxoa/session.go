package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// sessionFor is the session a command speaks for: HXOA_SESSION, else the
// login session mixed with the agent process the command runs under, so
// parallel agents sharing ~/.hxoa keep their own plan, steps and mode.
func sessionFor(login string) (string, error) {
	if v := os.Getenv("HXOA_SESSION"); v != "" {
		if !proto.ValidAgent(v) {
			return "", usage("HXOA_SESSION " + v + " 不合法: 1 到 32 个字母, 数字, . _ -, 以字母或数字开头")
		}
		return v, nil
	}
	return mixSession(login, agentProc()), nil
}

func mixSession(login, proc string) string {
	if login == "" || proc == "" {
		return login
	}
	h := sha256.Sum256([]byte(login + "/" + proc))
	return hex.EncodeToString(h[:4])
}

// wrappers are processes between an agent and hxoa that live for one
// command only; the first ancestor not in this list is the agent.
var wrappers = map[string]bool{
	"bash": true, "sh": true, "dash": true, "zsh": true, "fish": true, "ksh": true, "busybox": true,
	"env": true, "nice": true, "ionice": true, "timeout": true, "sudo": true, "doas": true, "xargs": true,
	"script": true, "setsid": true, "stdbuf": true, "time": true, "nohup": true, "flock": true,
	"make": true, "hxoa": true, "unbuffer": true, "tee": true,
}

func isWrapper(comm string) bool {
	return wrappers[comm] || strings.HasPrefix(comm, "codex-") || strings.HasSuffix(comm, "-sandbox")
}

// cmdLogout ends this session only; --all also drops the saved login, which
// disconnects every agent using it.
func cmdLogout(c *config, args []string) error {
	f := parse(args)
	if !f.has("all") {
		call(c, "POST", "/v1/bye", nil, nil, nil)
		fmt.Printf("已结束会话 %s; 别的会话和本机登录不受影响 (hxoa logout --all 断开整个连接)\n", c.sess)
		return nil
	}
	call(c, "POST", "/v1/bye", url.Values{"all": {"1"}}, nil, nil)
	os.Remove(cfgPath())
	fmt.Println("已断开")
	return nil
}

func sessionLine(c *config) string {
	return "会话 " + firstNonEmpty(c.sess, c.Session) + ": 计划, 步骤, mode 只属于它; 并行 Agent 自动分开, 要固定就设 HXOA_SESSION=<名>"
}
