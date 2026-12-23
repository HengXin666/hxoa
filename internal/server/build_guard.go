package server

import (
	"os"
	"path"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Heavy builds (gradle, tsc, vite, pnpm build ...) through exec take down
// small machines (#1120). HXOA_BUILD_GUARD decides what hxoad does with them:
//
//	limit (default)  run every exec in its own cgroup under the exec limits; a heavy
//	                 build is refused only when those limits could not be set up
//	block            refuse heavy builds outright; other commands still run limited
//	off              neither
type guardMode string

const (
	guardLimit guardMode = "limit"
	guardBlock guardMode = "block"
	guardOff   guardMode = "off"
)

func buildGuardMode() guardMode {
	switch m := guardMode(strings.ToLower(strings.TrimSpace(os.Getenv("HXOA_BUILD_GUARD")))); m {
	case guardBlock, guardOff:
		return m
	}
	return guardLimit
}

// buildGuard refuses an exec that would run a heavy build here. Commands sent
// on to another host over ssh run there and pass.
func buildGuard(req *proto.ExecReq) error {
	mode := buildGuardMode()
	if mode == guardOff || (mode == guardLimit && execLimited()) {
		return nil
	}
	hit := heavyBuild(req.Cmd, req.Stdin)
	if hit == "" {
		return nil
	}
	why := "这台机器的工作区不跑重型构建/测试/截图"
	if mode == guardLimit {
		why = "这台机器没法给命令加 cgroup 限额 (" + execLimitErr() + "), 重型构建/测试/截图不在这里跑"
	}
	return errf(proto.CodeDenied, "hxoad 构建防护, 这次命令没有执行: "+why+", 命中 `"+hit+"`。"+
		"请在你自己的容器里做: hxoa pull <空目录> 建副本, 再 hxoa run -- <命令>; 容器跑不了的 (如安卓 Gradle) 交给 CI")
}

// heavyBuild names the first heavy build in cmd, the shell it feeds from
// stdin, or a command line nested in them; "" when there is none.
func heavyBuild(cmd, stdin string) string {
	for _, sc := range scriptsOf(cmd, stdin) {
		if sc.Remote || sc.Python {
			continue
		}
		for _, seg := range shellSegments(sc.Text) {
			if hit := heavyCommand(buildWords(seg)); hit != "" {
				return hit
			}
		}
	}
	return ""
}

var heavyTools = map[string]bool{
	"gradle": true, "gradlew": true, "mvn": true, "mvnw": true, "sbt": true, "bazel": true, "bazelisk": true,
	"tsc": true, "vue-tsc": true, "vite": true, "vitest": true, "jest": true, "webpack": true, "rollup": true, "rspack": true,
	"next": true, "nuxt": true, "astro": true, "playwright": true, "cypress": true, "storybook": true,
}

var (
	pkgManagers  = map[string]bool{"pnpm": true, "npm": true, "yarn": true, "bun": true}
	pkgRunners   = map[string]bool{"npx": true, "pnpx": true, "bunx": true}
	pkgPassThru  = map[string]bool{"run": true, "run-script": true, "exec": true, "x": true, "dlx": true}
	pkgValueOpts = map[string]bool{"-C": true, "--dir": true, "--prefix": true, "--cwd": true, "-F": true, "--filter": true, "-w": true, "--workspace": true, "--config": true}
	cargoHeavy   = map[string]bool{"build": true, "b": true, "test": true, "t": true, "run": true, "r": true, "check": true, "c": true, "clippy": true, "bench": true, "install": true}
	goHeavy      = map[string]bool{"build": true, "test": true, "vet": true, "install": true, "run": true}
	infoArgs     = map[string]bool{"--version": true, "-v": true, "-V": true, "--help": true, "-h": true, "version": true, "help": true}
)

// pkgScripts are package.json script names (and their prefixes, as in test:unit) that build or test.
var pkgScripts = []string{"build", "test", "typecheck", "type-check", "tsc", "check", "lint", "e2e",
	"shot", "screenshot", "storybook", "vitest", "playwright", "preview", "bundle"}

// buildWords strips what runs a command without being it: VAR=x, sudo, env,
// nohup, setsid, nice -n 5, timeout 600 and the like, with their options.
func buildWords(words []string) []string {
	for len(words) > 0 {
		w := words[0]
		if eq := strings.IndexByte(w, '='); eq > 0 && !strings.ContainsAny(w[:eq], "/-.") {
			words = words[1:]
			continue
		}
		switch path.Base(w) {
		case "sudo", "env", "nohup", "setsid", "nice", "ionice", "time", "exec", "command", "builtin",
			"stdbuf", "chrt", "taskset", "unbuffer", "xargs", "timeout":
			words = words[1:]
			opts := 0
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				opt := words[0]
				words, opts = words[1:], opts+1
				if len(opt) == 2 && strings.ContainsRune("ugnpcCksi", rune(opt[1])) && len(words) > 0 {
					words = words[1:]
				}
			}
			switch path.Base(w) {
			case "timeout":
				if len(words) > 1 {
					words = words[1:] // the duration
				}
			case "taskset", "chrt":
				if opts == 0 && len(words) > 1 {
					words = words[1:] // the mask or priority
				}
			}
			continue
		}
		break
	}
	return words
}

func positional(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, redirMark):
		case strings.HasPrefix(a, "-"):
			if pkgValueOpts[a] {
				i++
			}
		default:
			out = append(out, a)
		}
	}
	return out
}

func heavyCommand(w []string) string {
	if len(w) == 0 {
		return ""
	}
	prog, args := path.Base(w[0]), w[1:]
	info := len(args) > 0
	for _, a := range args {
		info = info && infoArgs[a]
	}
	if info {
		return ""
	}
	pos := positional(args)
	first := func(set map[string]bool) bool { return len(pos) > 0 && set[pos[0]] }
	switch {
	case heavyTools[prog]:
		return prog
	case prog == "docker" || prog == "podman" || prog == "buildah":
		for i, p := range pos {
			if i < 3 && (p == "build" || p == "buildx") {
				return prog + " build"
			}
		}
	case prog == "cargo" && first(cargoHeavy):
		return "cargo " + pos[0]
	case prog == "go" && first(goHeavy):
		return "go " + pos[0]
	case pkgRunners[prog]:
		if len(pos) > 0 {
			return heavyCommand(append([]string{pos[0]}, pos[1:]...))
		}
	case pkgManagers[prog]:
		if len(pos) > 1 && pos[0] == "workspace" {
			pos = pos[2:]
		}
		if len(pos) == 0 {
			return ""
		}
		name := pos[0]
		if pkgPassThru[name] {
			if len(pos) < 2 {
				return ""
			}
			if name != "run" && name != "run-script" {
				return heavyCommand(pos[1:])
			}
			name = pos[1]
		}
		if name == "t" || name == "tst" {
			return prog + " " + name
		}
		for _, s := range pkgScripts {
			if strings.HasPrefix(strings.ToLower(name), s) {
				return prog + " " + name
			}
		}
	}
	return ""
}
