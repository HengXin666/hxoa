package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Hot upgrade. hxoad execs into the new binary in place (same PID, so a
// supervisor sees nothing) and hands over what an agent would notice:
//   - listening sockets: the kernel socket stays open across exec, so a
//     connection arriving meanwhile waits in the backlog instead of failing;
//   - requests in flight: drained first, long polls answer early and a
//     foreground exec becomes a background job;
//   - exec jobs and the managed tunnel program: still our children after
//     exec, so the new image keeps reading their pipes and waits by pid.
// The old image describes all this in handoff.json and names it in
// HXOA_HANDOFF; the new one reads it once at start.

const handoffEnv = "HXOA_HANDOFF"

type handoffState struct {
	From      string         `json:"from"`
	At        time.Time      `json:"at"`
	Listeners map[string]int `json:"listeners"`
	Jobs      []jobSnap      `json:"jobs,omitempty"`
	Tunnel    *tunnelSnap    `json:"tunnel,omitempty"`
}

var (
	inherited handoffState
	drainMu   sync.Mutex
	drainCh   = make(chan struct{})
)

// draining is closed while a handoff drains requests.
func draining() <-chan struct{} {
	drainMu.Lock()
	defer drainMu.Unlock()
	return drainCh
}

func startDrain() {
	drainMu.Lock()
	defer drainMu.Unlock()
	select {
	case <-drainCh:
	default:
		close(drainCh)
	}
}

// LoadHandoff reads what the previous image handed over, if this process
// was started by a hot upgrade. Call it once, early, before Listen.
func LoadHandoff() (from string) {
	p := os.Getenv(handoffEnv)
	if p == "" {
		return ""
	}
	os.Unsetenv(handoffEnv)
	b, err := os.ReadFile(p)
	os.Remove(p)
	if err != nil || json.Unmarshal(b, &inherited) != nil {
		log.Printf("热升级交接文件读不了, 按冷启动处理: %v", err)
		return ""
	}
	adoptJobs(inherited.Jobs)
	log.Printf("热升级: 接手 %s 的 %d 个监听, %d 个 job", inherited.From, len(inherited.Listeners), len(inherited.Jobs))
	return inherited.From
}

// Listen opens addr, or takes over the socket the previous image left under name.
func Listen(name, addr string) (net.Listener, error) {
	if fd, ok := inherited.Listeners[name]; ok {
		delete(inherited.Listeners, name)
		syscall.CloseOnExec(fd)
		f := os.NewFile(uintptr(fd), name)
		l, err := net.FileListener(f)
		f.Close()
		if err == nil {
			return l, nil
		}
		log.Printf("接手 %s 监听失败, 重新监听: %v", name, err)
	}
	return listenReuse(addr)
}

// How long listenReuse keeps trying a port another process still holds.
var (
	bindRetry = 100 * time.Millisecond
	bindWait  = 10 * time.Second
)

// listenReuse listens with SO_REUSEPORT (reuseControl), so it succeeds next
// to an old hxoad that set it too. An old hxoad without it (from before this
// was added) keeps the port until it exits: EADDRINUSE is then retried every
// bindRetry for up to bindWait instead of failing the start.
func listenReuse(addr string) (net.Listener, error) {
	lc := net.ListenConfig{Control: reuseControl}
	end := time.Now().Add(bindWait)
	said := false
	for {
		l, err := lc.Listen(context.Background(), "tcp", addr)
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) || time.Now().After(end) {
			return l, err
		}
		if !said {
			said = true
			log.Printf("%s 还被占着 (旧的 hxoad 还没退出?), 每 %v 重试, 最多 %v", addr, bindRetry, bindWait)
		}
		time.Sleep(bindRetry)
	}
}

// Served is one HTTP server hxoad runs, with what a handoff needs to drain it.
type Served struct {
	Name  string
	Srv   *http.Server
	L     net.Listener
	Grace time.Duration // how long requests in flight may take to finish
}

// Serve runs until a handoff shuts the server down; other errors are fatal.
func (s *Served) Serve() {
	// guarded so strict exec children cannot connect (strict_guard.go); L
	// itself stays as it is for the handoff
	if err := s.Srv.Serve(guardListener(s.L)); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	select {} // the handoff execs this process away
}

// Handoff upgrades in place to the binary at path. Flush runs after
// requests have drained, to save what is still in memory.
type Handoff struct {
	DataDir string
	Servers []*Served
	Tunnel  *TunnelManager
	Flush   func()
}

func (h *Handoff) Exec(path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	st := handoffState{From: ServerVersion, At: time.Now(), Listeners: map[string]int{}}
	var fds []int
	for _, s := range h.Servers {
		tl, ok := s.L.(*net.TCPListener)
		if !ok {
			return errors.New(s.Name + " 不是 TCP 监听, 不能热升级")
		}
		f, err := tl.File() // a dup: the socket outlives Shutdown closing s.L
		if err != nil {
			return err
		}
		fd := rawFD(f) // not f.Fd(): that would make the shared socket blocking under Serve
		st.Listeners[s.Name] = fd
		fds = append(fds, fd)
	}
	startDrain()
	ShutdownAll(h.Servers, 0)
	st.Jobs, fds = appendJobs(st.Jobs, fds)
	if h.Tunnel != nil {
		if t := h.Tunnel.snapshot(); t != nil {
			st.Tunnel = t
			fds = append(fds, t.FD)
		}
	}
	if h.Flush != nil {
		h.Flush()
	}
	b, _ := json.Marshal(st)
	p := filepath.Join(h.DataDir, "handoff.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return h.fail(err)
	}
	for _, fd := range fds {
		keepOnExec(fd)
	}
	env := append(os.Environ(), handoffEnv+"="+p)
	log.Printf("热升级到 %s: %d 个 job, 隧道%s交接", path, len(st.Jobs), map[bool]string{true: "", false: "不"}[st.Tunnel != nil])
	err := syscall.Exec(path, append([]string{path}, os.Args[1:]...), env)
	if self := startExe; self != "" && self != path {
		log.Printf("切换到 %s 失败 (%v), 用原程序接手", path, err)
		err = syscall.Exec(self, append([]string{self}, os.Args[1:]...), env)
	}
	return h.fail(err)
}

// ShutdownAll stops the servers the graceful way: listeners close at once,
// requests in flight get up to each server's Grace (capped at max when max
// is above 0) to finish, then the rest are cut.
func ShutdownAll(servers []*Served, max time.Duration) {
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g := s.Grace
			if max > 0 && (g <= 0 || g > max) {
				g = max
			}
			ctx, cancel := context.WithTimeout(context.Background(), g)
			defer cancel()
			if err := s.Srv.Shutdown(ctx); err != nil {
				log.Printf("%s 还有请求没结束, 强制关闭: %v", s.Name, err)
				s.Srv.Close()
			}
		}()
	}
	wg.Wait()
}

// Hot upgrade on request from outside: "hxoad upgrade --swap" installs the
// new binary over the one this process runs from and sends hotSignal. The
// process acknowledges in hotAckPath, then hands over in place (Exec), so
// the listening sockets never close. An hxoad from before this ignores the
// signal (Go drops an unhandled SIGUSR2) and writes no ack; the swap then
// falls back to restarting it.
const hotSignal = syscall.SIGUSR2

func hotAckPath(pid int) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("hxoad-hot-%d.ack", pid))
}

// HotOnSignal serves hotSignal until the process ends. Only a hot handoff
// is acknowledged: with HXOA_COLD_UPGRADE=1 the swap restarts hxoad itself.
func (u *Updater) HotOnSignal() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, hotSignal)
	for range ch {
		if u.Hot == nil {
			log.Printf("收到热升级信号, 但热升级已关闭 (HXOA_COLD_UPGRADE=1), 不处理")
			continue
		}
		if err := os.WriteFile(hotAckPath(os.Getpid()), []byte(startExe), 0o600); err != nil {
			log.Printf("收到热升级信号, 写确认失败, 不处理: %v", err)
			continue
		}
		log.Printf("收到热升级信号, 原地切换到 %s", startExe)
		if err := u.RestartSelf(); err != nil {
			log.Printf("热升级没开始: %v", err)
		}
	}
}

func appendJobs(js []jobSnap, fds []int) ([]jobSnap, []int) {
	s, f := snapshotJobs()
	return append(js, s...), append(fds, f...)
}

// fail is past the point of return: servers are shut and readers stopped.
// Exiting lets a supervisor restart hxoad; still better than hanging.
func (h *Handoff) fail(err error) error {
	log.Printf("热升级失败, 退出: %v", err)
	os.Exit(1)
	return err
}

func keepOnExec(fd int) {
	syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_SETFD, 0)
}

// rawFD is f's descriptor without switching it to blocking mode.
func rawFD(f *os.File) int {
	fd := -1
	if rc, err := f.SyscallConn(); err == nil {
		rc.Control(func(u uintptr) { fd = int(u) })
	}
	return fd
}
