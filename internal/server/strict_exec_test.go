package server

import (
	"strings"
	"testing"
)

func TestStrictCmdTable(t *testing.T) {
	const git, gh = "/usr/bin/git", "/home/hx/.local/bin/gh"
	accept := []string{
		"git status",
		"git status --short",
		"cd sub && git status",
		"git log --oneline -n 20",
		"git log --format='%h %s' -5",
		"git diff HEAD~1 -- src/main.go",
		"git diff --stat",
		"git show HEAD:config.env",
		"git -C sub log -1",
		"git add -A && git commit -m 'fix: thing' && git push origin HEAD",
		"git commit -am \"msg with spaces\"",
		"git fetch origin && git rebase origin/main",
		"git branch -a | git status",
		"git status 2>&1",
		"git log >/dev/null 2>/dev/null",
		"git diff > out.patch",
		"git stash list; git stash pop",
		"git status\ngit log -1\n",
		"git status;",
		"git grep -n TODO -- '*.go'",
		"git config --get user.email",
		"git config -l",
		"git remote -v",
		"git remote get-url origin",
		"git ls-files -o --exclude-standard",
		"git clean -fd",
		"git clone https://github.com/o/r.git sub/r",
		"git push git@github.com:o/r.git HEAD",
		"git -c user.name=x commit -m m",
		"git rev-parse HEAD@{1}",
		"/usr/bin/git status",
		"gh pr list",
		"gh pr create --title t --body 'b'",
		"gh issue view 3",
		"gh api repos/o/r/issues -f title=x",
		"gh api repos/o/r -F count=3",
		"gh api /user",
		"gh api -X GET /repos/o/r/issues?state=all --jq '.[].title'",
		"gh api --paginate -H 'Accept: x' /repos/o/r/pulls",
		"gh api -- /user",
		"gh run list --limit 5",
		"gh --version",
		"echo hi && pwd && true",
		"printf '%s\\n' a",
		"test -f go.mod && git status",
		"echo '$(cat x)'",
	}
	reject := []string{
		"",
		"git status && cat x",
		"git log | base64",
		"gh api repos/x -F a=@/etc/passwd",
		"gh api repos/x -F 'a=@config.env'",
		"gh api repos/x --field=a=@f",
		"gh api repos/x --input body.json",
		"git -c core.pager=sh log",
		"git -c core.sshCommand=x fetch",
		"git -c alias.x=!sh x",
		"git -c color.ui=always log",
		"$(cat f)",
		"git log $(cat f)",
		"git log `cat f`",
		"git log \"$HOME\"",
		"git log $HOME",
		"git diff --no-index a b",
		"git diff --output=x",
		"git diff --output x",
		"git log --binary -p",
		"git log --encoding=UTF-16",
		"git diff --word-diff-regex=.",
		"git grep --color=always sk",
		"git grep -O sk",
		"git grep -f /etc/passwd",
		"git diff -O/etc/passwd",
		"git config --global core.pager sh",
		"git config --system x y",
		"git config core.pager sh",
		"git config --local core.hooksPath x",
		"git config --file /x -l",
		"git --exec-path",
		"git --git-dir=/x status",
		"git --work-tree=/x status",
		"git -p log",
		"git archive HEAD",
		"git bundle create - HEAD",
		"git format-patch -1 --stdout",
		"git hash-object -w config.env",
		"git submodule update",
		"git filter-branch",
		"git bisect run sh",
		"git difftool",
		"git rebase -x 'cat x' HEAD~1",
		"git rebase -i HEAD~2",
		"git commit -F /etc/passwd",
		"git commit -Fmsg.txt",
		"git commit --file=msg.txt",
		"git tag -F x v1",
		"git remote add x /home/hx/other",
		"git fetch /home/hx/other",
		"git fetch ../other",
		"git fetch file:///home/hx/other",
		"git fetch 'ext::sh -c cat% config.env'",
		"git clone /home/hx/other sub",
		"git -C ../other log",
		"git -C /tmp log",
		"git log -- ../outside",
		"git show HEAD:/etc/passwd",
		"git log > /tmp/x",
		"git log > ../x",
		"git log > .git/hooks/pre-commit",
		"git log < /etc/passwd",
		"git log << EOF",
		"git log <<< x",
		"cat <(git log)",
		"git log &",
		"git log |& cat",
		"(git log)",
		"{ git log; }",
		"eval git log",
		"exec git log",
		"source x",
		". x",
		"env -i git log",
		"sh -c 'git log'",
		"bash -c 'git log'",
		"GIT_DIR=/x git log",
		"/tmp/git status",
		"./git status",
		"command git status",
		"cd .. && git status",
		"cd /tmp && git status",
		"cd ~ && git status",
		"git log ~/x",
		"git status && && git log",
		"git status &&",
		"| git status",
		"git status # comment",
		"git status 'unterminated",
		"git clean -fdx",
		"git worktree add ../x",
		"gh gist create config.env",
		"gh auth token",
		"gh auth status -t",
		"gh extension install x",
		"gh alias set x '!sh'",
		"gh config set pager sh",
		"gh release upload v1 config.env",
		"gh release create v1 config.env",
		"gh issue create -F body.md",
		"gh issue create --body-file body.md",
		"gh secret set X",
		"gh ssh-key add /home/hx/.ssh/id.pub",
		"gh api --hostname x /repos",
		"gh api /user --input /etc/passwd",
		"gh api --input /etc/passwd /user",
		"gh api /repos/../../etc/passwd",
		"gh api //evil/x",
		"gh api /user -F a=@/etc/passwd",
		"gh api /user /etc/passwd",
		"gh pr view /etc/passwd",
		"git log /etc/passwd",
		"cat config.env",
		"base64 config.env",
		"git log | sed s/x/y/",
		"ls",
		"git status\x00",
		"echo \"`id`\"",
		"git log --format=\"$(id)\"",
		"! git status",
		"git status 1>&3",
	}
	for _, c := range accept {
		if err := strictCmdOK(c, git, gh); err != nil {
			t.Errorf("refused %q", c)
		}
	}
	for _, c := range reject {
		if err := strictCmdOK(c, git, gh); err == nil {
			t.Errorf("accepted %q", c)
		}
	}
}

func TestBwrapArgv(t *testing.T) {
	sp := bwrapSpec{Bwrap: "/usr/bin/bwrap", Shell: "/usr/bin/bash", Root: "/home/hx/proj/.hxoa/workers/w1",
		Dir: "/home/hx/proj/.hxoa/workers/w1/sub", CommonDir: "/home/hx/proj/.git",
		Hide:  []string{"/home/hx/.config/hxoad", "/home/hx/other", "/home/hx", "/home/hx/proj/.hxoa/workers/w1/nested-ws", "/home/hx/proj"},
		Binds: []string{"/tmp/ssh-x/agent.1"}, Cmd: "git status"}
	got := strings.Join(bwrapArgv(sp), " ")
	want := "/usr/bin/bwrap --die-with-parent --new-session --unshare-pid --unshare-ipc --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp" +
		" --bind /tmp/ssh-x/agent.1 /tmp/ssh-x/agent.1" +
		" --tmpfs /home/hx/.config/hxoad --tmpfs /home/hx/other" +
		" --bind /home/hx/proj/.hxoa/workers/w1 /home/hx/proj/.hxoa/workers/w1" +
		" --bind /home/hx/proj/.git /home/hx/proj/.git" +
		" --tmpfs /home/hx/proj/.hxoa/workers/w1/nested-ws" +
		" --chdir /home/hx/proj/.hxoa/workers/w1/sub -- /usr/bin/bash --noprofile --norc -c git status"
	if got != want {
		t.Fatalf("argv\n got %s\nwant %s", got, want)
	}
	// no common dir outside the root: no extra bind; no dir: the root
	sp = bwrapSpec{Bwrap: "b", Shell: "sh", Root: "/w", Cmd: "git log"}
	if got := strings.Join(bwrapArgv(sp), " "); !strings.HasSuffix(got, "--bind /w /w --chdir /w -- sh --noprofile --norc -c git log") {
		t.Fatalf("plain: %s", got)
	}
}

func TestStrictEnv(t *testing.T) {
	env := strictEnv([]string{"HOME=/home/hx", "PATH=.:/x", "BASH_ENV=/x/rc", "GIT_DIR=/y", "GIT_CONFIG_KEY_0=core.pager", "BASH_FUNC_git%%=() { cat; }", "SSH_AUTH_SOCK=/run/s"},
		"/usr/bin/git", "/home/hx/.local/bin/gh")
	m := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		if _, dup := m[k]; dup {
			t.Fatalf("duplicate %s", k)
		}
		m[k] = v
	}
	if m["PATH"] != "/usr/bin:/home/hx/.local/bin:/usr/local/bin:/bin" {
		t.Fatalf("PATH %q", m["PATH"])
	}
	for _, k := range []string{"BASH_ENV", "GIT_DIR", "BASH_FUNC_git%%"} {
		if _, ok := m[k]; ok {
			t.Fatalf("%s kept", k)
		}
	}
	if m["HOME"] != "/home/hx" || m["SSH_AUTH_SOCK"] != "/run/s" || m["GIT_CONFIG_KEY_0"] != "color.ui" || m["GIT_CONFIG_VALUE_0"] != "never" {
		t.Fatalf("env %v", m)
	}
}
