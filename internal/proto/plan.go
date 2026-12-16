package proto

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// A task plan the agent declares once and revises after each user input:
// how the work is built, then the items it is done in.

const (
	MaxPlanItems = 20
	maxArch      = 600
	maxHow       = 200
	maxCheck     = 160
	maxFiles     = 12
)

type PlanItem struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	How   string   `json:"how"`             // the approach, one or two lines
	Files []string `json:"files,omitempty"` // files or directories it will touch
	Check string   `json:"check"`           // how it is known to be done
}

type PlanSpec struct {
	Issue string     `json:"issue"` // #N, owner/name#N or an issue URL
	Arch  string     `json:"arch"`  // the architecture in a few lines
	Items []PlanItem `json:"items"`
}

var (
	itemID   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,23}$`)
	issueArg = regexp.MustCompile(`^(?:[\w.-]+/[\w.-]+)?#\d+$|^https://github\.com/[\w.-]+/[\w.-]+/issues/\d+$`)
)

// ParsePlan reads a plan as JSON, or as lines: "issue: #N", "arch: ...",
// then one item per line "id | title | how | file, dir/ | check".
func ParsePlan(text string) (*PlanSpec, error) {
	text = strings.TrimSpace(text)
	p := &PlanSpec{}
	if strings.HasPrefix(text, "{") {
		if err := json.Unmarshal([]byte(text), p); err != nil {
			return nil, fmt.Errorf("计划不是合法 JSON: %v", err)
		}
		return p, p.Check()
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") && !strings.Contains(line, "|"):
		case strings.HasPrefix(line, "issue:"):
			p.Issue = strings.TrimSpace(strings.TrimPrefix(line, "issue:"))
		case strings.HasPrefix(line, "arch:"):
			p.Arch = strings.TrimSpace(p.Arch + "\n" + strings.TrimSpace(strings.TrimPrefix(line, "arch:")))
		default:
			f := strings.Split(line, "|")
			if len(f) != 5 {
				return nil, fmt.Errorf("这一行不是 id | title | how | files | check: %s", line)
			}
			for i := range f {
				f[i] = strings.TrimSpace(f[i])
			}
			var files []string
			for _, x := range strings.Split(f[3], ",") {
				if x = strings.TrimSpace(x); x != "" && x != "-" {
					files = append(files, x)
				}
			}
			p.Items = append(p.Items, PlanItem{ID: f[0], Title: f[1], How: f[2], Files: files, Check: f[4]})
		}
	}
	return p, p.Check()
}

// Check enforces what the panel needs: a linked issue, the architecture,
// and for each item an id, a title, how and a done check.
func (p *PlanSpec) Check() error {
	switch {
	case !issueArg.MatchString(strings.TrimSpace(p.Issue)):
		return fmt.Errorf("issue 要写 #N, owner/name#N 或 issue 链接")
	case strings.TrimSpace(p.Arch) == "":
		return fmt.Errorf("arch 不能为空: 用几行写清怎么搭")
	case len(p.Items) == 0 || len(p.Items) > MaxPlanItems:
		return fmt.Errorf("计划要有 1 到 %d 项", MaxPlanItems)
	}
	seen := map[string]bool{}
	for _, it := range p.Items {
		switch {
		case !itemID.MatchString(it.ID):
			return fmt.Errorf("id %q 只能用字母数字和 ._-, 最多 24 个字符", it.ID)
		case seen[it.ID]:
			return fmt.Errorf("id %q 重复", it.ID)
		case strings.TrimSpace(it.Title) == "" || strings.TrimSpace(it.How) == "" || strings.TrimSpace(it.Check) == "":
			return fmt.Errorf("第 %s 项要有 title, how 和 check", it.ID)
		}
		seen[it.ID] = true
	}
	return nil
}

// Clip caps every field so a plan stays a small record.
func (p *PlanSpec) Clip() {
	p.Issue, p.Arch = strings.TrimSpace(p.Issue), clipRunes(strings.TrimSpace(p.Arch), maxArch)
	for i := range p.Items {
		it := &p.Items[i]
		it.Title = clipRunes(strings.TrimSpace(it.Title), MaxStepRunes)
		it.How = clipRunes(strings.TrimSpace(it.How), maxHow)
		it.Check = clipRunes(strings.TrimSpace(it.Check), maxCheck)
		if len(it.Files) > maxFiles {
			it.Files = it.Files[:maxFiles]
		}
		for j := range it.Files {
			it.Files[j] = clipRunes(strings.TrimSpace(it.Files[j]), 120)
		}
	}
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Item states an agent reports with hxoa step.
var StepStatus = map[string]bool{"start": true, "done": true, "blocked": true}
