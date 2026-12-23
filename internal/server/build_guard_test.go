package server

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

func TestHeavyBuild(t *testing.T) {
	heavy := map[string]string{
		"cd client/android && ./gradlew :ui:recordRoborazziDesktop -PdesktopOnly=true --continue": "gradlew",
		"setsid nohup ./gradlew assembleDebug > /tmp/x.log 2>&1 &":                                "gradlew",
		"pnpm build":                        "pnpm build",
		"pnpm -C web run build":             "pnpm build",
		"pnpm --filter @hx/ui typecheck":    "pnpm typecheck",
		"npm run test:unit":                 "npm test:unit",
		"yarn workspace web build":          "yarn build",
		"npx tsc -p .":                      "tsc",
		"pnpm exec vitest run":              "vitest",
		"vite build":                        "vite",
		"cargo build --release":             "cargo build",
		"go test ./...":                     "go test",
		"docker compose build":              "docker build",
		"bash -lc 'pnpm build'":             "pnpm build",
		"sudo -u loli ./gradlew test":       "gradlew",
		"FOO=1 timeout 600 pnpm test":       "pnpm test",
		"git status && pnpm typecheck":      "pnpm typecheck",
		"echo $(pnpm build)":                "pnpm build",
		"nice -n 10 ./gradlew build":        "gradlew",
		"env NODE_OPTIONS=x npx vite build": "vite",
		"cd a\n./gradlew build":             "gradlew",
		"taskset -c 0 tsc":                  "tsc",
		"npx playwright test":               "playwright",
	}
	for cmd, want := range heavy {
		if got := heavyBuild(cmd, ""); got != want {
			t.Errorf("%q: got %q, want %q", cmd, got, want)
		}
	}
	if got := heavyBuild("bash -s", "cd web\npnpm build\n"); got != "pnpm build" {
		t.Errorf("stdin script: got %q", got)
	}
	light := []string{
		"git status", "git commit -m 'fix pnpm build and gradlew'", "grep -rn gradlew client/android",
		"pnpm install", "npm ci", "tsc --version", "pnpm --version", "uptime; free -m", "echo './gradlew build'",
		"rg 'vite build' docs", "go version", "go mod tidy", "docker ps", "sed -n 1,20p build.gradle.kts",
		"npm view vite version", "ssh ci-box 'cd repo && ./gradlew build'",
	}
	for _, cmd := range light {
		if got := heavyBuild(cmd, ""); got != "" {
			t.Errorf("%q: flagged as %q", cmd, got)
		}
	}
	if got := heavyBuild("cat > notes.md", "run pnpm build later"); got != "" {
		t.Errorf("stdin data flagged as %q", got)
	}
}

func TestBuildGuardModes(t *testing.T) {
	req := &proto.ExecReq{Cmd: "cd client/android && ./gradlew assembleDebug"}
	t.Setenv("HXOA_BUILD_GUARD", "block")
	err := buildGuard(req)
	if err == nil || !strings.Contains(err.Error(), "gradlew") || !strings.Contains(err.Error(), "hxoa run") {
		t.Fatalf("block: %v", err)
	}
	if e, ok := err.(*apiErr); !ok || e.code != proto.CodeDenied {
		t.Fatalf("block code %v", err)
	}
	if err := buildGuard(&proto.ExecReq{Cmd: "git status"}); err != nil {
		t.Fatalf("block light: %v", err)
	}
	t.Setenv("HXOA_BUILD_GUARD", "off")
	if err := buildGuard(req); err != nil {
		t.Fatalf("off: %v", err)
	}
	t.Setenv("HXOA_BUILD_GUARD", "")
	err = buildGuard(req)
	if execLimited() != (err == nil) {
		t.Fatalf("limit: limited=%v err=%v", execLimited(), err)
	}
}

// TestExecCgroupLive runs only where a delegated cgroup exists, e.g.
// systemd-run -p Delegate=yes -E HXOA_CGROUP_LIVE=1 ./server.test -test.run Live
func TestExecCgroupLive(t *testing.T) {
	if os.Getenv("HXOA_CGROUP_LIVE") != "1" {
		t.Skip("HXOA_CGROUP_LIVE=1 to run against a real delegated cgroup")
	}
	if !execLimited() {
		t.Fatalf("exec not limited: %s", execLimitErr())
	}
	dir := execCG().dir
	t.Logf("limits: %s", execLimitsLine(dir))
	self, _ := os.ReadFile("/proc/self/cgroup")
	if !strings.HasSuffix(strings.TrimSpace(string(self)), "/hxoad") {
		t.Fatalf("hxoad not in its leaf: %s", self)
	}
	if err := buildGuard(&proto.ExecReq{Cmd: "./gradlew build"}); err != nil {
		t.Fatalf("limit mode refused a build it can limit: %v", err)
	}
	root := t.TempDir()
	hog := "python3 -c 'import time\nb=[]\nfor i in range(64):\n    b.append(bytearray(64<<20)); time.sleep(0.02)\nprint(\"survived\")'"
	start := time.Now()
	r, err := doExec(root, "live", &proto.ExecReq{Cmd: hog, Timeout: 120}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	events, _ := os.ReadFile(filepath.Join(dir, "memory.events"))
	t.Logf("memory hog: code=%d in %v, stdout=%q; memory.events: %s", r.Code, time.Since(start).Round(time.Millisecond), r.Stdout, strings.Join(strings.Fields(string(events)), " "))
	if r.Code == 0 || strings.Contains(r.Stdout, "survived") || !strings.Contains(string(events), "oom_kill") || strings.Contains(string(events), "oom_kill 0") {
		t.Fatalf("4G hog was not killed at the limit")
	}
	usage := func() int64 {
		b, _ := os.ReadFile(filepath.Join(dir, "cpu.stat"))
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[0] == "usage_usec" {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				return n
			}
		}
		return 0
	}
	u0, t0 := usage(), time.Now()
	burn := "for i in $(seq " + strconv.Itoa(runtime.NumCPU()) + "); do timeout 4 python3 -c 'while 1: pass' & done; wait"
	if _, err := doExec(root, "live", &proto.ExecReq{Cmd: burn, Timeout: 60}, nil, nil); err != nil {
		t.Fatal(err)
	}
	pct := float64(usage()-u0) / float64(time.Since(t0).Microseconds()) * 100
	cpuMax, _ := os.ReadFile(filepath.Join(dir, "cpu.max"))
	t.Logf("cpu burn on %d cores: exec used %.0f%% (cpu.max %s)", runtime.NumCPU(), pct, strings.TrimSpace(string(cpuMax)))
	var quota, period float64
	fmt.Sscan(string(cpuMax), &quota, &period)
	if pct > quota/period*100*1.15 {
		t.Fatalf("cpu not capped")
	}
	if ents, _ := os.ReadDir(dir); len(ents) > 0 {
		for _, e := range ents {
			if e.IsDir() && strings.HasPrefix(e.Name(), "job-") {
				t.Errorf("job cgroup %s left behind", e.Name())
			}
		}
	}
}
