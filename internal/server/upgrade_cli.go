package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// hxoad upgrade [vX.Y.Z]: download a release, check it against the
// release's SHA256SUMS, then a detached copy of this command swaps the
// installed binary, restarts hxoad (through HX-webx when it owns the
// service, which keeps its launch wrapper; by stopping it and letting
// systemd start the new binary when a system unit that restarts it runs
// it) and rolls back when the agent or panel port does not come up.

const upgradeLog = "/tmp/hxoad-upgrade.log"

// UpgradeCLI runs hxoad upgrade and returns the exit code.
func UpgradeCLI(args []string, out io.Writer) int {
	if len(args) >= 4 && args[0] == "--swap" {
		return swapCLI(args[1], args[2], args[3])
	}
	tag := ""
	for _, a := range args {
		switch {
		case a == "-h" || a == "--help" || a == "help":
			fmt.Fprint(out, upgradeUsage)
			return 0
		case strings.HasPrefix(a, "-") || tag != "" || !tagRe.MatchString(a):
			fmt.Fprintf(out, "hxoad upgrade: 不认识的参数 %q\n%s", a, upgradeUsage)
			return 2
		default:
			tag = a
		}
	}
	if err := upgrade(tag, out); err != nil {
		fmt.Fprintln(out, "hxoad upgrade:", err)
		return 1
	}
	return 0
}

const upgradeUsage = `用法: hxoad upgrade [vX.Y.Z]
  下载该版本 (不写就是最新版), 核对 SHA256SUMS 后在后台切换并重启 hxoad, 起不来就回滚.
  下载 60 秒没收到数据才算失败, 断了按 Range 续传; 进度和结果写在 ` + upgradeLog + `
`

var tagRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

func upgrade(tag string, out io.Writer) error {
	bin, err := serverBin()
	if err != nil {
		return err
	}
	// No overall deadline: a slow link may take many minutes; download fails
	// only when no bytes arrive for downloadIdle.
	ctx := context.Background()
	if tag == "" {
		r, err := latestRelease(ctx)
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
	newBin := filepath.Join(dir, "hxoad")
	fmt.Fprintf(progress, "%s == 下载 %s %s\n", time.Now().Format("15:04:05"), tag, assetName())
	if err := downloadResume(ctx, base+assetName(), newBin, progress); err != nil {
		fmt.Fprintf(progress, "%s 下载失败: %v (再跑同一条命令会续传)\n", time.Now().Format("15:04:05"), err)
		return fmt.Errorf("下载 %s: %w", assetName(), err)
	}
	sums, err := fetchText(ctx, base+"SHA256SUMS")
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
	fmt.Fprintf(out, "已下载 %s, sha256 %s 与 SHA256SUMS 一致\n", v, sum[:16])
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

func fetchText(ctx context.Context, url string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(raw), err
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
	webx, token string
	unit        string   // systemd system unit that runs hxoad and restarts it
	args, env   []string // the running hxoad's command line and environment, for a direct start
}

// newRestarter uses HX-webx when its agent token exists (HXOA_WEBX_API,
// HXOA_WEBX_SERVICE override the address and service), else restarts the
// running hxoad directly with its own command line.
func newRestarter() *restarter {
	r := &restarter{}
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
	}
	killHxoad()
	if err := installBin(bin, src); err != nil {
		return err
	}
	if r.webx != "" {
		return r.api("start")
	}
	if len(r.args) == 0 {
		return errors.New("找不到在跑的 hxoad 的命令行, 只换了文件, 请自己重启")
	}
	cmd := exec.Command(bin, r.args[1:]...)
	cmd.Env, cmd.Dir = r.env, "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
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

func killHxoad() {
	for _, pid := range hxoadPids() {
		syscall.Kill(pid, syscall.SIGTERM)
	}
	for i := 0; i < 20 && len(hxoadPids()) > 0; i++ {
		time.Sleep(250 * time.Millisecond)
	}
	for _, pid := range hxoadPids() {
		syscall.Kill(pid, syscall.SIGKILL)
	}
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
