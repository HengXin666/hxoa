package server

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// 合并别的仓库的 PR (-R / --repo / GH_REPO=) 时, 门禁要按那个仓库读标题正文 (HX-AIOA#1697 后 HX-Workflows#46 被拦)。
func TestPstackMergeCrossRepo(t *testing.T) {
	var got [][]string
	old := ghPRView
	defer func() { ghPRView = old }()
	ghPRView = func(_ context.Context, _ string, args []string) ([]byte, error) {
		got = append(got, args)
		if !slices.Contains(args, "o/other") {
			return nil, errors.New("not found") // 当前目录的仓库里没有这个 PR
		}
		return []byte("fix: x\nCloses o/main#1697\n"), nil
	}
	dir := t.TempDir()
	for _, c := range []string{
		`gh pr merge 46 -R o/other --squash`,
		`gh pr merge 46 --repo o/other --squash`,
		`gh pr merge 46 --repo=o/other --squash`,
		`GH_REPO=o/other gh pr merge 46 --squash`,
		"export GH_REPO=o/other\ngh pr merge 46 --squash",
		"export GH_REPO='o/other'; gh pr merge 46 --squash",
		"GH_REPO=o/other\nexport GH_REPO\ngh pr merge 46 --squash",
		"declare -x GH_REPO=o/other && gh pr merge 46 --squash",
	} {
		if m := gateFor(t, dir, c, ""); m != "" {
			t.Errorf("refused %s: %s", c, m)
		}
	}
	for _, a := range got {
		if a[2] != "46" || !slices.Contains(a, "-R") {
			t.Errorf("gh args %v", a)
		}
	}
	for _, c := range []string{`gh pr merge 46 --squash`, "export GH_REPO=o/other\nunset GH_REPO\ngh pr merge 46 --squash"} {
		if m := gateFor(t, dir, c, ""); !strings.Contains(m, "读不到") {
			t.Errorf("same-repo miss not reported: %s: %q", c, m)
		}
	}
	if m := gateFor(t, dir, `gh pr merge 46 --squash`, ""); !strings.Contains(m, "读不到") {
		t.Errorf("same-repo miss not reported: %q", m)
	}
}

func TestPstackMergeCrossRepoNoIssue(t *testing.T) {
	old := ghPRView
	defer func() { ghPRView = old }()
	ghPRView = func(context.Context, string, []string) ([]byte, error) { return []byte("fix: x\n没引用\n"), nil }
	if m := gateFor(t, t.TempDir(), `gh pr merge 46 -R o/other --squash`, ""); !strings.Contains(m, "没引用 issue") {
		t.Errorf("cross-repo merge without issue allowed: %q", m)
	}
}

func TestBranchOpsRepo(t *testing.T) {
	cases := map[string]string{
		`gh pr create -R o/other -t x -b 'Closes #1'`:                             "o/other",
		`gh pr create --repo=o/other -t x -b 'Closes #1'`:                         "o/other",
		`GH_REPO=o/other gh pr create -t x -b 'Closes #1'`:                        "o/other",
		`gh pr create -t x -b 'Closes #1'`:                                        "",
		"export GH_REPO=o/other\ngh pr create -t x -b 'Closes #1'":                "o/other",
		"GH_REPO=o/other\nexport GH_REPO\ngh pr create -t x -b 'Closes #1'":       "o/other",
		"GH_REPO=o/other\ngh pr create -t x -b 'Closes #1'":                       "",
		"export GH_REPO=o/other\nunset GH_REPO\ngh pr create -t x -b 'Closes #1'": "",
		"export GH_REPO=o/other\nGH_REPO=o/x gh pr create -t x -b 'Closes #1'":    "o/x",
	}
	for c, want := range cases {
		ops := branchOps(script{Text: c})
		if len(ops) != 1 || ops[0].repo != want {
			t.Errorf("%s: %+v", c, ops)
		}
	}
}

func TestSameRepoOrigin(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	git(dir, "init", "-q")
	git(dir, "remote", "add", "origin", "https://github.com/O/Main.git")
	if s := originSlug(dir); s != "O/Main" {
		t.Fatalf("origin slug %q", s)
	}
	if !sameRepo("o/main", originSlug(dir)) || !sameRepo("Main", originSlug(dir)) {
		t.Error("same repo not matched")
	}
	if sameRepo("o/other", originSlug(dir)) || sameRepo("o/x", "") {
		t.Error("other repo matched")
	}
}
