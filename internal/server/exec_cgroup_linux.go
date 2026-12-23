//go:build linux

package server

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// Every exec runs in its own cgroup, exec/job-<id>, next to the leaf hxoad
// itself moves into:
//
//	<unit>/hxoad        hxoad and its tunnel
//	<unit>/exec         memory.max, memory.swap.max, cpu.max, pids.max for all execs together
//	<unit>/exec/job-id  memory.oom.group=1: when the limit is hit the kernel kills one
//	                    whole build tree, hxoad and the machine keep running
//
// It needs a delegated cgroup v2 subtree (systemd Delegate=yes); without one
// execLimited is false and buildGuard refuses heavy builds instead.

const cgroupRoot = "/sys/fs/cgroup"

type execCgroups struct {
	dir string
	err error
}

var execCG = sync.OnceValue(func() *execCgroups {
	if buildGuardMode() == guardOff {
		return &execCgroups{err: errors.New("HXOA_BUILD_GUARD=off")}
	}
	c := &execCgroups{}
	if c.dir, c.err = initExecCgroup(); c.err != nil {
		log.Printf("exec 限额没开: %v", c.err)
	} else {
		log.Printf("exec 限额已开: %s (%s)", c.dir, execLimitsLine(c.dir))
	}
	return c
})

func execLimited() bool { return execCG().err == nil }

func execLimitErr() string {
	if err := execCG().err; err != nil {
		return err.Error()
	}
	return ""
}

func initExecCgroup() (string, error) {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	rel := ""
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "0::") {
			rel = strings.TrimPrefix(l, "0::")
		}
	}
	if rel == "" {
		return "", errors.New("不是 cgroup v2")
	}
	if rel == "/" {
		return "", errors.New("在根 cgroup 里, 没有委派给 hxoad 的子树")
	}
	base := filepath.Join(cgroupRoot, rel)
	if filepath.Base(base) == "hxoad" {
		base = filepath.Dir(base) // an earlier image of this process set it up (hot upgrade)
	}
	leaf := filepath.Join(base, "hxoad")
	if err := os.MkdirAll(leaf, 0o755); err != nil {
		return "", fmt.Errorf("cgroup %s 不可写, systemd 单元要 Delegate=yes: %w", base, err)
	}
	// a cgroup that hands out controllers holds no processes itself
	procs, _ := os.ReadFile(filepath.Join(base, "cgroup.procs"))
	for _, pid := range strings.Fields(string(procs)) {
		if err := os.WriteFile(filepath.Join(leaf, "cgroup.procs"), []byte(pid), 0); err != nil && !errors.Is(err, syscall.ESRCH) {
			return "", fmt.Errorf("把进程 %s 移进 %s: %w", pid, leaf, err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "cgroup.subtree_control"), []byte("+memory +cpu +pids"), 0); err != nil {
		return "", fmt.Errorf("开 memory/cpu/pids 控制器: %w", err)
	}
	dir := filepath.Join(base, "exec")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for _, l := range execLimits() {
		if err := os.WriteFile(filepath.Join(dir, l.file), []byte(l.value), 0); err != nil && !l.optional {
			return "", fmt.Errorf("写 %s=%s: %w", l.file, l.value, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte("+memory +pids"), 0); err != nil {
		return "", fmt.Errorf("给每个 job 开 memory 控制器: %w", err)
	}
	return dir, nil
}

type cgLimit struct {
	file, value string
	optional    bool // swap accounting may be off
}

// execLimits: HXOA_EXEC_MEMORY_MAX (default a quarter of RAM), HXOA_EXEC_SWAP_MAX
// (256M), HXOA_EXEC_CPUS (half the cores), HXOA_EXEC_PIDS (1024).
func execLimits() []cgLimit {
	mem := os.Getenv("HXOA_EXEC_MEMORY_MAX")
	if mem == "" {
		mem = strconv.FormatInt(memTotal()/4, 10)
	}
	swap := os.Getenv("HXOA_EXEC_SWAP_MAX")
	if swap == "" {
		swap = "256M"
	}
	cpus, err := strconv.ParseFloat(os.Getenv("HXOA_EXEC_CPUS"), 64)
	if err != nil || cpus <= 0 {
		cpus = float64(max(1, runtime.NumCPU()/2))
	}
	pids := os.Getenv("HXOA_EXEC_PIDS")
	if pids == "" {
		pids = "1024"
	}
	return []cgLimit{
		{file: "memory.max", value: mem},
		{file: "memory.swap.max", value: swap, optional: true},
		{file: "cpu.max", value: fmt.Sprintf("%d 100000", int64(cpus*100000))},
		{file: "pids.max", value: pids},
	}
}

func execLimitsLine(dir string) string {
	var parts []string
	for _, f := range []string{"memory.max", "memory.swap.max", "cpu.max", "pids.max"} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err == nil {
			parts = append(parts, f+"="+strings.TrimSpace(string(b)))
		}
	}
	return strings.Join(parts, " ")
}

func memTotal() int64 {
	b, _ := os.ReadFile("/proc/meminfo")
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb << 10
		}
	}
	return 8 << 30
}

// jobCG is one job's cgroup; fd < 0 when execs run unlimited.
type jobCG struct {
	dir string
	fd  int
}

func newJobCgroup(id string) jobCG {
	c := execCG()
	if c.err != nil {
		return jobCG{fd: -1}
	}
	sweepJobCgroups(c.dir)
	dir := filepath.Join(c.dir, "job-"+id)
	if err := os.Mkdir(dir, 0o755); err != nil {
		log.Printf("job cgroup %s: %v", dir, err)
		return jobCG{fd: -1}
	}
	os.WriteFile(filepath.Join(dir, "memory.oom.group"), []byte("1"), 0)
	fd, err := syscall.Open(dir, syscall.O_DIRECTORY|syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		os.Remove(dir)
		return jobCG{fd: -1}
	}
	return jobCG{dir: dir, fd: fd}
}

// apply starts cmd straight inside the job's cgroup (clone3, Linux 5.7+).
func (g jobCG) apply(cmd *exec.Cmd) {
	if g.fd >= 0 {
		cmd.SysProcAttr.UseCgroupFD = true
		cmd.SysProcAttr.CgroupFD = g.fd
	}
}

func (g jobCG) direct() bool { return g.fd >= 0 }

// adopt moves an already started process in, for kernels without clone3.
func (g jobCG) adopt(pid int) {
	if g.dir != "" {
		os.WriteFile(filepath.Join(g.dir, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0)
	}
}

func (g jobCG) started() {
	if g.fd >= 0 {
		syscall.Close(g.fd)
	}
}

// release removes the cgroup once the job's command exits; a daemon it left
// behind keeps it until sweepJobCgroups finds it empty.
func (g jobCG) release() {
	if g.dir != "" {
		os.Remove(g.dir)
	}
}

func sweepJobCgroups(dir string) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), "job-") {
			os.Remove(filepath.Join(dir, e.Name())) // rmdir fails while it still has processes
		}
	}
}
