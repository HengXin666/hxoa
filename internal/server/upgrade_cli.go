package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// hxoad upgrade [vX.Y.Z]: download a release, check it against the
// release's SHA256SUMS, then a detached copy of this command swaps the
// installed binary, restarts hxoad and rolls back when the agent or panel
// port does not come up. The restart keeps the ports open where it can:
//   - an hxoad that answers hotSignal execs into the new binary in place
//     (same PID under any supervisor, sockets handed over: no gap at all);
//   - else through HX-webx when it owns the service, which keeps its launch
//     wrapper, or by stopping it and letting systemd start the new binary
//     when a system unit that restarts it runs it (both: a short gap);
//   - else the new hxoad starts first next to the old one (SO_REUSEPORT),
//     and the old one gets SIGTERM, finishing its requests, only once the
//     new one listens. An old hxoad without SO_REUSEPORT keeps the ports
//     until it exits; the new one retries the bind meanwhile (listenReuse).

const upgradeLog = "/tmp/hxoad-upgrade.log"

// UpgradeCLI runs hxoad upgrade and returns the exit code.
func UpgradeCLI(args []string, out io.Writer) int {
	if len(args) >= 4 && args[0] == "--swap" {
		return swapCLI(args[1], args[2], args[3])
	}
	tag, wait, also := "", false, []string(nil)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help" || a == "help":
			fmt.Fprint(out, upgradeUsage)
			return 0
		case a == "--wait":
			wait = true
		case a == "--also" && i+1 < len(args):
			i++
			for _, t := range strings.Split(args[i], ",") {
				if t = strings.TrimSpace(t); t != "" {
					also = append(also, t)
				}
			}
		case strings.HasPrefix(a, "-") || tag != "" || !tagRe.MatchString(a):
			fmt.Fprintf(out, "hxoad upgrade: 不认识的参数 %q\n%s", a, upgradeUsage)
			return 2
		default:
			tag = a
		}
	}
	if len(also) > 0 {
		// each --also target runs the upgrade with its own environment and HX-PXY
		return upgradeAll(tag, wait, also, out)
	}
	if err := upgrade(tag, wait, out); err != nil {
		fmt.Fprintln(out, "hxoad upgrade:", err)
		return 1
	}
	return 0
}

const upgradeUsage = `用法: hxoad upgrade [vX.Y.Z] [--wait] [--also <目标>,...]
  下载该版本 (不写就是最新版), 核对 SHA256SUMS 后在后台切换并重启 hxoad, 起不来就回滚.
  下载 60 秒没收到数据才算失败, 断了按 Range 续传; 进度和结果写在 ` + upgradeLog + `
  --wait   该版本还没发布 (资产还没传上去) 就每 3 秒查一次, 等到再装; 合入后马上跑, 发布一出就换上
  --also   同时升级别的机器, 和本机并行: <ssh 主机> 经 ssh 执行, hxoa:<profile> 经 HXOA_PROFILE=<profile> hxoa exec;
           那边用正在运行的 hxoad 执行同一条 upgrade (走那台机器自己的代理环境). 例: hxoad upgrade v2.35.0 --wait --also hxoa:vps
  网络: 有 HTTPS_PROXY / ALL_PROXY (http, socks5) 就走它; 没有就先试本机 HX-PXY (active.yaml 的 mixed-port, 否则 17897),
        连得上 github.com 就经它下载; 都不行直连 (日志写明原因), 直连卡住或出错时再探一次 HX-PXY (5 秒, 也试 17897),
        通了就改走它; 资产 404 (还在上传) 或 5xx 退避重试最多 10 分钟, 不算失败次数. HXOAD_UPGRADE_DIRECT=1 强制直连
`

var tagRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

func upgrade(tag string, wait bool, out io.Writer) error {
	bin, err := serverBin()
	if err != nil {
		return err
	}
	// No overall deadline: a slow link may take many minutes; download fails
	// only when no bytes arrive for downloadIdle.
	ctx := context.Background()
	nt := newUpgradeNet(ctx)
	nt.log = out
	if tag == "" {
		r, err := latestReleaseVia(ctx, nt)
		if err != nil {
			return err
		}
		tag = r.tag
	}
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	base := "https://github.com/" + updateRepo + "/releases/download/" + tag + "/"
	// A fixed directory per version, so a rerun after a failure resumes the partial download.
	dir := filepath.Join(os.TempDir(), "hxoad-upgrade-"+tag)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(upgradeLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	progress := io.MultiWriter(out, lf)
	nt.mu.Lock()
	nt.log = progress
	nt.mu.Unlock()
	newBin := filepath.Join(dir, "hxoad")
	if wait {
		if err := waitRelease(ctx, nt, base, progress); err != nil {
			return err
		}
	}
	fmt.Fprintf(progress, "%s == 下载 %s %s (%s)\n", time.Now().Format("15:04:05"), tag, assetName(), nt.note())
	if err := downloadVia(ctx, nt, base+assetName(), newBin, progress); err != nil {
		fmt.Fprintf(progress, "%s 下载失败: %v (再跑同一条命令会续传)\n", time.Now().Format("15:04:05"), err)
		return fmt.Errorf("下载 %s: %w", assetName(), err)
	}
	sums, err := fetchTextVia(ctx, nt, base+"SHA256SUMS")
	if err != nil {
		return fmt.Errorf("下载 SHA256SUMS: %w", err)
	}
	sum, err := checkSum(newBin, assetName(), sums)
	if err != nil {
		os.Remove(newBin)
		return err
	}
	v, err := binaryVersion(newBin)
	if err != nil {
		return err
	}
	if plainVersion(v) != plainVersion(tag) {
		return fmt.Errorf("版本对不上: 包里是 %s, 发布是 %s", v, tag)
	}
	fmt.Fprintf(out, "已下载 %s, sha256 %s %s\n", v, sum[:16], sumVerified)
	cmd := exec.Command(newBin, "upgrade", "--swap", newBin, bin, v)
	cmd.Stdout, cmd.Stderr, cmd.Dir = lf, lf, "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	cmd.Process.Release()
	fmt.Fprintf(out, "后台切换 %s -> %s 已开始 (pid %d), 结果看 %s: 最后一行 OK 或 ROLLBACK\n", bin, v, cmd.Process.Pid, upgradeLog)
	return nil
}

// fetchText GETs a small file. CI replaces SHA256SUMS when it adds the
// other platforms to a release, so a 404 gets two more tries.
func fetchText(ctx context.Context, url string) (string, error) { return fetchTextVia(ctx, nil, url) }

func fetchTextVia(ctx context.Context, nt *upgradeNet, url string) (string, error) {
	var err error
	for try := 0; try < 3; try++ {
		if try > 0 {
			time.Sleep(2 * time.Second)
		}
		var code int
		var raw []byte
		if code, raw, err = get(ctx, nt, url); err == nil && code == 200 {
			return string(raw), nil
		} else if err == nil {
			err = fmt.Errorf("HTTP %d", code)
			if code != 404 {
				break
			}
		}
	}
	return "", err
}

func get(ctx context.Context, nt *upgradeNet, url string) (int, []byte, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := nt.do(req, time.Minute, false)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw, err
}

// releasePoll is how often --wait checks for the release; tests shorten it.
var releasePoll = 3 * time.Second

// waitRelease returns once the release under base has this platform's
// binary and SHA256SUMS, checking every releasePoll for up to 30 minutes.
// A release page that does not exist yet answers 404.
func waitRelease(ctx context.Context, nt *upgradeNet, base string, progress io.Writer) error {
	ready := func(name string) bool {
		req, _ := http.NewRequestWithContext(ctx, "GET", base+name, nil)
		req.Header.Set("Range", "bytes=0-0")
		resp, err := nt.do(req, 20*time.Second, false)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200 || resp.StatusCode == 206
	}
	said := false
	for end := time.Now().Add(30 * time.Minute); time.Now().Before(end); time.Sleep(releasePoll) {
		if ready(assetName()) && ready("SHA256SUMS") {
			return nil
		}
		if !said {
			said = true
			fmt.Fprintf(progress, "%s 还没发布 %s, 每 %v 查一次\n", time.Now().Format("15:04:05"), base+assetName(), releasePoll)
		}
	}
	return errors.New("30 分钟内没等到发布")
}

// proxyNote says how a request to url leaves this process on the default route.
func proxyNote(url string) string {
	req, _ := http.NewRequest("GET", url, nil)
	if p, err := http.ProxyFromEnvironment(req); err == nil && p != nil {
		return "经代理 " + p.Redacted()
	}
	return "直连"
}

// upgradeAll upgrades this machine and every target in also at the same
// time, each line of output prefixed with where it came from. A target is an
// ssh host or hxoa:<profile>; there the running hxoad runs the same upgrade.
func upgradeAll(tag string, wait bool, also []string, out io.Writer) int {
	if tag == "" {
		r, err := latestRelease(context.Background())
		if err != nil {
			fmt.Fprintln(out, "hxoad upgrade: 查最新版本:", err)
			return 1
		}
		tag = r.tag
	}
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	var mu sync.Mutex
	errs := make([]error, len(also)+1)
	var wg sync.WaitGroup
	run := func(i int, name string, f func(io.Writer) error) {
		defer wg.Done()
		w := &prefixWriter{mu: &mu, out: out, prefix: "[" + name + "] "}
		errs[i] = f(w)
		w.flush()
	}
	wg.Add(len(also) + 1)
	go run(0, "本机", func(w io.Writer) error { return upgrade(tag, wait, w) })
	for i, t := range also {
		go run(i+1, t, func(w io.Writer) error { return remoteUpgrade(t, tag, wait, w) })
	}
	wg.Wait()
	code := 0
	for i, name := range append([]string{"本机"}, also...) {
		if errs[i] != nil {
			code = 1
			fmt.Fprintf(out, "%s: 失败 %v\n", name, errs[i])
		} else {
			fmt.Fprintf(out, "%s: 已开始切换到 %s\n", name, tag)
		}
	}
	return code
}

// remoteUpgrade runs "hxoad upgrade" on target with the binary its running
// hxoad started from, which may differ from the hxoad on PATH there.
func remoteUpgrade(target, tag string, wait bool, w io.Writer) error {
	script := remoteScript(tag, wait)
	if p, ok := strings.CutPrefix(target, "hxoa:"); ok {
		return hxoaJob(func(args ...string) *exec.Cmd {
			cmd := exec.Command("hxoa", args...)
			cmd.Env = append(os.Environ(), "HXOA_PROFILE="+p)
			return cmd
		}, script, w)
	}
	cmd := exec.Command("ssh", "-o", "BatchMode=yes", target, "bash -lc '"+script+"'")
	cmd.Stdout, cmd.Stderr = w, w
	return cmd.Run()
}

// sumVerified ends the line upgrade prints once the download checks out,
// right before it starts the swap.
const sumVerified = "与 SHA256SUMS 一致"

func remoteScript(tag string, wait bool) string {
	script := `b=$(readlink /proc/$(pgrep -xo hxoad)/exe 2>/dev/null); b=${b%" (deleted)"}; exec "${b:-hxoad}" upgrade ` + tag
	if wait {
		script += " --wait"
	}
	return script
}

// hxoaExitRunning is hxoa's exit code for a job still running.
const hxoaExitRunning = 5

// hxoaJob runs script as a background job through the hxoa client and polls
// it until it ends, since a foreground hxoa exec hands off after 60 seconds
// and --wait can take minutes. Each poll replies with all output so far, so
// only the new part is written to w.
func hxoaJob(hxoa func(args ...string) *exec.Cmd, script string, w io.Writer) error {
	var errb bytes.Buffer
	start := hxoa("exec", "--bg", "--timeout", "1800", script)
	start.Stderr = &errb
	raw, err := start.Output()
	id, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "job ")
	if err != nil || !ok || id == "" {
		w.Write(errb.Bytes())
		return fmt.Errorf("hxoa exec --bg: %v %s", err, strings.TrimSpace(string(raw)))
	}
	printed := ""
	for end := time.Now().Add(35 * time.Minute); ; {
		var so, se bytes.Buffer
		poll := hxoa("job", id, "--wait", "45")
		poll.Stdout, poll.Stderr = &so, &se
		err := poll.Run()
		if now := so.String(); strings.HasPrefix(now, printed) {
			io.WriteString(w, now[len(printed):])
			printed = now
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == hxoaExitRunning && time.Now().Before(end) {
			continue
		}
		if err != nil && strings.Contains(printed, sumVerified) {
			// The swap restarts the hxoad the job ran in, which can end
			// the job's last poll; the binary was already verified.
			fmt.Fprintf(w, "远端 hxoad 已在重启 (job %s 随之结束), 结果看那边 %s\n", id, upgradeLog)
			return nil
		}
		if err != nil {
			w.Write(se.Bytes())
			return fmt.Errorf("job %s: %w", id, err)
		}
		return nil
	}
}

// prefixWriter writes whole lines, each with prefix, under a shared lock.
type prefixWriter struct {
	mu     *sync.Mutex
	out    io.Writer
	prefix string
	buf    []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			return len(b), nil
		}
		p.mu.Lock()
		fmt.Fprintf(p.out, "%s%s\n", p.prefix, p.buf[:i])
		p.mu.Unlock()
		p.buf = p.buf[i+1:]
	}
}

func (p *prefixWriter) flush() {
	if len(p.buf) > 0 {
		p.Write([]byte("\n"))
	}
}

// checkSum verifies file against the line for name in a SHA256SUMS text.
func checkSum(file, name, sums string) (string, error) {
	want := ""
	sc := bufio.NewScanner(strings.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			want = strings.ToLower(f[0])
		}
	}
	if want == "" {
		return "", errors.New("SHA256SUMS 里没有 " + name)
	}
	fh, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return "", err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return "", fmt.Errorf("sha256 不符: 下载的 %s, SHA256SUMS 写的 %s", got, want)
	}
	return got, nil
}

// swapCLI is the detached half: back up, install, restart, probe, roll back.
func swapCLI(newBin, bin, v string) int {
	logf := func(f string, a ...any) { fmt.Printf(time.Now().Format("15:04:05 ")+f+"\n", a...) }
	old, _ := binaryVersion(bin)
	bak := fmt.Sprintf("%s.bak-%s-%s", bin, strings.TrimPrefix(plainVersion(old), "v"), time.Now().Format("20060102150405"))
	logf("== 切换 %s: %s -> %s, 备份 %s", bin, old, v, bak)
	if err := installBin(bak, bin); err != nil {
		logf("备份失败, 不切换: %v", err)
		return 1
	}
	r := newRestarter()
	logf("重启方式: %s", r.name())
	if err := r.swap(newBin, bin); err == nil && portsUp() {
		logf("OK %s 在跑, 7070/7071 通", v)
		os.RemoveAll(filepath.Dir(newBin))
		return 0
	} else if err != nil {
		logf("切换出错: %v", err)
	}
	logf("ROLLBACK 新版本没起来, 换回 %s", old)
	if err := r.swap(bak, bin); err != nil || !portsUp() {
		logf("回滚后仍没起来 (%v), 要人工处理: 备份在 %s", err, bak)
		return 1
	}
	logf("已回滚, %s 在跑", old)
	return 1
}

// installBin copies src over dst through a rename, so a running dst is not touched.
func installBin(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, in)
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// restarter stops and starts the running hxoad around a binary install.
type restarter struct {
	hot         bool // try hotSignal first; newRestarter sets it, tests opt in
	webx, token string
	unit        string   // systemd system unit that runs hxoad and restarts it
	args, env   []string // the running hxoad's command line and environment, for a direct start
}

// newRestarter uses HX-webx when its agent token exists (HXOA_WEBX_API,
// HXOA_WEBX_SERVICE override the address and service), else restarts the
// running hxoad directly with its own command line.
func newRestarter() *restarter {
	r := &restarter{hot: true}
	home, _ := os.UserHomeDir()
	if tok, err := os.ReadFile(filepath.Join(home, ".hxwebx", "agent-token")); err == nil {
		r.webx = envOr("HXOA_WEBX_API", "http://127.0.0.1:36000") + "/api/services/" + envOr("HXOA_WEBX_SERVICE", "hxoa")
		r.token = strings.TrimSpace(string(tok))
		return r
	}
	for _, pid := range hxoadPids() {
		cg, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
		if u := systemUnit(string(cg)); u != "" && restartsOnStop(unitRestart(u)) {
			r.unit = u
			return r
		}
		raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		r.args = strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		raw, _ = os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
		r.env = strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		break
	}
	return r
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func (r *restarter) name() string {
	if r.webx != "" {
		return "HX-webx " + r.webx
	}
	if r.unit != "" {
		return "systemd 单元 " + r.unit + " 拉起"
	}
	return "直接重启 " + strings.Join(r.args, " ")
}

func (r *restarter) swap(src, bin string) error {
	if r.hot {
		if done, err := hotSwap(src, bin); done {
			return err
		}
	}
	if r.unit != "" {
		// The unit starts hxoad again by itself. Starting one here as
		// well would hold the ports outside the unit, and the unit would
		// then fail to bind and restart in a loop.
		if err := installBin(bin, src); err != nil {
			return err
		}
		old := map[int]bool{}
		for _, pid := range listHxoad() {
			old[pid] = true
		}
		stopHxoad()
		for end := time.Now().Add(unitWait); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			for _, pid := range listHxoad() {
				if !old[pid] {
					return nil
				}
			}
		}
		return fmt.Errorf("systemd 单元 %s %s 内没有拉起 hxoad", r.unit, unitWait)
	}
	if r.webx != "" {
		r.api("stop")
		time.Sleep(2 * time.Second)
		killHxoad()
		if err := installBin(bin, src); err != nil {
			return err
		}
		return r.api("start")
	}
	if len(r.args) == 0 {
		if err := installBin(bin, src); err != nil {
			return err
		}
		return errors.New("找不到在跑的 hxoad 的命令行, 只换了文件, 请自己重启")
	}
	// New first, old after: the new hxoad binds next to the old one
	// (SO_REUSEPORT), and the old one stops only once the new one listens,
	// so the ports never close.
	old := listHxoad()
	if err := installBin(bin, src); err != nil {
		return err
	}
	pid, exited, err := startHxoad(bin, r.args[1:], r.env)
	if err != nil {
		return err
	}
	addrs := []string{envIn(r.env, "HXOA_AGENT_ADDR", "127.0.0.1:7070"), envIn(r.env, "HXOA_ADMIN_ADDR", "127.0.0.1:7071")}
	for end := time.Now().Add(newListenWait); time.Now().Before(end) && !listensOn(pid, addrs); time.Sleep(100 * time.Millisecond) {
		select {
		case <-exited:
			return fmt.Errorf("新的 hxoad (pid %d) 没监听就退出了, 旧的还在跑", pid)
		default:
		}
	}
	// Not listening yet: an old hxoad without SO_REUSEPORT holds the
	// ports, and the new one binds as soon as it exits (one short gap).
	stopPids(old)
	select {
	case <-exited:
		return fmt.Errorf("新的 hxoad (pid %d) 起来后退出了", pid)
	default:
	}
	return nil
}

// The direct swap's process hooks; tests replace them.
var (
	startHxoad    = startDetached
	listensOn     = pidListens
	stopPids      = termPids
	newListenWait = 5 * time.Second
)

// startDetached starts bin in its own session; exited closes when it ends.
func startDetached(bin string, args, env []string) (int, <-chan struct{}, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env, cmd.Dir = env, "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	return cmd.Process.Pid, exited, nil
}

// envIn is k from an environment list, else def.
func envIn(env []string, k, def string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, k+"="); ok && v != "" {
			return v
		}
	}
	return envOr(k, def)
}

// The hot swap's hooks and waits; tests replace them.
var (
	signalPid  = func(pid int) error { return syscall.Kill(pid, hotSignal) }
	exeInode   = pidExeInode
	hotAckWait = 3 * time.Second
	hotWait    = 60 * time.Second // its requests drain first (agent Grace 20s)
)

// hotSwap installs src as bin and asks the one running hxoad to exec into
// it in place (hotSignal). done is false when it did not acknowledge (an
// hxoad from before hot signals, or cold upgrades): the caller restarts it
// instead, over the binary already installed.
func hotSwap(src, bin string) (done bool, err error) {
	pids := listHxoad()
	if len(pids) != 1 {
		return false, nil
	}
	pid := pids[0]
	if err := installBin(bin, src); err != nil {
		return true, err
	}
	st, err := os.Stat(bin)
	if err != nil {
		return true, err
	}
	want := st.Sys().(*syscall.Stat_t).Ino
	// Its /tmp through /proc/<pid>/root, in case a unit gives it PrivateTmp.
	acks := []string{filepath.Join(fmt.Sprintf("/proc/%d/root", pid), hotAckPath(pid)), hotAckPath(pid)}
	for _, a := range acks {
		os.Remove(a)
	}
	if err := signalPid(pid); err != nil {
		return false, nil
	}
	acked := false
	for end := time.Now().Add(hotAckWait); !acked && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		for _, a := range acks {
			if _, err := os.Stat(a); err == nil {
				acked = true
				defer os.Remove(a)
				break
			}
		}
	}
	if !acked {
		return false, nil
	}
	for end := time.Now().Add(hotWait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		ino, alive := exeInode(pid)
		if !alive {
			return true, fmt.Errorf("hxoad (pid %d) 热切换时退出了", pid)
		}
		if ino == want {
			return true, nil
		}
	}
	return true, fmt.Errorf("hxoad (pid %d) %v 内没有热切换到 %s", pid, hotWait, bin)
}

// pidExeInode is the inode of the file pid runs; alive is false once it is gone.
func pidExeInode(pid int) (ino uint64, alive bool) {
	st, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		_, gone := os.Stat(fmt.Sprintf("/proc/%d", pid))
		return 0, gone == nil
	}
	return st.Sys().(*syscall.Stat_t).Ino, true
}

// pidListens reports whether pid holds a listening TCP socket on the port
// of every addr, from its socket fds and /proc/net/tcp{,6}.
func pidListens(pid int, addrs []string) bool {
	mine := map[string]bool{}
	ents, _ := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	for _, e := range ents {
		l, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, e.Name()))
		if ino, ok := strings.CutPrefix(l, "socket:["); err == nil && ok {
			mine[strings.TrimSuffix(ino, "]")] = true
		}
	}
	ports := map[uint64]bool{}
	for _, t := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		raw, _ := os.ReadFile(t)
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode
			if len(f) < 10 || f[3] != "0A" || !mine[f[9]] {
				continue
			}
			if i := strings.LastIndexByte(f[1], ':'); i >= 0 {
				if p, err := strconv.ParseUint(f[1][i+1:], 16, 16); err == nil {
					ports[p] = true
				}
			}
		}
	}
	for _, a := range addrs {
		_, ps, err := net.SplitHostPort(a)
		p, err2 := strconv.ParseUint(ps, 10, 16)
		if err != nil || err2 != nil || !ports[p] {
			return false
		}
	}
	return true
}

func (r *restarter) api(action string) error {
	req, _ := http.NewRequest("POST", r.webx+"/"+action, nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HX-webx %s: HTTP %d", action, resp.StatusCode)
	}
	return nil
}

// systemUnit names the system service a process runs in, from its
// /proc/<pid>/cgroup ("0::/system.slice/hxoad.service"), or "" for a
// process outside one (a user session, a user manager's unit, a shell).
func systemUnit(cgroup string) string {
	for _, l := range strings.Split(cgroup, "\n") {
		path, ok := strings.CutPrefix(strings.TrimSpace(l), "0::")
		if !ok || !strings.HasPrefix(path, "/system.slice/") {
			continue
		}
		u := strings.TrimPrefix(path, "/system.slice/")
		if i := strings.IndexByte(u, '/'); i >= 0 {
			u = u[:i]
		}
		if strings.HasSuffix(u, ".service") {
			return u
		}
	}
	return ""
}

// unitRestart reads a unit's Restart= setting; tests replace it.
var unitRestart = func(unit string) string {
	out, err := exec.Command("systemctl", "show", "-p", "Restart", "--value", unit).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// The systemd swap's process hooks; tests replace them so they never touch a real hxoad.
var (
	listHxoad = hxoadPids
	stopHxoad = killHxoad
	unitWait  = 30 * time.Second
)

// restartsOnStop reports whether systemd starts the service again after
// its process exits on SIGTERM, which systemd counts as a clean exit.
func restartsOnStop(restart string) bool {
	return restart == "always" || restart == "on-success"
}

// hxoadPids lists running hxoad servers, not this process or the sync and upgrade commands.
func hxoadPids() []int {
	var out []int
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		cmdline, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		args := strings.Split(string(cmdline), "\x00")
		if strings.TrimSpace(string(comm)) == "hxoad" && !(len(args) > 1 && (args[1] == "upgrade" || args[1] == "sync")) {
			out = append(out, pid)
		}
	}
	return out
}

func killHxoad() { termPids(hxoadPids()) }

// termPids sends pids SIGTERM, then SIGKILL to those still running after
// termWait; SIGTERM first lets hxoad finish requests in flight (stopGrace).
func termPids(pids []int) {
	for _, pid := range pids {
		syscall.Kill(pid, syscall.SIGTERM)
	}
	alive := func() (out []int) {
		for _, pid := range pids {
			if syscall.Kill(pid, 0) == nil && !zombie(pid) {
				out = append(out, pid)
			}
		}
		return out
	}
	for end := time.Now().Add(termWait); time.Now().Before(end) && len(alive()) > 0; {
		time.Sleep(250 * time.Millisecond)
	}
	for _, pid := range alive() {
		syscall.Kill(pid, syscall.SIGKILL)
	}
}

// termWait is how long termPids waits after SIGTERM, above hxoad's stopGrace.
var termWait = 12 * time.Second

func zombie(pid int) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	s := string(raw)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
		return s[i+2] == 'Z'
	}
	return false
}

// portsUp waits up to 30 seconds for the agent and panel ports.
func portsUp() bool {
	urls := []string{"http://" + envOr("HXOA_AGENT_ADDR", "127.0.0.1:7070") + "/", "http://" + envOr("HXOA_ADMIN_ADDR", "127.0.0.1:7071") + "/"}
	c := &http.Client{Timeout: 2 * time.Second}
	for i := 0; i < 30; i++ {
		ok := true
		for _, u := range urls {
			resp, err := c.Get(u)
			if err != nil {
				ok = false
				break
			}
			resp.Body.Close()
		}
		if ok {
			return true
		}
		time.Sleep(time.Second)
	}
	return false
}

// serverBin is the binary the running hxoad server started from, else this one.
func serverBin() (string, error) {
	for _, pid := range hxoadPids() {
		if p, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
			return strings.TrimSuffix(p, " (deleted)"), nil
		}
	}
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}
