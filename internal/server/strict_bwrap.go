package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Strict exec runs inside bubblewrap: the whole filesystem read-only, the
// workspace (and its git common dir) writable, hxoad's data dir, the other
// registered workspaces and the hxoa client's logins hidden under empty
// tmpfs, a fresh pid namespace and /proc, network kept for git and gh.
// Without bwrap, or off Linux, strict exec is refused (fail closed).

var (
	bwrapOnce  sync.Once
	bwrapFound string
)

// bwrapPath is the bwrap binary, "" when there is none.
var bwrapPath = func() string {
	bwrapOnce.Do(func() {
		if p, err := exec.LookPath("bwrap"); err == nil {
			bwrapFound = p
		} else if _, err := os.Stat("/usr/bin/bwrap"); err == nil {
			bwrapFound = "/usr/bin/bwrap"
		}
	})
	return bwrapFound
}

// strictOS reports whether this OS can run strict exec: bwrap and the
// /proc based loopback guard are Linux only.
func strictOS() bool { return runtime.GOOS == "linux" }

// strictNoExec: a strict connection on a machine that cannot sandbox has no
// exec at all, and hello says so like any workspace with exec off.
func strictNoExec(c *reqCtx) bool { return c.strict && (!strictOS() || bwrapPath() == "") }

// bwrapSpec is everything bwrapArgv needs; all paths absolute and existing.
type bwrapSpec struct {
	Bwrap     string
	Shell     string
	Root      string   // the connection's workspace root, writable
	Dir       string   // working directory, inside Root
	CommonDir string   // the git common dir when it is outside Root, writable
	Hide      []string // emptied: the data dir, other workspace roots, client logins
	Binds     []string // kept reachable after /tmp is emptied (the ssh agent socket)
	Cmd       string
}

// within reports whether p is base or inside it.
func within(p, base string) bool {
	if p == base {
		return true
	}
	return strings.HasPrefix(p, strings.TrimSuffix(base, "/")+"/")
}

// bwrapArgv is the full argv of a strict command. Mounts apply in order: a
// hidden directory that holds the workspace is skipped (hiding it would hide
// the workspace), one inside the workspace is emptied after the workspace is
// bound so it stays hidden.
func bwrapArgv(sp bwrapSpec) []string {
	a := []string{sp.Bwrap, "--die-with-parent", "--new-session", "--unshare-pid", "--unshare-ipc",
		"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp"}
	for _, b := range sp.Binds {
		a = append(a, "--bind", b, b)
	}
	hide := append([]string(nil), sp.Hide...)
	sort.Strings(hide)
	var inner []string
	for _, h := range hide {
		switch {
		case within(sp.Root, h) || sp.CommonDir != "" && within(sp.CommonDir, h):
			continue
		case within(h, sp.Root):
			inner = append(inner, h)
		default:
			a = append(a, "--tmpfs", h)
		}
	}
	a = append(a, "--bind", sp.Root, sp.Root)
	if sp.CommonDir != "" && !within(sp.CommonDir, sp.Root) {
		a = append(a, "--bind", sp.CommonDir, sp.CommonDir)
	}
	for _, h := range inner {
		a = append(a, "--tmpfs", h)
	}
	dir := sp.Dir
	if dir == "" {
		dir = sp.Root
	}
	a = append(a, "--chdir", dir, "--", sp.Shell, "--noprofile", "--norc", "-c", sp.Cmd)
	return a
}

// strictEnv is the environment of a strict command: the usual one with a
// fixed PATH, no startup files, no pager, editor or colour, and git config
// from the environment that keeps colour codes and local transports out.
func strictEnv(base []string, git, gh string) []string {
	drop := map[string]bool{"BASH_ENV": true, "ENV": true, "PATH": true, "CDPATH": true, "GIT_DIR": true, "GIT_WORK_TREE": true,
		"GIT_EXEC_PATH": true, "GIT_CONFIG": true, "GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_SYSTEM": true, "GIT_CONFIG_PARAMETERS": true,
		"GIT_CONFIG_COUNT": true, "GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_ASKPASS": true, "SSH_ASKPASS": true,
		"GIT_EXTERNAL_DIFF": true, "GIT_PAGER": true, "PAGER": true, "GH_PAGER": true, "EDITOR": true, "VISUAL": true,
		"GIT_EDITOR": true, "GH_EDITOR": true, "BROWSER": true, "GH_BROWSER": true, "LD_PRELOAD": true, "LD_LIBRARY_PATH": true,
		"PROMPT_COMMAND": true, "SHELLOPTS": true, "BASHOPTS": true, "GLOBIGNORE": true}
	var out []string
	for _, e := range base {
		k, _, _ := strings.Cut(e, "=")
		if drop[k] || strings.HasPrefix(k, "GIT_CONFIG_KEY_") || strings.HasPrefix(k, "GIT_CONFIG_VALUE_") || strings.HasPrefix(k, "BASH_FUNC_") {
			continue
		}
		out = append(out, e)
	}
	path := []string{}
	seen := map[string]bool{}
	for _, d := range []string{filepath.Dir(git), filepath.Dir(gh), "/usr/local/bin", "/usr/bin", "/bin"} {
		if d != "." && d != "" && filepath.IsAbs(d) && !seen[d] {
			seen[d] = true
			path = append(path, d)
		}
	}
	cfg := [][2]string{{"color.ui", "never"}, {"core.pager", "cat"}, {"protocol.ext.allow", "never"},
		{"protocol.file.allow", "never"}, {"diff.external", ""}, {"core.editor", "false"}, {"sequence.editor", "false"}}
	out = append(out, "PATH="+strings.Join(path, ":"), "PAGER=cat", "GIT_PAGER=cat", "GH_PAGER=cat", "NO_COLOR=1",
		"GH_NO_UPDATE_NOTIFIER=1", "GH_PROMPT_DISABLED=1", "GIT_EDITOR=false", "EDITOR=false", "VISUAL=false",
		"GIT_SEQUENCE_EDITOR=false", "GIT_MERGE_AUTOEDIT=no", "BROWSER=false", "GIT_TERMINAL_PROMPT=0", "HXOA=1", "TERM=dumb",
		"GIT_CONFIG_COUNT="+itoa(len(cfg)))
	for i, kv := range cfg {
		out = append(out, "GIT_CONFIG_KEY_"+itoa(i)+"="+kv[0], "GIT_CONFIG_VALUE_"+itoa(i)+"="+kv[1])
	}
	return out
}

// execBox is how a strict command is started instead of bash -lc.
type execBox struct {
	argv []string
	env  []string
}

var (
	toolOnce        sync.Once
	toolGit, toolGh string
)

// strictTools are the git and gh hxoad itself finds, resolved once.
func strictTools() (string, string) {
	toolOnce.Do(func() {
		for _, t := range []struct {
			name string
			dst  *string
		}{{"git", &toolGit}, {"gh", &toolGh}} {
			if p, err := exec.LookPath(t.name); err == nil {
				if abs, err := filepath.Abs(p); err == nil {
					p = abs
				}
				*t.dst = p
			}
		}
	})
	return toolGit, toolGh
}

func realDir(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// strictBox decides a strict exec: nil error with the sandbox to start it in,
// or the exec-disabled refusal when the command is outside the allow-list or
// the sandbox cannot be built.
func (s *Server) strictBox(c *reqCtx, req *proto.ExecReq) (*execBox, error) {
	off := errf(proto.CodeDenied, strictExecOff)
	bw := bwrapPath()
	if !strictOS() || bw == "" {
		return nil, off
	}
	git, gh := strictTools()
	if err := strictCmdOK(req.Cmd, git, gh); err != nil {
		return nil, off
	}
	root := realDir(c.root)
	dir := root
	if req.Dir != "" {
		d, err := resolve(c.root, req.Dir, false)
		if err != nil {
			return nil, err
		}
		dir = realDir(d)
	}
	sp := bwrapSpec{Bwrap: bw, Shell: shell(), Root: root, Dir: dir, Cmd: req.Cmd}
	if cd := gitCommonDir(root); cd != "" && !within(cd, root) {
		sp.CommonDir = cd
	}
	var hide []string
	add := func(p string) {
		if p == "" {
			return
		}
		p = realDir(p)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			hide = append(hide, p)
		}
	}
	add(s.Store.DataDir())
	if h, err := os.UserHomeDir(); err == nil {
		add(filepath.Join(h, ".hxoa")) // the hxoa client's logins
	}
	own := realDir(c.ws.Path)
	wss, _ := s.Store.Snapshot()
	for _, w := range wss {
		if p := realDir(w.Path); p != own {
			add(p)
		}
	}
	sp.Hide = hide
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" && within(realDir(sock), "/tmp") {
		if _, err := os.Stat(sock); err == nil {
			sp.Binds = append(sp.Binds, realDir(sock))
		}
	}
	return &execBox{argv: bwrapArgv(sp), env: strictEnv(scrubEnv(os.Environ()), git, gh)}, nil
}

// gitCommonDir is the absolute git common dir of the repo at root, "" when
// root is not in a repo.
func gitCommonDir(root string) string {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	return realDir(p)
}
