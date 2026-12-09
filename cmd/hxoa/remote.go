// hxoa ssh and exec --on: run exec on an ssh host instead of the user's machine
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// sshControlPath sits in ~/.ssh (mode 700, there whenever ssh hosts are
// configured) rather than /tmp, where another local user could plant a socket
const sshControlPath = "~/.ssh/hxoa-%C"

const sshUsage = "ssh [<host> | --off] (不带参数显示当前默认远端)"

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// sshWrap returns the local command line that runs cmd with bash -lc on host,
// in dir when set; the local shell and the remote login shell each unquote once
func sshWrap(host, dir, cmd string) string {
	remote := "bash -lc " + shq(cmd)
	if dir != "" {
		d := shq(dir)
		if rest, ok := strings.CutPrefix(dir, "~/"); ok {
			d = "~/" + shq(rest)
		}
		remote = "cd " + d + " && " + remote
	}
	return "ssh -o BatchMode=yes -o LogLevel=ERROR -o ControlMaster=auto -o " + shq("ControlPath="+sshControlPath) +
		" -o ControlPersist=600 " + shq(host) + " " + shq(remote)
}

// execHost picks where one exec runs: --local, else --on, else the default remote
func execHost(c *config, f *flags) (string, error) {
	if f.has("local") {
		if f.has("on") {
			return "", usage("--local 和 --on 只能选一个")
		}
		return "", nil
	}
	if f.has("on") {
		h := f.str("on")
		if h == "" || strings.HasPrefix(h, "-") {
			return "", usage("--on <ssh 主机>")
		}
		meta("在 %s 执行 (--on, 只这一次)", h)
		return h, nil
	}
	if c.Remote != "" {
		meta("在 %s 执行 (hxoa ssh --off 回本机, --local 只这一次在本机)", c.Remote)
	}
	return c.Remote, nil
}

func cmdSSH(c *config, args []string) error {
	switch {
	case len(args) == 0:
		if c.Remote == "" {
			fmt.Println("本机")
		} else {
			fmt.Println(c.Remote)
		}
		return nil
	case len(args) > 1:
		return usage(sshUsage)
	case args[0] == "--off" || args[0] == "-":
		if err := setRemote(c, ""); err != nil {
			return err
		}
		fmt.Println("已回本机: hxoa exec 在用户本机执行")
		return nil
	case strings.HasPrefix(args[0], "-"):
		return usage(sshUsage)
	}
	host := args[0]
	var r proto.ExecReply
	if err := call(c, "POST", "/v1/exec", nil, &proto.ExecReq{Cmd: sshWrap(host, "", "true"), Timeout: 30}, &r); err != nil {
		return err
	}
	if r.Code != 0 || r.TimedOut || r.Running {
		return fmt.Errorf("连不上 %s (退出码 %d): %s", host, r.Code, strings.TrimSpace(r.Stderr+r.Stdout))
	}
	if err := setRemote(c, host); err != nil {
		return err
	}
	fmt.Println(remoteLine(host))
	return nil
}

func remoteLine(host string) string {
	return "默认远端 " + host + ": hxoa exec 在它上面执行 (--local 只这一次在本机, hxoa ssh --off 回本机); git, job, pull 和文件命令仍作用于本机工作区"
}

// setRemote stores the default remote in the profile's main config, shared by -H
func setRemote(c *config, host string) error {
	fresh := &config{}
	if raw, err := os.ReadFile(mainCfgPath()); err == nil {
		json.Unmarshal(raw, fresh)
	}
	fresh.Remote, c.Remote = host, host
	return saveCfgAt(mainCfgPath(), fresh)
}
