package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseChecksAndApplicable(t *testing.T) {
	cs := parseChecks(`checks:
  - name: typecheck
    run: npm run typecheck
    paths: [protocol, server]
  - name: "go test"
    run: 'go test ./...'
    timeout: 30
  - name: broken
`)
	if len(cs) != 2 || cs[0].Run != "npm run typecheck" || !reflect.DeepEqual(cs[0].Paths, []string{"protocol", "server"}) || cs[1].Timeout != 30 || cs[1].Name != "go test" {
		t.Fatalf("parse: %+v", cs)
	}
	if got := applicable(cs, []string{"client/web/x.ts"}); len(got) != 1 || got[0].Name != "go test" {
		t.Fatalf("paths filter: %+v", got)
	}
	if got := applicable(cs, []string{"server/a.ts"}); len(got) != 2 {
		t.Fatalf("hit: %+v", got)
	}
	for cmd, want := range map[string]bool{"git commit -m x": true, "git add -A && git -c a=b commit -q": true, "git log": false, "echo commit": false, "cd a && git commit -q": true, "FOO=1 git commit": true, "grep 'git commit' x": false, "echo x git commit": false} {
		if isCommit(cmd) != want {
			t.Fatalf("isCommit(%q)", cmd)
		}
	}
}

func TestGateScript(t *testing.T) {
	dir := t.TempDir()
	run := func(checks []Check) (int, string) {
		s, _ := gateScript(checks, "touch committed")
		cmd := exec.Command("bash", "-c", s)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return code, string(out)
	}
	code, out := run([]Check{{Name: "ok", Run: "true", Timeout: 5}, {Name: "bad one", Run: "false", Timeout: 5}})
	if code != gateFailCode || !reflect.DeepEqual(failedOf(out), []string{"bad_one"}) {
		t.Fatalf("refused: %d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "committed")); err == nil {
		t.Fatal("command ran after a failed check")
	}
	if code, out := run([]Check{{Name: "ok", Run: "true", Timeout: 5}}); code != 0 {
		t.Fatalf("pass: %d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "committed")); err != nil {
		t.Fatal("command did not run")
	}
}
