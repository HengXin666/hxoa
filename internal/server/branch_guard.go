package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Branch guard (#77): one branch per task, and a heads-up when the mainline
// moved on. A worker's shared branch hxoa/<label>-<id> hosted several PRs and
// one push overwrote another task's PR; work also started on a stale base.
//
//   - Declaring a plan with an issue moves a clean worker off its shared branch
//     onto hxoa/<label>-<id>-i<N>, cut from the latest origin/<mainline>.
//   - git push and gh pr create first fetch and say how far origin/<mainline>
//     is past the branch base and which files both sides touched. Hint only:
//     nothing is rebased.
//   - git push to a branch whose open PR belongs to another issue, and gh pr
//     create on a branch that already has an open PR, are refused.

const guardTimeout = 20 * time.Second

// taskSuffix is the per-task part of a branch name.
var taskSuffix = regexp.MustCompile(`-i\d+$`)

// taskBranch is the branch for issue n of a worker whose shared branch is shared.
func taskBranch(shared string, n int) string {
	return taskSuffix.ReplaceAllString(shared, "") + "-i" + strconv.Itoa(n)
}

// ownBranch: the worker's shared branch or one of its per-task branches.
func ownBranch(cur, shared string) bool {
	return cur == shared || taskSuffix.ReplaceAllString(cur, "") == shared
}

var issueNumRe = regexp.MustCompile(`(?:#|/issues/)(\d+)\s*$`)

// issueNum reads N from "#N", "owner/name#N" or an issue URL; 0 when none.
func issueNum(s string) int {
	m := issueNumRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// gitWait is git with a deadline, for anything that touches the network.
func gitWait(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), guardTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, errors.New(firstNonEmptyStr(s, err.Error()))
	}
	return s, nil
}

func firstNonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// mainline is origin's default branch, or "" when the repo has no origin.
func mainline(dir string) string {
	if h, err := git(dir, "symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"); err == nil && h != "" {
		return strings.TrimPrefix(h, "origin/")
	}
	if _, err := git(dir, "remote", "get-url", "origin"); err != nil {
		return ""
	}
	for _, b := range []string{"main", "master"} {
		if _, err := git(dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b); err == nil {
			return b
		}
	}
	return "main"
}

// staleBase is how far origin/<main> is past the merge base of HEAD.
type staleBase struct {
	Main    string
	Behind  int
	Overlap []string // files changed both upstream and here (committed or not)
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// staleness compares HEAD and the working tree with origin/<main> as last
// fetched. It does not fetch.
func staleness(dir, main string) staleBase {
	st := staleBase{Main: main}
	up := "origin/" + main
	n, err := git(dir, "rev-list", "--count", "HEAD.."+up)
	if err != nil {
		return st
	}
	st.Behind, _ = strconv.Atoi(n)
	if st.Behind == 0 {
		return st
	}
	mb, err := git(dir, "merge-base", "HEAD", up)
	if err != nil {
		return st
	}
	theirs, _ := git(dir, "diff", "--name-only", mb, up)
	mine, _ := git(dir, "diff", "--name-only", mb, "HEAD")
	local := append(lines(mine), changedFiles(dir)...)
	for _, f := range lines(theirs) {
		if slices.Contains(local, f) && !slices.Contains(st.Overlap, f) {
			st.Overlap = append(st.Overlap, f)
		}
	}
	slices.Sort(st.Overlap)
	return st
}

func (st staleBase) hint() string {
	if st.Behind == 0 {
		return ""
	}
	up := "origin/" + st.Main
	msg := fmt.Sprintf("%s 比本分支的基点多 %d 个提交", up, st.Behind)
	if len(st.Overlap) > 0 {
		shown := st.Overlap
		if len(shown) > 8 {
			shown = shown[:8]
		}
		msg += fmt.Sprintf(", 其中 %d 个文件你也改了, 容易冲突: %s", len(st.Overlap), strings.Join(shown, ", "))
		if len(st.Overlap) > len(shown) {
			msg += " ..."
		}
	} else {
		msg += ", 和你改的文件没有重叠"
	}
	return msg + "。建议先 hxoa git rebase " + up + " (hxoa 只提示, 不会自动变基)"
}

// fetchMain updates origin/<main>; errors are ignored (offline still works on the last fetch).
func fetchMain(dir, main string) {
	gitWait(dir, "fetch", "-q", "origin", main)
}

// onPlanBranch runs when a plan with an issue is declared: a clean worker on
// its shared branch (or an earlier task branch) moves to the task's own
// branch cut from the latest origin/<main>. Returns notes for the agent.
func onPlanBranch(root, shared, issue string) []string {
	n := issueNum(issue)
	if n == 0 || shared == "" {
		return nil
	}
	main := mainline(root)
	if main == "" {
		return nil // no remote: the panel merges the worker branch locally
	}
	cur, _ := git(root, "symbolic-ref", "--short", "-q", "HEAD")
	want := taskBranch(shared, n)
	fetchMain(root, main)
	var notes []string
	if cur != want && ownBranch(cur, shared) {
		worktreeMu.Lock()
		dirty, _ := git(root, "status", "--porcelain")
		switch {
		case dirty != "":
			notes = append(notes, fmt.Sprintf("工作树有未提交的改动, 没有切到本任务的分支 %s。收好改动后: git checkout -b %s origin/%s", want, want, main))
		default:
			var err error
			if _, e := git(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+want); e == nil {
				_, err = git(root, "checkout", "-q", want)
			} else {
				_, err = git(root, "checkout", "-q", "--no-track", "-b", want, "origin/"+main)
			}
			if err != nil {
				notes = append(notes, "切到本任务的分支 "+want+" 失败: "+err.Error())
			} else {
				notes = append(notes, fmt.Sprintf("每个任务一条分支: 已切到 %s (从 origin/%s 切出, 原分支 %s 不动)。推送用 git push -u origin %s, 不要再推共享分支", want, main, firstNonEmptyStr(cur, shared), want))
			}
		}
		worktreeMu.Unlock()
	}
	if h := staleness(root, main).hint(); h != "" {
		notes = append(notes, h)
	}
	return notes
}

// openPR is a pull request as gh pr list reports it.
type openPR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

// refersTo: the PR's title or body names issue n.
func (p openPR) refersTo(n int) bool {
	re := regexp.MustCompile(`(^|[^&\w])#` + strconv.Itoa(n) + `\b|/issues/` + strconv.Itoa(n) + `\b`)
	return re.MatchString(p.Title + "\n" + p.Body)
}

// foreignPR is the first open PR that is not for issue n; nil when n is unknown.
func foreignPR(prs []openPR, n int) *openPR {
	if n == 0 {
		return nil
	}
	for i := range prs {
		if !prs[i].refersTo(n) {
			return &prs[i]
		}
	}
	return nil
}

// listOpenPRs asks gh for the open PRs whose head is branch.
var listOpenPRs = func(dir, repo, branch string) ([]openPR, error) {
	ctx, cancel := context.WithTimeout(context.Background(), guardTimeout)
	defer cancel()
	args := []string{"pr", "list", "--head", branch, "--state", "open", "--json", "number,url,title,body"}
	if repo != "" {
		args = append(args, "-R", repo)
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var prs []openPR
	return prs, json.Unmarshal(out, &prs)
}

// branchOp is a git push or gh pr create found in a command line.
type branchOp struct {
	pr     bool   // gh pr create, else git push
	dir    string // cd in effect
	branch string // explicit target (push refspec / --head), "" for the current branch
	repo   string // gh pr create -R/--repo 或 GH_REPO=, "" 为当前目录的仓库
}

func branchOps(sc script) []branchOp {
	var out []branchOp
	dir := sc.Dir
	var env ghRepoEnv
	for _, seg := range shellSegments(sc.Text) {
		w := command(seg)
		if env.step(seg, w) {
			continue
		}
		if len(w) > 1 && (path.Base(w[0]) == "cd" || path.Base(w[0]) == "pushd") {
			dir = joinDir(dir, w[1])
			continue
		}
		if len(w) >= 3 && path.Base(w[0]) == "gh" && w[1] == "pr" && w[2] == "create" {
			op := branchOp{pr: true, dir: dir, repo: env.repo(seg)}
			for j := 3; j < len(w); j++ {
				if (w[j] == "-H" || w[j] == "--head") && j+1 < len(w) {
					op.branch = w[j+1]
				} else if v, ok := strings.CutPrefix(w[j], "--head="); ok {
					op.branch = v
				} else if (w[j] == "-R" || w[j] == "--repo") && j+1 < len(w) {
					op.repo = strings.Trim(w[j+1], `'"`)
				} else if v, ok := strings.CutPrefix(w[j], "--repo="); ok {
					op.repo = strings.Trim(v, `'"`)
				}
			}
			out = append(out, op)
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
		if i >= len(w) || w[i] != "push" {
			continue
		}
		op := branchOp{dir: at}
		var pos []string
		for j := i + 1; j < len(w); j++ {
			switch a := w[j]; {
			case a == "-o" || a == "--push-option" || a == "--repo" || a == "--receive-pack" || a == "--exec":
				j++
			case strings.HasPrefix(a, "-") || strings.HasPrefix(a, redirMark):
			default:
				pos = append(pos, a)
			}
		}
		if len(pos) > 1 {
			ref := strings.TrimPrefix(pos[len(pos)-1], "+")
			if k := strings.LastIndexByte(ref, ':'); k >= 0 {
				ref = ref[k+1:]
			}
			if ref = strings.TrimPrefix(ref, "refs/heads/"); ref != "HEAD" {
				op.branch = ref
			}
		}
		out = append(out, op)
	}
	return out
}

// guardVerdict decides one op against the open PRs on its target branch.
// refuse is the reason to stop; note is a heads-up.
func guardVerdict(op branchOp, branch string, prs []openPR, issue int, main string) (refuse, note string) {
	if len(prs) == 0 {
		return "", ""
	}
	p := prs[0]
	fresh := "git checkout -b <新分支> origin/" + main
	if issue > 0 {
		fresh = "git checkout -b " + taskBranch(taskSuffix.ReplaceAllString(branch, ""), issue) + " origin/" + main
	}
	if op.pr {
		return fmt.Sprintf("分支 %s 已经有开着的 PR #%d (%s), 一条分支只放一个任务的 PR。新任务换一条分支: %s, 提交后再 gh pr create; 要更新那个 PR 就直接 git push", branch, p.Number, p.URL, fresh), ""
	}
	if f := foreignPR(prs, issue); f != nil {
		return fmt.Sprintf("分支 %s 上开着的 PR #%d (%s) 属于别的任务 (没引用本任务的 #%d), 推上去会覆盖它。换一条分支: %s; 确实是同一任务: hxoa git --skip-check push ...", branch, f.Number, f.URL, issue, fresh), ""
	}
	if issue == 0 {
		return "", fmt.Sprintf("分支 %s 已有开着的 PR #%d (%s); 确认这次推送属于那个任务, 不是就换一条分支: %s", branch, p.Number, p.URL, fresh)
	}
	return "", ""
}

// branchGuard checks git push / gh pr create in an exec: a stale base becomes
// a hint printed ahead of the command's own output, a push onto another
// task's PR is refused.
func (s *Server) branchGuard(c *reqCtx, req *proto.ExecReq) error {
	if !isPush(req.Cmd) && !strings.Contains(req.Cmd, "pr create") {
		return nil
	}
	execDir := filepath.Join(c.root, filepath.FromSlash(cleanRel(req.Dir)))
	issue := issueNum(s.activity.planIssue(s.actWhoOf(c).key()))
	var notes []string
	seen := map[string]bool{}
	for _, sc := range scriptsOf(req.Cmd, req.Stdin) {
		if sc.Remote {
			continue
		}
		for _, op := range branchOps(sc) {
			dir := resolveShell(execDir, op.dir, "")
			if !isGitWorktree(dir) {
				continue
			}
			if op.repo != "" && !sameRepo(op.repo, originSlug(dir)) {
				continue // 跨仓开 PR: 当前目录的分支和主线说明不了那个仓库
			}
			branch := op.branch
			if branch == "" {
				branch, _ = git(dir, "symbolic-ref", "--short", "-q", "HEAD")
			}
			main := mainline(dir)
			if branch == "" || main == "" || branch == main {
				continue
			}
			key := dir + "\x00" + branch
			if seen[key] {
				continue
			}
			seen[key] = true
			fetchMain(dir, main)
			if h := staleness(dir, main).hint(); h != "" {
				notes = append(notes, h)
			}
			prs, err := listOpenPRs(dir, op.repo, branch)
			if err != nil {
				continue // no gh or no network: the stale hint still helps
			}
			refuse, note := guardVerdict(op, branch, prs, issue, main)
			if refuse != "" && !req.SkipCheck {
				return errf(proto.CodeDenied, "hxoa 分支守卫, 这次命令没有执行: "+refuse)
			}
			if note != "" {
				notes = append(notes, note)
			}
		}
	}
	if len(notes) > 0 {
		var b strings.Builder
		for _, n := range notes {
			b.WriteString("printf '%s\\n' " + shQuote("hxoa 分支守卫: "+n) + " >&2\n")
		}
		req.Cmd = b.String() + req.Cmd
	}
	return nil
}

// isGitWorktree: dir is inside a git work tree (not necessarily its top).
func isGitWorktree(dir string) bool {
	out, err := git(dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// worktreeBranch is the branch a worker's worktree is on now; per-task
// branches move it off workerBranch.
func worktreeBranch(dir string, t *Token) string {
	if b, err := git(dir, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && b != "" {
		return b
	}
	return workerBranch(t)
}

// originSlug is owner/name of dir's origin remote, "" if unknown.
func originSlug(dir string) string {
	out, err := git(dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	if m := ghRemote.FindStringSubmatch(strings.TrimSpace(out)); m != nil {
		return m[1]
	}
	return ""
}

// sameRepo compares owner/name slugs (a bare name matches any owner); an unknown origin counts as different.
func sameRepo(want, have string) bool {
	if have == "" {
		return false
	}
	want, have = strings.ToLower(strings.TrimSuffix(want, ".git")), strings.ToLower(have)
	if !strings.Contains(want, "/") {
		return strings.HasSuffix(have, "/"+want)
	}
	return want == have
}
