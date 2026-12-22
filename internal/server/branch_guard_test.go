package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskBranchNaming(t *testing.T) {
	cases := []struct {
		shared string
		n      int
		want   string
	}{
		{"hxoa/agent-6-46407fb8", 77, "hxoa/agent-6-46407fb8-i77"},
		{"hxoa/agent-6-46407fb8-i12", 77, "hxoa/agent-6-46407fb8-i77"},
	}
	for _, c := range cases {
		if got := taskBranch(c.shared, c.n); got != c.want {
			t.Errorf("taskBranch(%q, %d) = %q, want %q", c.shared, c.n, got, c.want)
		}
	}
	if !ownBranch("hxoa/a-1-i3", "hxoa/a-1") || !ownBranch("hxoa/a-1", "hxoa/a-1") || ownBranch("feature/x", "hxoa/a-1") {
		t.Fatal("ownBranch")
	}
	for in, want := range map[string]int{"#77": 77, "HengXin666/hxoa#5": 5, "https://github.com/HengXin666/hxoa/issues/12": 12, "": 0, "none": 0} {
		if got := issueNum(in); got != want {
			t.Errorf("issueNum(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestPlanMovesCleanWorkerToTaskBranchFromLatestMain(t *testing.T) {
	up, repo, run := homeRepos(t)
	shared := "hxoa/agent-2-abc"
	run(repo, "checkout", "-q", "-b", shared)
	// main moves on after the worker branch was cut
	os.WriteFile(filepath.Join(up, "a.md"), []byte("a2\n"), 0o644)
	run(up, "commit", "-qam", "2")

	notes := onPlanBranch(repo, shared, "https://github.com/o/r/issues/77")
	cur, _ := git(repo, "symbolic-ref", "--short", "HEAD")
	if cur != shared+"-i77" {
		t.Fatalf("on %q, notes %q", cur, notes)
	}
	head, _ := git(repo, "rev-parse", "HEAD")
	upHead, _ := git(up, "rev-parse", "HEAD")
	if head != upHead {
		t.Fatal("task branch not cut from the latest origin/main")
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "已切到 "+shared+"-i77") {
		t.Fatalf("notes %q", notes)
	}
	// declaring the same plan again keeps the branch and says nothing new
	if again := onPlanBranch(repo, shared, "#77"); len(again) != 0 {
		t.Fatalf("again %q", again)
	}
}

func TestPlanLeavesDirtyWorkerAndForeignBranchAlone(t *testing.T) {
	_, repo, run := homeRepos(t)
	shared := "hxoa/agent-2-abc"
	run(repo, "checkout", "-q", "-b", shared)
	os.WriteFile(filepath.Join(repo, "a.md"), []byte("wip\n"), 0o644)
	notes := onPlanBranch(repo, shared, "#9")
	if cur, _ := git(repo, "symbolic-ref", "--short", "HEAD"); cur != shared {
		t.Fatalf("dirty worker moved to %q", cur)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "未提交") {
		t.Fatalf("notes %q", notes)
	}
	run(repo, "checkout", "-q", "-b", "fix/mine")
	if notes := onPlanBranch(repo, shared, "#9"); len(notes) != 0 {
		t.Fatalf("own branch of the agent should stay: %q", notes)
	}
}

func TestStalenessCountsAndOverlaps(t *testing.T) {
	up, repo, run := homeRepos(t)
	run(repo, "checkout", "-q", "-b", "work")
	os.WriteFile(filepath.Join(repo, "a.md"), []byte("mine\n"), 0o644) // uncommitted
	os.WriteFile(filepath.Join(repo, "c.md"), []byte("c\n"), 0o644)
	run(repo, "add", "c.md")
	run(repo, "commit", "-qm", "c")
	if h := staleness(repo, "main").hint(); h != "" {
		t.Fatalf("up to date but hinted %q", h)
	}
	os.WriteFile(filepath.Join(up, "a.md"), []byte("a2\n"), 0o644)
	run(up, "commit", "-qam", "2")
	os.WriteFile(filepath.Join(up, "b.md"), []byte("b2\n"), 0o644)
	run(up, "commit", "-qam", "3")
	fetchMain(repo, "main")
	st := staleness(repo, "main")
	if st.Behind != 2 || len(st.Overlap) != 1 || st.Overlap[0] != "a.md" {
		t.Fatalf("%+v", st)
	}
	h := st.hint()
	for _, want := range []string{"2 个提交", "a.md", "hxoa git rebase origin/main"} {
		if !strings.Contains(h, want) {
			t.Fatalf("hint %q lacks %q", h, want)
		}
	}
	if cur, _ := git(repo, "rev-parse", "HEAD"); cur == "" {
		t.Fatal()
	}
	if out, _ := git(repo, "log", "-1", "--format=%s"); out != "c" {
		t.Fatal("staleness must not rebase")
	}
}

func TestGuardVerdict(t *testing.T) {
	other := []openPR{{Number: 70, URL: "https://github.com/o/r/pull/70", Body: "## Why\nCloses #60"}}
	same := []openPR{{Number: 71, URL: "https://github.com/o/r/pull/71", Title: "v1: x", Body: "Closes https://github.com/o/r/issues/77"}}
	push, create := branchOp{}, branchOp{pr: true}
	if r, _ := guardVerdict(push, "hxoa/a-1", other, 77, "main"); !strings.Contains(r, "#70") || !strings.Contains(r, "hxoa/a-1-i77") {
		t.Fatalf("push onto another task's PR: %q", r)
	}
	if r, n := guardVerdict(push, "hxoa/a-1-i77", same, 77, "main"); r != "" || n != "" {
		t.Fatalf("push to own PR: %q %q", r, n)
	}
	if r, n := guardVerdict(push, "hxoa/a-1", other, 0, "main"); r != "" || !strings.Contains(n, "#70") {
		t.Fatalf("unknown task should only warn: %q %q", r, n)
	}
	if r, _ := guardVerdict(create, "hxoa/a-1", same, 77, "main"); !strings.Contains(r, "#71") {
		t.Fatalf("second PR on one branch: %q", r)
	}
	if r, n := guardVerdict(create, "hxoa/a-1", nil, 77, "main"); r != "" || n != "" {
		t.Fatal("no open PR")
	}
	if (openPR{Body: "fixes #777"}).refersTo(77) {
		t.Fatal("#777 is not #77")
	}
}

func TestBranchOpsParse(t *testing.T) {
	ops := branchOps(script{Text: "cd sub && git push -u origin HEAD:hxoa/x-i3 && gh pr create --head hxoa/x-i3 --title t --body 'Closes #3'"})
	if len(ops) != 2 || ops[0].pr || ops[0].dir != "sub" || ops[0].branch != "hxoa/x-i3" || !ops[1].pr || ops[1].branch != "hxoa/x-i3" {
		t.Fatalf("%+v", ops)
	}
	if ops := branchOps(script{Text: "git -C repo push"}); len(ops) != 1 || ops[0].dir != "repo" || ops[0].branch != "" {
		t.Fatalf("%+v", ops)
	}
	if ops := branchOps(script{Text: "git status && echo push"}); len(ops) != 0 {
		t.Fatalf("%+v", ops)
	}
}
