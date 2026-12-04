package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The update and restart buttons run as one background job at a time; the
// panel polls its log. The job is saved to <data>/update-job.json so that
// the process the job execs into can report how it ended. Every step before
// the exec works on temporary files, so a failure leaves the running
// version as it was.

// UpdateJob is one run of the update or restart button.
type UpdateJob struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`  // release | source | restart
	State   string    `json:"state"` // running | restarting | done | failed
	Step    string    `json:"step,omitempty"`
	Log     []string  `json:"log"`
	Error   string    `json:"error,omitempty"`
	From    string    `json:"from"`
	To      string    `json:"to,omitempty"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitempty"`
}

const jobLogMax = 600

func (u *Updater) jobPath() string { return filepath.Join(u.DataDir, "update-job.json") }

// Job returns a copy of the current or last job.
func (u *Updater) Job() *UpdateJob {
	u.jobMu.Lock()
	defer u.jobMu.Unlock()
	if !u.loaded {
		u.loaded = true
		u.loadJobLocked()
	}
	if u.job == nil {
		return nil
	}
	c := *u.job
	c.Log = append([]string{}, u.job.Log...)
	return &c
}

// loadJobLocked picks up the job the previous process saved. One that was
// restarting has ended with this process answering.
func (u *Updater) loadJobLocked() {
	raw, err := os.ReadFile(u.jobPath())
	if err != nil {
		return
	}
	var j UpdateJob
	if json.Unmarshal(raw, &j) != nil {
		return
	}
	if j.State == "restarting" || j.State == "running" {
		if j.State == "running" {
			j.State, j.Error = "failed", "hxoad 在任务中途退出了"
		} else {
			j.State = "done"
			j.Log = append(j.Log, "已重启, 现在运行 "+ServerVersion)
		}
		j.To = ServerVersion
		j.Ended = time.Now()
		u.job = &j
		u.saveJobLocked()
		return
	}
	u.job = &j
}

func (u *Updater) saveJobLocked() {
	if u.job == nil || u.DataDir == "" {
		return
	}
	raw, _ := json.MarshalIndent(u.job, "", "  ")
	tmp := u.jobPath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		os.Rename(tmp, u.jobPath())
	}
}

func (u *Updater) logf(format string, a ...any) {
	u.addLog(fmt.Sprintf(format, a...))
}

func (u *Updater) addLog(line string) {
	u.jobMu.Lock()
	defer u.jobMu.Unlock()
	if u.job == nil {
		return
	}
	if len(line) > 600 {
		line = line[:600] + "…"
	}
	u.job.Log = append(u.job.Log, line)
	if n := len(u.job.Log); n > jobLogMax {
		u.job.Log = append([]string{"… (前面的输出省略)"}, u.job.Log[n-jobLogMax+1:]...)
	}
}

func (u *Updater) step(name string) {
	u.jobMu.Lock()
	if u.job != nil {
		u.job.Step = name
		u.saveJobLocked()
	}
	u.jobMu.Unlock()
	u.addLog("▶ " + name)
}

func (u *Updater) finish(state, to string, err error) {
	u.jobMu.Lock()
	defer u.jobMu.Unlock()
	if u.job == nil {
		return
	}
	u.job.State = state
	if to != "" {
		u.job.To = to
	}
	if err != nil {
		u.job.Error = err.Error()
		u.job.Log = append(u.job.Log, "✗ "+err.Error())
	}
	if state != "restarting" {
		u.job.Ended = time.Now()
	}
	u.saveJobLocked()
}

// Start runs the update (kind release or source) or a plain restart in the
// background. It fails when a job is already running.
func (u *Updater) Start(kind string) (*UpdateJob, error) {
	u.Job() // load the saved job first
	if !u.mu.TryLock() {
		return nil, errors.New("已经有更新或重启在进行")
	}
	dir, from := "", ""
	if kind == "update" {
		kind = "release"
		if dir, from = u.sourceDir(); dir != "" {
			kind = "source"
		}
	}
	u.jobMu.Lock()
	u.job = &UpdateJob{ID: randHex(4), Kind: kind, State: "running", From: ServerVersion, Started: time.Now(), Log: []string{}}
	u.saveJobLocked()
	u.jobMu.Unlock()
	go func() {
		defer u.mu.Unlock()
		var err error
		switch kind {
		case "restart":
			err = u.runRestart()
		case "source":
			err = u.runSource(dir, from)
		default:
			err = u.runRelease()
		}
		if err != nil {
			u.finish("failed", "", err)
			log.Printf("面板任务 %s 失败: %v", kind, err)
		}
	}()
	return u.Job(), nil
}

// restartSoon marks the job restarting, gives the panel a moment to see it,
// then execs; only a failed exec returns.
func (u *Updater) restartSoon(to string, exec func() error) error {
	if u.Hot != nil {
		u.logf("热切换中: 正在处理的请求先做完, 运行中的命令和隧道不中断")
	} else {
		u.logf("重启中, 连接会断开几秒")
	}
	u.finish("restarting", to, nil)
	time.Sleep(1500 * time.Millisecond)
	if err := exec(); err != nil {
		return fmt.Errorf("重启失败, 继续运行 %s: %w", ServerVersion, err)
	}
	return nil
}

func (u *Updater) runRestart() error {
	u.step("重启 hxoad")
	return u.restartSoon(ServerVersion, u.RestartSelf)
}

func (u *Updater) runRelease() error {
	u.step("查 GitHub 最新版本并下载")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	v, err := u.apply(ctx)
	if err != nil {
		return err
	}
	u.logf("已下载并校验 %s", v)
	return u.restartSoon(v, u.Restart)
}

// toolPath finds a build tool even when hxoad was started with a bare PATH
// (a desktop launcher, systemd).
func toolPath(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	h, _ := os.UserHomeDir()
	for _, d := range []string{"/usr/local/go/bin", h + "/go/bin", h + "/.local/bin", h + "/.local/go/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/opt/homebrew/bin", "/snap/bin"} {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("找不到 " + name + ", 请确认它在 hxoad 的 PATH 里")
}

// logWriter turns command output into log lines.
type logWriter struct {
	u   *Updater
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		b := w.buf.Bytes()
		i := bytes.IndexAny(b, "\r\n")
		if i < 0 {
			break
		}
		if l := strings.TrimRight(string(b[:i]), " \t"); l != "" {
			w.u.addLog("  " + l)
		}
		w.buf.Next(i + 1)
	}
	return len(p), nil
}

func (w *logWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if l := strings.TrimSpace(w.buf.String()); l != "" {
		w.u.addLog("  " + l)
	}
	w.buf.Reset()
}

// run runs one build command in dir, streaming its output into the log.
func (u *Updater) run(dir string, timeout time.Duration, env []string, name string, args ...string) error {
	p, err := toolPath(name)
	if err != nil {
		return err
	}
	u.logf("$ %s %s", name, strings.Join(args, " "))
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p, args...)
	cmd.Dir = dir
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "PATH="+filepath.Dir(p)+string(os.PathListSeparator)+path)
	cmd.Env = append(cmd.Env, env...)
	w := &logWriter{u: u}
	cmd.Stdout, cmd.Stderr = w, w
	err = cmd.Run()
	w.flush()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s 超时 (%s)", name, timeout)
	}
	if err != nil {
		return fmt.Errorf("%s %s 失败: %w", name, firstArg(args), err)
	}
	return nil
}

func firstArg(a []string) string {
	if len(a) == 0 {
		return ""
	}
	return a[0]
}

// runSource pulls the checkout, builds the panel and hxoad, verifies the
// binary and stages it. Only the final rename and exec touch what runs.
func (u *Updater) runSource(dir, from string) error {
	u.step("检查源码目录 " + dir)
	si := u.sourceStatus(context.Background(), dir, from, true)
	if si.FetchError != "" {
		u.logf("%s", si.FetchError)
	}
	if si.Error != "" {
		return errors.New(si.Error)
	}
	if !si.Ready {
		for _, d := range si.Dirty {
			u.logf("  %s", d)
		}
		return errors.New(si.Reason)
	}
	old := si.Head
	u.logf("分支 %s, HEAD %s, 落后 %s %d 个提交", si.Branch, short(old), si.Upstream, si.Behind)
	if si.Behind > 0 {
		u.step("git pull --ff-only")
		remote, branch, _ := strings.Cut(si.Upstream, "/")
		if err := u.run(dir, 3*time.Minute, nil, "git", "pull", "--ff-only", remote, branch); err != nil {
			return err
		}
	}
	head, _ := git(dir, "rev-parse", "HEAD")
	if head != old {
		u.logf("HEAD %s → %s", short(old), short(head))
	}

	ui := filepath.Join(dir, "web", "ui")
	lockChanged := false
	if head != old {
		if out, _ := git(dir, "diff", "--name-only", old, head, "--", "web/ui/package-lock.json", "web/ui/package.json"); out != "" {
			lockChanged = true
		}
	}
	if _, err := os.Stat(filepath.Join(ui, "node_modules")); err != nil || lockChanged {
		reason := "依赖有变化"
		if !lockChanged {
			reason = "还没装依赖"
		}
		u.step("npm ci (" + reason + ")")
		if err := u.run(ui, 15*time.Minute, nil, "npm", "ci", "--no-audit", "--no-fund"); err != nil {
			return err
		}
	}
	u.step("构建面板 (npm run build → web/static)")
	if err := u.run(ui, 10*time.Minute, nil, "npm", "run", "build"); err != nil {
		return err
	}
	if st, _ := git(dir, "status", "--porcelain", "--", "web/static"); st != "" {
		u.logf("注意: 构建出的 web/static 和提交里的不一样 (提交前没重新构建面板?), 改动留在源码目录里")
	}

	u.step("构建 hxoad (go build)")
	dst := stagedPath(u.DataDir)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".part"
	os.Remove(tmp)
	ld := "-X github.com/HengXin666/hxoa/internal/server.BuildSource=" + dir
	if strings.ContainsAny(dir, " \t") {
		ld = "-X 'github.com/HengXin666/hxoa/internal/server.BuildSource=" + dir + "'"
	}
	if err := u.run(dir, 10*time.Minute, []string{"CGO_ENABLED=0"}, "go", "build", "-trimpath", "-ldflags", ld, "-o", tmp, "./cmd/hxoad"); err != nil {
		os.Remove(tmp)
		return err
	}

	u.step("校验新版本 (-version)")
	v, err := binaryVersion(tmp)
	if err == nil && newerVersion(ServerVersion, v) {
		err = fmt.Errorf("源码里的版本 %s 比正在运行的 %s 旧, 不安装", v, ServerVersion)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	u.logf("新版本 %s", v)
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	u.logf("已放到 %s", dst)
	return u.restartSoon(v, u.Restart)
}

func short(h string) string {
	if len(h) > 9 {
		return h[:9]
	}
	return h
}

// updateRoutes serves the update area of the panel. Panel only: building
// and restarting hxoad is never reachable with an agent or admin token.
func (s *Server) updateRoutes(mux *http.ServeMux) {
	missing := func(w http.ResponseWriter) bool {
		if s.Update == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "这个版本不支持面板升级"})
			return true
		}
		return false
	}
	mux.HandleFunc("GET /api/update", func(w http.ResponseWriter, r *http.Request) {
		if missing(w) {
			return
		}
		fetch := r.URL.Query().Get("fetch") == "1"
		writeJSON(w, 200, map[string]any{"ok": true, "update": s.Update.Check(r.Context(), fetch)})
	})
	start := func(kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if missing(w) {
				return
			}
			j, err := s.Update.Start(kind)
			op := map[string]string{"update": "update", "restart": "restart"}[kind]
			if err != nil {
				s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: op, OK: false, Note: err.Error()})
				writeJSON(w, 409, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: op, Target: j.Kind, OK: true})
			writeJSON(w, 200, map[string]any{"ok": true, "job": j})
		}
	}
	mux.HandleFunc("POST /api/update", start("update"))
	mux.HandleFunc("POST /api/restart", start("restart"))
	mux.HandleFunc("GET /api/update/job", func(w http.ResponseWriter, r *http.Request) {
		if missing(w) {
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "job": s.Update.Job(), "server": ServerVersion})
	})
	mux.HandleFunc("POST /api/update/source", func(w http.ResponseWriter, r *http.Request) {
		if missing(w) {
			return
		}
		var in struct {
			Dir string `json:"dir"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		dir := strings.TrimSpace(in.Dir)
		if dir != "" {
			abs, err := checkSourceDir(dir)
			if err != nil {
				writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			dir = abs
		}
		if s.Store == nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": "没有状态存储"})
			return
		}
		if err := s.Store.SetUpdateConfig(UpdateConfig{SourceDir: dir}); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "update-source", Target: dir, OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "update": s.Update.Check(r.Context(), false)})
	})
}
