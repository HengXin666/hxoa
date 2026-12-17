package server

import (
	"encoding/base64"
	"reflect"
	"testing"
)

func TestScriptsOf(t *testing.T) {
	inner := "cd repo && go test ./... && git commit -qm x"
	b64 := base64.StdEncoding.EncodeToString([]byte(inner))
	ss := scriptsOf("ssh -o BatchMode=yes -p 36000 me@host 'cd /d && echo "+b64+" | base64 -d | bash -l' 2>&1", "")
	var remote []string
	for _, s := range ss {
		if s.Remote {
			remote = append(remote, s.Text)
		}
	}
	if len(remote) != 2 || remote[1] != inner {
		t.Fatalf("remote %q", remote)
	}
	ss = scriptsOf("cd sub && bash -lc 'cat AGENTS.md'", "")
	if len(ss) != 2 || ss[1].Text != "cat AGENTS.md" || ss[1].Dir != "sub" || ss[1].Remote {
		t.Fatalf("bash -c %+v", ss)
	}
	ss = scriptsOf("python3 -", "open('a.txt','w').write('x')")
	if len(ss) != 2 || !ss[1].Python {
		t.Fatalf("python stdin %+v", ss)
	}
	body := "## Why\n\n先 git push origin main 再 git commit -am x"
	for _, cmd := range []string{"cat > /tmp/pr.md", "gh pr create --body-file -", "tee a.md", "bash -c 'cat > b.md'", "python3 x.py"} {
		if ss := scriptsOf(cmd, body); len(ss) > 1 && ss[1].Text == body {
			t.Fatalf("%s: stdin data scanned as a script", cmd)
		}
	}
	for _, cmd := range []string{"bash", "cd x && bash -s", "sh -l", "ssh host", "python3"} {
		if ss := scriptsOf(cmd, body); len(ss) < 2 || ss[1].Text != body {
			t.Fatalf("%s: stdin program not scanned", cmd)
		}
	}
}

func TestShellWrites(t *testing.T) {
	names := func(s script) ([]string, bool) {
		ws, un := shellWrites(s)
		var out []string
		for _, w := range ws {
			out = append(out, w.Dir+"|"+w.Path)
		}
		return out, un
	}
	cases := []struct {
		s    script
		want []string
		un   bool
	}{
		{script{Text: "cat AGENTS.md > out.md 2>&1"}, []string{"|out.md"}, false},
		{script{Text: "cd x && sed -i 's/a/b/' a.go b.go"}, []string{"x|a.go", "x|b.go"}, false},
		{script{Text: "sed -i -e 's/a/b/' -e 's/c/d/' f.go"}, []string{"|f.go"}, false},
		{script{Text: "sed -n 1,20p f.go | tee log.txt"}, []string{"|log.txt"}, false},
		{script{Text: "cp a.md docs/ && rm old.md"}, []string{"|docs/", "|old.md"}, false},
		{script{Text: "git apply p.diff"}, nil, true},
		{script{Text: "grep -n x f.go"}, nil, false},
		{script{Text: "p='x'\nopen(p, 'w')", Python: true}, nil, true},
		{script{Text: "open('a/b.txt', 'w')", Python: true}, []string{"|a/b.txt"}, false},
	}
	for _, c := range cases {
		got, un := names(c.s)
		if !reflect.DeepEqual(got, c.want) || un != c.un {
			t.Errorf("%q: got %v %v", c.s.Text, got, un)
		}
	}
	if reads := shellReads("cat x > AGENTS.md"); len(reads) != 0 {
		t.Errorf("redirect target read as %v", reads)
	}
}

func TestMarkReadSeed(t *testing.T) {
	n := &chainNudge{read: map[string]map[string]bool{}}
	n.markRead([]Event{{Tok: "a", Op: "exec", Real: "/r/AGENTS.md"}, {Tok: "a", Op: "write", Real: "/r/x/AGENTS.md"}})
	if !n.read["a"]["/r/AGENTS.md"] || n.read["a"]["/r/x/AGENTS.md"] {
		t.Fatalf("%v", n.read)
	}
}
