package server

import (
	"strings"
	"testing"
	"time"
)

func TestChainNudge(t *testing.T) {
	home, repo := fakeHome(t)
	l := &EventLog{}
	l.layout.cur, l.layout.at = buildLayout([]string{home}), time.Now()
	var got []string
	notify := func(tok, msg string) { got = append(got, tok+": "+msg) }
	base := Event{Tok: "s", Root: repo}

	// an exec that only cds into the repo and greps a source file
	l.nudge("c", notify, l.execPlaces(base, home, obsCtx{cmd: "cd src/deep && grep -n x f.go"}))
	if len(got) != 1 || !strings.Contains(got[0], "c: 你在 R 里动手了") || !strings.Contains(got[0], home+"/AGENTS.md") {
		t.Fatalf("first exec: %q", got)
	}
	l.nudge("c", notify, l.execPlaces(base, home, obsCtx{cmd: "cat src/deep/f.go"}))
	if len(got) != 1 {
		t.Fatalf("told twice: %q", got)
	}

	// another connection of the same session that read the whole chain first is not told
	read := func(p string) Event {
		real := realPath(p)
		r := l.layout.cur.repoOf(real, repo, home)
		return Event{Tok: "s", Op: "read", Real: real, Repo: &r}
	}
	evs := []Event{read(home + "/AGENTS.md"), read(home + "/blog/AGENTS.md"), read(repo + "/AGENTS.md"), read(repo + "/src/AGENTS.md")}
	l.nudge("d", notify, append(evs, l.execPlaces(base, home, obsCtx{cmd: "sed -n 1,9p src/deep/f.go"})...))
	if len(got) != 1 {
		t.Fatalf("read chain still told: %q", got)
	}
}
