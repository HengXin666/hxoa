package main

import (
	"fmt"
	"strings"
)

// agentsMaxLines caps what login prints, so a huge AGENTS.md cannot flood the agent's context.
const agentsMaxLines = 300

// printAgents prints the workspace root AGENTS.md on connect, so the agent
// already has the repo rules before its first command instead of having to remember to read them.
func printAgents(c *config) {
	r, err := read(c, "AGENTS.md", 0, 0)
	if err != nil || r.Binary || strings.TrimSpace(r.Content) == "" {
		return
	}
	lines := strings.Split(strings.TrimRight(r.Content, "\n"), "\n")
	fmt.Println("\n===== AGENTS.md (工作区根目录, 动手前按它的规则和流程做) =====")
	if len(lines) > agentsMaxLines {
		fmt.Println(strings.Join(lines[:agentsMaxLines], "\n"))
		fmt.Printf("... 共 %d 行, 其余用 hxoa cat AGENTS.md %d %d 读\n", len(lines), agentsMaxLines+1, len(lines))
	} else {
		fmt.Println(strings.Join(lines, "\n"))
	}
	fmt.Println("===== AGENTS.md 结束. 进入子目录或别的仓库前, 先读那里的 AGENTS.md =====")
}
