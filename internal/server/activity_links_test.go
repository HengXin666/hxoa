package server

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRefsIn(t *testing.T) {
	cases := []struct {
		text string
		bare bool
		want string // repo#num:kind, space separated
	}{
		{"https://github.com/HengXin666/hxoa/pull/34\n", false, "HengXin666/hxoa#34:pr"},
		{"gh issue create ... -> https://github.com/a/b/issues/7", false, "a/b#7:issue"},
		{"cd infra/hxoa && gh pr merge 12 --squash", false, "#12:pr"},
		{"gh pr view 5 -R o/r --json title", false, "o/r#5:pr"},
		{"git switch -c feat/33-activity-links", false, "#33:issue"},
		{"git worktree add .wt/x -b fix/9_crash", false, "#9:issue"},
		{"gh pr create --body 'Closes #21'", false, "#21:issue"},
		{"开 issue #40, 分支 x", true, "#40:issue"},
		{"按 #535 的约定", true, "#535:"},
		{"按 #535 的约定", false, ""},
		{"color: #fff; a&#39;b", true, ""},
		{"ls -la", false, ""},
	}
	for _, c := range cases {
		var got []string
		for _, r := range refsIn(c.text, c.bare) {
			got = append(got, r.repo+"#"+strconv.Itoa(r.num)+":"+r.kind)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%q: got %q want %q", c.text, g, c.want)
		}
	}
}

func TestExecDir(t *testing.T) {
	if d := execDir("/w", "", "cd infra/hxoa && gh pr list"); d != "/w/infra/hxoa" {
		t.Fatal(d)
	}
	if d := execDir("/w", "sub", "git status"); d != "/w/sub" {
		t.Fatal(d)
	}
	if d := execDir("/w", "", "cd /abs/repo; ls"); d != "/abs/repo" {
		t.Fatal(d)
	}
}

// A lane's commands and checkpoints become links with GitHub's title and
// state; the first snapshot answers at once and the titles follow.
func TestActivityLinks(t *testing.T) {
	a := &activity{gh: newGhLinks()}
	a.gh.run = func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
		switch {
		case name == "git" && dir == "/w/repo":
			return []byte("git@github.com:o/r.git\n"), nil
		case name == "gh" && args[1] == "repos/o/r/issues/33":
			return []byte(`{"title":"实时活动显示 issue","state":"open","html_url":"https://github.com/o/r/issues/33"}`), nil
		case name == "gh" && args[1] == "repos/o/r/issues/34":
			return []byte(`{"title":"feat: links","state":"closed","html_url":"https://github.com/o/r/pull/34","pull_request":{"merged_at":"2026-01-01T00:00:00Z"}}`), nil
		}
		if name == "gh" && !strings.Contains(args[1], "x/y") {
			return []byte(`{"message":"Not Found"}`), errors.New("exit status 1")
		}
		return nil, errors.New("no")
	}
	w := actWho{Tok: "t", Label: "hark", WS: "w"}
	t0 := time.Now()
	a.execStart(w, t0, "cd repo && git switch -c feat/33-x", "/w/repo", false)
	a.ckpt(w, t0.Add(time.Second), Ckpt{Phase: "impl", Decision: "开 PR #34"}, nil)
	a.addRefs(w.key(), refsIn("https://github.com/x/y/pull/2", false), "/w/repo", t0.Add(2*time.Second))
	a.ckpt(w, t0.Add(3*time.Second), Ckpt{Phase: "impl", Decision: "顺手看了 #99"}, nil)

	var links []ActLink
	for i := 0; i < 100; i++ {
		links = a.snapshot(time.Now()).Agents[0].Links
		if len(links) == 3 && links[1].Title != "" && links[2].Title != "" {
			// #99 is gone once GitHub says it does not exist; x/y#2 stays unresolved
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(links) != 3 {
		t.Fatalf("links: %+v", links)
	}
	if l := links[0]; l.Repo != "x/y" || l.Num != 2 || l.Title != "" || l.URL != "https://github.com/x/y/issues/2" {
		t.Errorf("unresolved link: %+v", l)
	}
	if l := links[1]; l.Num != 34 || l.Kind != "pr" || l.State != "merged" || l.URL != "https://github.com/o/r/pull/34" {
		t.Errorf("pr: %+v", l)
	}
	if l := links[2]; l.Num != 33 || l.Kind != "issue" || l.State != "open" || l.Title != "实时活动显示 issue" {
		t.Errorf("issue: %+v", l)
	}
}
