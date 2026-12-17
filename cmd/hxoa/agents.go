package main

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// agentsMaxLines caps what login prints, so a huge AGENTS.md cannot flood the agent's context.
const agentsMaxLines = 300

// printAgents prints the workspace root AGENTS.md on connect, so the agent
// already has the repo rules before its first command instead of having to remember to read them.
func printAgents(c *config, what string) {
	// via=login tells the server's event log this read was printed by login.
	var r proto.ReadReply
	if err := call(c, "GET", "/v1/read", url.Values{"path": {"AGENTS.md"}, "via": {"login"}}, nil, &r); err != nil {
		return
	}
	remember(c, "AGENTS.md", r.Version)
	if r.Binary || strings.TrimSpace(r.Content) == "" {
		return
	}
	lines := strings.Split(strings.TrimRight(r.Content, "\n"), "\n")
	fmt.Printf("\n===== AGENTS.md (%s) =====\n", what)
	if len(lines) > agentsMaxLines {
		fmt.Println(strings.Join(lines[:agentsMaxLines], "\n"))
		cmd := "hxoa cat"
		if homeMode {
			cmd = "hxoa -H cat"
		}
		fmt.Printf("... 共 %d 行, 其余用 %s AGENTS.md %d %d 读\n", len(lines), cmd, agentsMaxLines+1, len(lines))
	} else {
		fmt.Println(strings.Join(lines, "\n"))
	}
	fmt.Println("===== AGENTS.md 结束. 进入子目录或别的仓库前, 先读那里的 AGENTS.md =====")
}

// printRepoProfile prints the repo's .hxoa/repo.yml (title format, release
// mode, issue and PR format, checks) when it has one.
func printRepoProfile(c *config) bool {
	var r proto.ReadReply
	if err := call(c, "GET", "/v1/read", url.Values{"path": {".hxoa/repo.yml"}, "via": {"login"}}, nil, &r); err != nil || r.Binary || strings.TrimSpace(r.Content) == "" {
		return false
	}
	fmt.Println("\n===== .hxoa/repo.yml (本仓库的标题, 发版, issue/PR 格式和检查, 按它做) =====")
	fmt.Println(strings.TrimRight(r.Content, "\n"))
	fmt.Println("===== repo.yml 结束 =====")
	return true
}
