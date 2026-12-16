package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// The pstack gate: one check at the agent op boundary. hint turns a broken
// rule into a notice, enforce refuses the request. The panel, its merge
// button and CI never come through here.

// gateReq is what the gate needs from one agent request.
type gateReq struct {
	op, path, via   string
	cmd, stdin, dir string
	phase           string
}

func peekGate(r *http.Request, op string) gateReq {
	q := r.URL.Query()
	g := gateReq{op: op, path: q.Get("path"), via: q.Get("via")}
	if r.Method == http.MethodGet || r.Body == nil {
		return g
	}
	raw, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return g
	}
	var v struct {
		Cmd   string `json:"cmd"`
		Stdin string `json:"stdin"`
		Dir   string `json:"dir"`
		Phase string `json:"phase"`
		Path  string `json:"path"`
		From  string `json:"from"`
	}
	if json.Unmarshal(raw, &v) == nil {
		g.cmd, g.stdin, g.dir, g.phase = v.Cmd, v.Stdin, v.Dir, strings.TrimSpace(v.Phase)
		g.path = firstOf(g.path, v.Path, v.From)
	}
	return g
}

// gateCtx is one request under the gate.
type gateCtx struct {
	req     gateReq
	step    taskStep
	task    pstackTask
	scripts []script
	execDir string
}

func newGateCtx(c *reqCtx, g gateReq, now time.Time) *gateCtx {
	x := &gateCtx{req: g, step: taskStep{at: now}}
	switch {
	case g.op == "hello":
		x.step.start = g.via == "login"
	case g.op == "read":
		x.step.start = isEntry(g.path)
	case g.op == "ckpt":
		x.step.mode = modePhases[g.phase]
	case writeOps[g.op]:
		x.step.write = true
	case g.op == "exec":
		x.scripts = scriptsOf(g.cmd, g.stdin)
		x.execDir = filepath.Join(c.root, filepath.FromSlash(cleanRel(g.dir)))
		x.step.write = execChanges(x.scripts)
	}
	return x
}

// execChanges: the command writes a file outside scratch space, or commits,
// pushes or opens / merges a PR.
func execChanges(scripts []script) bool {
	for _, sc := range scripts {
		if isCommit(sc.Text) || isPush(sc.Text) || slices.ContainsFunc(ghPRs(sc), func(p ghPR) bool { return p.verb != "issue" }) {
			return true
		}
		if sc.Remote {
			continue
		}
		files, unnamed := shellWrites(sc)
		if unnamed {
			return true
		}
		for _, f := range files {
			if p := resolveShell("/x", f.Dir, f.Path); !scratchPath(p) {
				return true
			}
		}
	}
	return false
}

// gateRule is one check; msg says what is wrong and what to run, "" passes.
type gateRule struct {
	id    string
	label string
	msg   func(x *gateCtx) string
}

var gateRules = []gateRule{
	{"mode", "记 mode 之前写入", ruleMode},
	{"push_main", "直推主分支", rulePushMain},
	{"pr_issue", "PR 没引用 issue", rulePRIssue},
	{"issue_diagram", "issue 没有 SVG 图", ruleIssueDiagram},
}

func ruleMode(x *gateCtx) string {
	if !x.step.write || x.task.mode {
		return ""
	}
	return "这个任务还没记 mode。先读 poteto-mode 的 SKILL.md 选好 playbook, 再跑 hxoa ckpt mode <playbook> --why \"<为什么选它>\"。" +
		"用户明确说不走 pstack 时记 hxoa ckpt mode skip --why \"<用户原话>\"。"
}

func rulePushMain(x *gateCtx) string {
	for _, sc := range x.scripts {
		if b := pushedMain(sc, x.execDir); b != "" {
			return "不能直接推 " + b + "。推到自己的分支, 再用 gh pr create 开 PR (正文写 Closes #N)。"
		}
	}
	return ""
}

// svgAttach is a GitHub attachment of an SVG, as hxoa gh attach prints it.
var svgAttach = regexp.MustCompile(`(?i)!\[[^\]]*\.svg\]\(https://github\.com/user-attachments/assets/[0-9a-f-]+\)|<img[^>]+src="https://github\.com/user-attachments/assets/[0-9a-f-]+"[^>]*alt="[^"]*\.svg"`)

// ruleIssueDiagram: every issue explains itself with at least one SVG
// flowchart or architecture diagram uploaded by hxoa gh attach.
func ruleIssueDiagram(x *gateCtx) string {
	for _, sc := range x.scripts {
		for _, pr := range ghPRs(sc) {
			if pr.verb != "issue" {
				continue
			}
			if !pr.hasBody && !pr.hasFile {
				return "gh issue create 要用 --body 或 --body-file 给正文, 正文里放一张 SVG 流程图或架构图。"
			}
			text, err := pr.text(sc, x)
			if err != nil {
				return "读不到 issue 正文 (" + err.Error() + ")。用 --body-file 写正文, 里面放一张 SVG 图。"
			}
			if !svgAttach.MatchString(text) {
				return "issue 正文里要有至少一张 SVG 流程图或架构图, 用 hxoa gh attach <图.svg> --repo <owner/name> 上传后把它打印的 ![名.svg](https://github.com/user-attachments/assets/...) 放进正文; 不要引用分支里的文件。"
			}
		}
	}
	return ""
}

func rulePRIssue(x *gateCtx) string {
	for _, sc := range x.scripts {
		for _, pr := range ghPRs(sc) {
			if pr.verb == "issue" {
				continue
			}
			text, err := pr.text(sc, x)
			switch {
			case err != nil:
				return "读不到 PR 的标题和正文 (" + err.Error() + ")。用 --title 和 --body 或 --body-file 写明 Closes #N。"
			case !issueRef.MatchString(text) && pr.verb == "merge":
				return "要合并的 PR 标题和正文都没引用 issue。先 gh pr edit 在正文补上 Closes #N, 再合并。"
			case !issueRef.MatchString(text):
				return "PR 的标题或正文要引用 issue (#N 或 issue 链接)。没有 issue 先 gh issue create, 再在正文写 Closes #N。"
			}
		}
	}
	return ""
}

// pstackGate runs the rules for a request of the connection that owns key.
func (s *Server) pstackGate(c *reqCtx, key string, lvl PstackLevel, x *gateCtx) error {
	if lvl == PstackOff {
		return nil
	}
	x.task = s.tasks.get(key, x.step)
	for _, r := range gateRules {
		msg := r.msg(x)
		if msg == "" {
			continue
		}
		s.pstackEvent(c, r.id, lvl, x.req)
		if lvl == PstackEnforce {
			return errf(proto.CodeDenied, "pstack 强制, 这次请求没有执行: "+msg)
		}
		if r.id != "mode" || !x.task.warned {
			s.collab.push(key, "pstack 提示: "+msg)
		}
		if r.id == "mode" {
			s.tasks.warn(key, x.step)
		}
	}
	return nil
}

// pstackEvent logs a broken rule; the observe page lists it as a problem.
func (s *Server) pstackEvent(c *reqCtx, rule string, lvl PstackLevel, g gateReq) {
	if s.Events == nil {
		return
	}
	e := s.eventBase(c, time.Now())
	e.Op, e.Act, e.Via, e.Path, e.Cmd = "pstack", rule, string(lvl), g.path, clip(redact(g.cmd), cmdMax)
	s.Events.Add(func() []Event { return []Event{e} })
}

// pushedMain is the protected branch a git push in sc targets, or "". A
// checkout or switch earlier in the same line counts as the current branch.
func pushedMain(sc script, execDir string) string {
	dir, switched := sc.Dir, ""
	for _, seg := range shellSegments(sc.Text) {
		w := command(seg)
		if len(w) > 1 && (path.Base(w[0]) == "cd" || path.Base(w[0]) == "pushd") {
			dir = joinDir(dir, w[1])
			continue
		}
		if len(w) < 2 || path.Base(w[0]) != "git" {
			continue
		}
		at, i := dir, 1
		for ; i < len(w) && strings.HasPrefix(w[i], "-"); i++ {
			if (w[i] == "-C" || w[i] == "-c") && i+1 < len(w) {
				if w[i] == "-C" {
					at = joinDir(at, w[i+1])
				}
				i++
			}
		}
		if i >= len(w) {
			continue
		}
		sub, pos, all := w[i], []string{}, false
		for j := i + 1; j < len(w); j++ {
			switch a := w[j]; {
			case a == "--":
				j = len(w)
			case a == "--all" || a == "--mirror":
				all = true
			case a == "--repo" || a == "-o" || a == "--push-option" || a == "--receive-pack" || a == "--exec":
				j++
			case strings.HasPrefix(a, "-") || strings.HasPrefix(a, redirMark):
			default:
				pos = append(pos, a)
			}
		}
		if sub == "checkout" || sub == "switch" {
			if len(pos) > 0 && !hasStr(w[i:], "--") {
				switched = pos[0]
			}
			continue
		}
		if sub != "push" {
			continue
		}
		if all {
			return "所有分支 (--all / --mirror)"
		}
		repo := resolveShell(execDir, at, "")
		prot := protectedBranches(repo, !sc.Remote)
		cur := switched
		if cur == "" && !sc.Remote {
			cur, _ = git(repo, "symbolic-ref", "--short", "-q", "HEAD")
		}
		refs := []string{"HEAD"}
		if len(pos) > 1 {
			refs = pos[1:]
		}
		for _, ref := range refs {
			ref = strings.TrimPrefix(ref, "+")
			if k := strings.LastIndexByte(ref, ':'); k >= 0 {
				ref = ref[k+1:]
			}
			if ref == "HEAD" {
				ref = cur
			}
			if ref = strings.TrimPrefix(ref, "refs/heads/"); prot[ref] {
				return ref
			}
		}
	}
	return ""
}

// protectedBranches: main, master and the remote's default branch.
func protectedBranches(repo string, local bool) map[string]bool {
	out := map[string]bool{"main": true, "master": true}
	if local {
		if h, err := git(repo, "symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"); err == nil {
			out[strings.TrimPrefix(h, "origin/")] = true
		}
	}
	return out
}

var issueRef = regexp.MustCompile(`(^|[^&\w])#\d+\b|github\.com/[\w.-]+/[\w.-]+/issues/\d+`)

// ghPR is one gh pr create / merge in a command line.
type ghPR struct {
	verb, dir                 string
	title, body, bodyFile, id string
	hasBody, hasFile          bool
}

func ghPRs(sc script) []ghPR {
	var out []ghPR
	dir := sc.Dir
	for _, seg := range shellSegments(sc.Text) {
		w := command(seg)
		if len(w) > 1 && (path.Base(w[0]) == "cd" || path.Base(w[0]) == "pushd") {
			dir = joinDir(dir, w[1])
			continue
		}
		if len(w) < 3 || path.Base(w[0]) != "gh" {
			continue
		}
		verb := w[2]
		switch {
		case w[1] == "pr" && (verb == "create" || verb == "merge"):
		case w[1] == "issue" && verb == "create":
			verb = "issue"
		default:
			continue
		}
		pr := ghPR{verb: verb, dir: dir}
		for j := 3; j < len(w); j++ {
			a, val := w[j], ""
			if k := strings.IndexByte(a, '='); strings.HasPrefix(a, "--") && k > 0 {
				a, val = a[:k], a[k+1:]
			} else if j+1 < len(w) {
				val = w[j+1]
			}
			takes := !strings.Contains(w[j], "=")
			switch a {
			case "-t", "--title":
				pr.title = val
			case "-b", "--body":
				pr.body, pr.hasBody = val, true
			case "-F", "--body-file":
				pr.bodyFile, pr.hasFile = val, true
			case "-R", "--repo", "-B", "--base", "-H", "--head", "-l", "--label", "-a", "--assignee", "-r", "--reviewer", "-m", "--milestone", "-p", "--project", "-T", "--template", "--subject", "--match-head-commit", "-A", "--author-email":
			default:
				if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, redirMark) && pr.id == "" {
					pr.id = a
				}
				continue
			}
			if takes {
				j++
			}
		}
		out = append(out, pr)
	}
	return out
}

var catSub = regexp.MustCompile(`^\$\(\s*cat\s+([^)\s]+)\s*\)$`)

// text is the PR's title and body as far as the gate can see them.
func (pr ghPR) text(sc script, x *gateCtx) (string, error) {
	if pr.verb == "merge" {
		if sc.Remote {
			return "", errors.New("PR 在别的机器上合并")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		args := []string{"pr", "view", "--json", "title,body", "-q", `.title + "\n" + .body`}
		if pr.id != "" {
			args = append(args[:2], append([]string{pr.id}, args[2:]...)...)
		}
		cmd := exec.CommandContext(ctx, "gh", args...)
		cmd.Dir = resolveShell(x.execDir, pr.dir, "")
		out, err := cmd.Output()
		if err != nil {
			return "", errors.New("gh pr view 失败")
		}
		return string(out), nil
	}
	text := pr.title + "\n" + pr.body
	if m := catSub.FindStringSubmatch(pr.body); m != nil && !sc.Remote {
		b, err := os.ReadFile(resolveShell(x.execDir, pr.dir, m[1]))
		if err != nil {
			return "", errors.New("读不到 " + m[1])
		}
		text += "\n" + string(b)
	}
	switch {
	case pr.hasFile && pr.bodyFile == "-":
		text += "\n" + x.req.stdin + "\n" + sc.Text // heredoc or piped stdin
	case pr.hasFile && !sc.Remote:
		b, err := os.ReadFile(resolveShell(x.execDir, pr.dir, pr.bodyFile))
		if err != nil {
			return "", errors.New("读不到 " + pr.bodyFile)
		}
		text += "\n" + string(b)
	}
	return text, nil
}

// pstackProblem describes a logged pstack event for the task's problem list.
func pstackProblem(e *Event) string {
	what := "已拒绝"
	if e.Via == string(PstackHint) {
		what = "已提示"
	}
	for _, r := range gateRules {
		if r.id == e.Act {
			what = r.label + ", " + what
		}
	}
	if d := firstOf(e.Path, e.Cmd); d != "" {
		what += ": " + clip(d, 100)
	}
	return what
}
