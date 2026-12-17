package main

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

const startUsage = `start --mode <playbook> --why "<为什么>" -f plan.txt [--repo owner/name --issue-title "<标题>" [--body-file 正文.md]]`

// cmdStart records the mode, opens the issue with the plan drawn as an SVG
// (when --issue-title is given) and declares the plan against it.
func cmdStart(c *config, args []string) error {
	f := parse(args, "mode", "why", "f", "file", "repo", "issue-title", "body-file")
	file := firstNonEmpty(f.str("f"), f.str("file"))
	if f.str("mode") == "" || f.str("why") == "" || file == "" {
		return usage(startUsage)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	title := f.str("issue-title")
	p, err := parseDraftPlan(string(raw), title != "")
	if err != nil {
		return usage(err.Error())
	}
	if err := sendCkpt(c, &proto.CkptReq{Phase: "mode", Decision: f.str("mode"), Why: f.str("why")}, ""); err != nil {
		return err
	}
	text := string(raw)
	if title != "" {
		if f.str("repo") == "" {
			return usage("--issue-title 要配 --repo owner/name")
		}
		url, err := openPlanIssue(c, f.str("repo"), title, f.str("body-file"), p)
		if err != nil {
			return err
		}
		fmt.Println(url)
		text = setIssue(text, url)
	}
	tmp := filepath.Join(os.TempDir(), "hxoa-start-plan.txt")
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return cmdPlan(c, []string{"-f", tmp})
}

// parseDraftPlan parses a plan whose issue line may still be missing.
func parseDraftPlan(text string, noIssue bool) (*proto.PlanSpec, error) {
	if noIssue {
		text = setIssue(text, "#1")
	}
	return proto.ParsePlan(text)
}

var issueLine = regexp.MustCompile(`(?m)^\s*issue:.*$`)

// setIssue points the plan text at issue, adding the line when it has none.
func setIssue(text, issue string) string {
	if issueLine.MatchString(text) {
		return issueLine.ReplaceAllLiteralString(text, "issue: "+issue)
	}
	return "issue: " + issue + "\n" + text
}

var issueURL = regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/issues/\d+`)

func openPlanIssue(c *config, repo, title, bodyFile string, p *proto.PlanSpec) (string, error) {
	md, err := attachSVG(c, repo, "plan-flow.svg", planSVG(p))
	if err != nil {
		return "", err
	}
	var body strings.Builder
	if bodyFile != "" {
		b, err := os.ReadFile(bodyFile)
		if err != nil {
			return "", err
		}
		body.WriteString(strings.TrimSpace(string(b)) + "\n\n")
	}
	body.WriteString("## 计划\n\n" + md + "\n\n" + strings.TrimSpace(p.Arch) + "\n\n")
	for _, it := range p.Items {
		fmt.Fprintf(&body, "- %s %s: %s (完成: %s)\n", it.ID, it.Title, it.How, it.Check)
	}
	var r proto.ExecReply
	cmd := "gh issue create --repo " + shellQuote(repo) + " --title " + shellQuote(title) + " --body-file -"
	if err := call(c, "POST", "/v1/exec", nil, &proto.ExecReq{Cmd: cmd, Stdin: body.String(), Timeout: 60}, &r); err != nil {
		return "", err
	}
	url := issueURL.FindString(r.Stdout)
	if r.Code != 0 || url == "" {
		return "", fmt.Errorf("gh issue create 失败 (%d): %s", r.Code, strings.TrimSpace(r.Stderr+r.Stdout))
	}
	return url, nil
}

// attachSVG uploads one generated SVG and returns its markdown line.
func attachSVG(c *config, repo, name string, svg []byte) (string, error) {
	var r proto.GHAttachReply
	req := &proto.GHAttachReq{Repo: repo, Files: []proto.AttachFile{{Name: name, Data: svg}}}
	if err := call(c, "POST", "/v1/gh/attach", nil, req, &r); err != nil {
		return "", err
	}
	if r.Error != "" || len(r.Uploads) == 0 {
		return "", fmt.Errorf("上传 %s 失败: %s", name, r.Error)
	}
	return r.Uploads[0].Markdown, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// planSVG draws the plan as a top-down flow: one box per item with its id,
// title and how, arrows between them.
func planSVG(p *proto.PlanSpec) []byte {
	const w, boxH, gap, top = 720, 54, 26, 56
	h := top + len(p.Items)*(boxH+gap) + 10
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" font-family="sans-serif" font-size="13">`, w, h)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/>`, w, h)
	b.WriteString(`<defs><marker id="a" markerWidth="8" markerHeight="8" refX="8" refY="4" orient="auto"><path d="M0,0 L8,4 L0,8z" fill="#444"/></marker></defs>`)
	fmt.Fprintf(&b, `<text x="20" y="32" font-size="14" font-weight="bold" fill="#222">%s</text>`, esc(clipText(firstLine(p.Arch), 52)))
	for i, it := range p.Items {
		y := top + i*(boxH+gap)
		fmt.Fprintf(&b, `<rect x="20" y="%d" width="%d" height="%d" rx="6" fill="#eef4ff" stroke="#36c"/>`, y, w-40, boxH)
		fmt.Fprintf(&b, `<text x="36" y="%d" fill="#222" font-weight="bold">%s  %s</text>`, y+22, esc(it.ID), esc(clipText(it.Title, 24)))
		fmt.Fprintf(&b, `<text x="36" y="%d" fill="#555">%s</text>`, y+42, esc(clipText(it.How, 56)))
		if i > 0 {
			fmt.Fprintf(&b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#444" marker-end="url(#a)"/>`, w/2, y-gap, w/2, y-2)
		}
	}
	b.WriteString(`</svg>`)
	return []byte(b.String())
}

func esc(s string) string { return html.EscapeString(s) }

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

const shotUsage = "shot <路由>... [--themes dark,light] [--size 1440x1000] [--dir <工作树>] [--out ./shots]"

// cmdShot screenshots panel routes against the mock API on the hxoad side
// (scripts/shot.sh) and pulls the PNGs here.
func cmdShot(c *config, args []string) error {
	f := parse(args, "themes", "size", "dir", "out")
	if len(f.pos) == 0 {
		return usage(shotUsage)
	}
	env := "THEMES=" + shellQuote(firstNonEmpty(f.str("themes"), "dark,light")) + " SIZE=" + shellQuote(firstNonEmpty(f.str("size"), "1440x1000"))
	cmd := env + " scripts/shot.sh"
	for _, r := range f.pos {
		cmd += " " + shellQuote(r)
	}
	src := strings.TrimPrefix(filepath.ToSlash(filepath.Join(f.str("dir"), "web/ui/dev/shots")), "/")
	out := firstNonEmpty(f.str("out"), "shots")
	// A worktree's first npm ci can take minutes: run as a job and wait in short polls.
	var r proto.ExecReply
	if err := call(c, "POST", "/v1/exec", nil, &proto.ExecReq{Cmd: cmd, Dir: f.str("dir"), Timeout: 1500, Bg: true}, &r); err != nil {
		return err
	}
	meta("截图在后台 job %s 里跑 (首次要 npm ci, 可能几分钟), 等它结束", r.Job)
	r.Running = true
	if err := pollJob(c, &r); err != nil {
		meta("没等到结果: hxoa job %s --wait 50 看是否跑完, 跑完后 hxoa pull %s %s 取图", r.Job, src, out)
		return err
	}
	if r.Code != 0 {
		return fmt.Errorf("scripts/shot.sh 失败 (%d): %s", r.Code, strings.TrimSpace(r.Stderr+r.Stdout))
	}
	if err := cmdPull(c, []string{src, out}); err != nil {
		return err
	}
	fmt.Print(r.Stdout)
	return nil
}
