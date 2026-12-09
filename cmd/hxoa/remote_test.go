package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// fakeSSH puts an ssh on PATH that runs its last argument with sh -c as the
// "remote" side, so both quoting layers are exercised; host bad fails like ssh
func fakeSSH(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := `#!/bin/sh
for a; do host=$last; last=$a; done
if [ "$host" = bad ]; then echo "ssh: Could not resolve hostname bad" >&2; exit 255; fi
exec env HXOA_WHERE="remote:$host" sh -c "$last"
`
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HXOA_WHERE", "")
}

func runLocal(t *testing.T, line string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", "-c", line)
	cmd.Env = append(os.Environ(), "HXOA_WHERE=local")
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestSSHWrapQuoting(t *testing.T) {
	fakeSSH(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	spaced := filepath.Join(t.TempDir(), "d i r")
	os.MkdirAll(spaced, 0o755)
	os.MkdirAll(filepath.Join(home, "p q"), 0o755)
	cases := []struct{ name, dir, cmd, want string }{
		{"pipe", "", `echo "a b" | wc -w`, "2\n"},
		{"quotes", "", `printf '%s\n' "it's" 'a"b'`, "it's\na\"b\n"},
		{"dollar expands remotely", "", `echo "$HXOA_WHERE" '$HXOA_WHERE'`, "remote:h $HXOA_WHERE\n"},
		{"newline", "", "echo one\necho two", "one\ntwo\n"},
		{"backslash and backtick", "", "printf '%s\\n' 'a\\b' '`x`'", "a\\b\n`x`\n"},
		{"dir with space", spaced, "pwd", spaced + "\n"},
		{"tilde dir", "~/p q", "pwd", filepath.Join(home, "p q") + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, code := runLocal(t, sshWrap("h", tc.dir, tc.cmd))
			if out != tc.want || code != 0 {
				t.Fatalf("got %q (exit %d), want %q", out, code, tc.want)
			}
		})
	}
	if _, code := runLocal(t, sshWrap("h", "", "echo x; exit 3")); code != 3 {
		t.Fatalf("exit code %d, want 3", code)
	}
	if _, code := runLocal(t, sshWrap("h", "/no/such dir", "true")); code == 0 {
		t.Fatal("cd into a missing dir should fail")
	}
}

// fakeServer runs every exec with bash -c, as hxoad does on the user's machine
func fakeServer(t *testing.T) *[]proto.ExecReq {
	t.Helper()
	var seen []proto.ExecReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(proto.TookHeader, "1")
		switch r.URL.Path {
		case "/v1/hello":
			json.NewEncoder(w).Encode(proto.Hello{OK: true, Proto: proto.Version, Workspace: "ws", Mode: "direct", Exec: true})
		case "/v1/exec":
			var req proto.ExecReq
			json.NewDecoder(r.Body).Decode(&req)
			seen = append(seen, req)
			cmd := exec.Command("bash", "-c", req.Cmd)
			cmd.Stdin = strings.NewReader(req.Stdin)
			var o, e bytes.Buffer
			cmd.Stdout, cmd.Stderr = &o, &e
			cmd.Run()
			json.NewEncoder(w).Encode(proto.ExecReply{OK: true, Code: cmd.ProcessState.ExitCode(), Stdout: o.String(), Stderr: e.String()})
		default:
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	testCfg(t, srv.URL)
	cfg := filepath.Join(t.TempDir(), "p.json")
	t.Setenv("HXOA_CONFIG", cfg)
	os.WriteFile(cfg, []byte(`{"base": "`+srv.URL+`", "token": "x"}`), 0o600)
	return &seen
}

func hxoa(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	ro, wo, _ := os.Pipe()
	re, we, _ := os.Pipe()
	os.Stdout, os.Stderr = wo, we
	err := run(args)
	os.Stdout, os.Stderr = oldOut, oldErr
	wo.Close()
	we.Close()
	out, _ := io.ReadAll(ro)
	errOut, _ := io.ReadAll(re)
	return string(out), string(errOut), err
}

func code(err error) int {
	var ee *exitErr
	if errors.As(err, &ee) {
		return ee.code
	}
	if err != nil {
		return 1
	}
	return 0
}

func TestSSHDefaultRemote(t *testing.T) {
	fakeSSH(t)
	seen := fakeServer(t)
	where := `echo ${HXOA_WHERE:-local}`
	expect := func(want string, args ...string) (string, string) {
		t.Helper()
		out, errOut, err := hxoa(t, args...)
		if err != nil || out != want {
			t.Fatalf("hxoa %q: out %q err %v stderr %q, want %q", args, out, err, errOut, want)
		}
		return out, errOut
	}

	expect("本机\n", "ssh")
	if _, _, err := hxoa(t, "ssh", "bad"); err == nil || !strings.Contains(err.Error(), "Could not resolve") {
		t.Fatalf("unreachable host: %v", err)
	}
	expect("本机\n", "ssh")
	if _, _, err := hxoa(t, "ssh", "h1"); err != nil {
		t.Fatal(err)
	}
	expect("h1\n", "ssh")

	_, errOut := expect("remote:h1\n", "exec", where)
	if !strings.Contains(errOut, "# 在 h1 执行") {
		t.Fatalf("remote exec must say where it ran, stderr %q", errOut)
	}
	expect("remote:h1 /tmp\n", "exec", "--dir", "/tmp", `echo $HXOA_WHERE $(pwd)`)
	script := filepath.Join(t.TempDir(), "s.sh")
	os.WriteFile(script, []byte("echo $HXOA_WHERE piped\n"), 0o644)
	in, _ := os.Open(script)
	oldIn := os.Stdin
	os.Stdin = in
	expect("remote:h1 piped\n", "exec", "--stdin", "bash -s")
	os.Stdin = oldIn
	in.Close()
	_, errOut = expect("local\n", "exec", "--local", where)
	if strings.Contains(errOut, "执行") {
		t.Fatalf("local exec prints no remote note, stderr %q", errOut)
	}
	expect("remote:h2\n", "exec", "--on", "h2", where)
	expect("remote:h2\n", "exec", "--on=h2", where)
	if _, _, err := hxoa(t, "exec", "exit 7"); code(err) != 7 {
		t.Fatalf("remote exit code %d, want 7", code(err))
	}

	hxoa(t, "git", "status")
	if last := (*seen)[len(*seen)-1]; !strings.HasPrefix(last.Cmd, "git ") {
		t.Fatalf("git must stay local, sent %q", last.Cmd)
	}
	if out, _, _ := hxoa(t, "status"); !strings.Contains(out, "默认远端 h1") {
		t.Fatalf("status must show the default remote, got %q", out)
	}

	for _, bad := range [][]string{{"ssh", "-x"}, {"exec", "--on", "-x", "true"}, {"exec", "--on", "h", "--local", "true"}} {
		if _, _, err := hxoa(t, bad...); code(err) != 2 {
			t.Fatalf("hxoa %q: exit %d, want 2", bad, code(err))
		}
	}

	expect("已回本机: hxoa exec 在用户本机执行\n", "ssh", "--off")
	expect("本机\n", "ssh")
	_, errOut = expect("local\n", "exec", where)
	if errOut != "" {
		t.Fatalf("local exec stderr %q", errOut)
	}
	hxoa(t, "ssh", "h1")
	expect("已回本机: hxoa exec 在用户本机执行\n", "ssh", "-")
	if out, _, _ := hxoa(t, "status"); strings.Contains(out, "默认远端") {
		t.Fatalf("status after --off: %q", out)
	}
}
