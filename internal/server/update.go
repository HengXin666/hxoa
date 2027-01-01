package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Self-update from the panel. The new binary, a GitHub release or a build of
// the source checkout hxoad came from (update_source.go), is staged in the
// data dir (always writable, whatever the install: systemd with a root-owned
// binary, docker with a volume, a plain user binary) and the process execs
// into it, keeping its PID so any supervisor sees no restart, and handing
// over sockets, jobs and the tunnel (handoff.go). On later starts
// the installed binary hands over to the staged one while it is newer.
// Progress runs as one background job at a time (update_job.go).

const updateRepo = "HengXin666/hxoa"

// UpdateInfo is what the panel shows.
type UpdateInfo struct {
	Current   string      `json:"current"`
	Latest    string      `json:"latest,omitempty"`
	Available bool        `json:"available"`
	Notes     string      `json:"notes,omitempty"`
	Running   string      `json:"running"`
	Error     string      `json:"error,omitempty"`
	Mode      string      `json:"mode"`          // release | source
	Hot       bool        `json:"hot,omitempty"` // restarts hand over connections, jobs and the tunnel
	Build     BuildInfo   `json:"build"`
	Source    *SourceInfo `json:"source,omitempty"`
	// Candidates are workspaces that are hxoa checkouts, offered as the
	// source dir while none is set.
	Candidates []string   `json:"candidates,omitempty"`
	Job        *UpdateJob `json:"job,omitempty"`
}

// Updater checks for a newer hxoad (GitHub releases, or the source checkout
// it was built from) and installs it.
type Updater struct {
	DataDir string
	Before  func()   // stop children (the tunnel) before a cold exec
	Hot     *Handoff // set: upgrade without dropping connections, jobs or the tunnel
	Store   *Store   // update settings and workspaces; may be nil
	mu      sync.Mutex

	jobMu   sync.Mutex
	job     *UpdateJob
	loaded  bool
	fetchMu sync.Mutex
	fetched map[string]time.Time
}

// startExe is the binary this process started from, taken before an
// install can replace the file under that name.
var startExe = func() string {
	p, _ := os.Executable()
	return p
}()

func stagedPath(dataDir string) string { return filepath.Join(dataDir, "bin", "hxoad") }

func plainVersion(v string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(v), "hxoad/"), "v")
}

// newerVersion reports whether a > b for dotted numeric versions.
func newerVersion(a, b string) bool {
	pa, pb := strings.Split(plainVersion(a), "."), strings.Split(plainVersion(b), ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func binaryVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "-version").Output()
	if err != nil {
		return "", fmt.Errorf("新版本无法运行: %w", err)
	}
	v := strings.TrimSpace(string(out))
	if !strings.HasPrefix(v, "hxoad/") {
		return "", errors.New("下载的不是 hxoad: " + v)
	}
	return v, nil
}

type release struct {
	tag, asset, notes string
}

// latestRelease asks the GitHub API and, when it refuses (60 calls an hour
// per IP, often used up on shared cloud IPs), follows the releases/latest redirect.
func latestRelease(ctx context.Context) (*release, error) { return latestReleaseVia(ctx, nil) }

// latestReleaseVia is latestRelease on an upgrade's route; nil is the default one.
func latestReleaseVia(ctx context.Context, nt *upgradeNet) (*release, error) {
	r, err := latestFromAPI(ctx, nt)
	if err == nil {
		return r, nil
	}
	if r2, err2 := latestFromRedirect(ctx, nt); err2 == nil {
		return r2, nil
	}
	return nil, err
}

func assetName() string { return "hxoad-" + runtime.GOOS + "-" + runtime.GOARCH }

func latestFromRedirect(ctx context.Context, nt *upgradeNet) (*release, error) {
	base := "https://github.com/" + updateRepo + "/releases/"
	req, _ := http.NewRequestWithContext(ctx, "HEAD", base+"latest", nil)
	resp, err := nt.do(req, 20*time.Second, true)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	i := strings.LastIndex(loc, "/tag/")
	if i < 0 {
		return nil, fmt.Errorf("读不到最新版本 (HTTP %d)", resp.StatusCode)
	}
	tag := loc[i+len("/tag/"):]
	return &release{tag: tag, asset: base + "download/" + tag + "/" + assetName(), notes: loc}, nil
}

func latestFromAPI(ctx context.Context, nt *upgradeNet) (*release, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+updateRepo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "hxoad")
	resp, err := nt.do(req, 20*time.Second, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub 返回 HTTP %d", resp.StatusCode)
	}
	var r struct {
		Tag    string `json:"tag_name"`
		URL    string `json:"html_url"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	want := assetName()
	for _, a := range r.Assets {
		if a.Name == want {
			return &release{tag: r.Tag, asset: a.URL, notes: r.URL}, nil
		}
	}
	return nil, fmt.Errorf("%s 没有 %s 的安装包", r.Tag, want)
}

// Check compares the running version with the latest release, or with the
// upstream of the source checkout when hxoad has one. fetch runs git fetch
// first (at most every 20 seconds per checkout).
func (u *Updater) Check(ctx context.Context, fetch bool) UpdateInfo {
	info := UpdateInfo{Current: ServerVersion, Running: startExe, Mode: "release", Build: readBuildInfo(), Job: u.Job(), Hot: u.Hot != nil}
	if dir, from := u.sourceDir(); dir != "" {
		info.Mode = "source"
		src := u.sourceStatus(ctx, dir, from, fetch)
		info.Source = &src
		info.Latest = src.UpstreamVersion
		info.Available = src.Behind > 0
		info.Error = src.Error
		return info
	}
	info.Candidates = u.candidates()
	r, err := latestRelease(ctx)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.Latest, info.Notes = r.tag, r.notes
	info.Available = newerVersion(r.tag, ServerVersion)
	return info
}

// Apply downloads and verifies the latest release into the data dir and
// returns its version. Call Restart afterwards to switch to it.
func (u *Updater) Apply(ctx context.Context) (string, error) {
	if !u.mu.TryLock() {
		return "", errors.New("正在升级")
	}
	defer u.mu.Unlock()
	return u.apply(ctx)
}

func (u *Updater) apply(ctx context.Context) (string, error) {
	r, err := latestRelease(ctx)
	if err != nil {
		return "", err
	}
	if !newerVersion(r.tag, ServerVersion) {
		return "", errors.New("已经是最新版本 " + ServerVersion)
	}
	dst := stagedPath(u.DataDir)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp := dst + ".part"
	if err := download(ctx, r.asset, tmp); err != nil {
		return "", err
	}
	v, err := binaryVersion(tmp)
	if err == nil && plainVersion(v) != plainVersion(r.tag) {
		err = fmt.Errorf("版本对不上: 包里是 %s, 发布是 %s", v, r.tag)
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	log.Printf("已下载 %s 到 %s", v, dst)
	return v, nil
}

func download(ctx context.Context, url, dst string) error {
	os.Remove(dst)
	err := downloadResume(ctx, url, dst, io.Discard)
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// downloadIdle is how long a download may go without receiving a byte.
var downloadIdle = 60 * time.Second

const downloadTries = 3

// downloadResume fetches url into dst, continuing a partial dst with an HTTP
// Range request. There is no overall deadline: an attempt fails only when no
// bytes arrive for downloadIdle, and each retry resumes where it stopped.
// Progress lines go to progress. A failed download leaves dst for a later resume.
func downloadResume(ctx context.Context, url, dst string, progress io.Writer) error {
	return downloadVia(ctx, nil, url, dst, progress)
}

// errStalled is an attempt that got no byte for downloadIdle; errCutShort
// one whose connection ended before the whole body.
var (
	errStalled  = errors.New("stalled")
	errCutShort = errors.New("cut short")
)

// notYetWait is how long downloadVia keeps retrying an asset that answers
// 404 (a release still uploading) or a 5xx; notYetPoll is the first pause
// between those checks, doubling up to notYetPollMax. Tests shorten them.
var (
	notYetWait    = 10 * time.Minute
	notYetPoll    = 3 * time.Second
	notYetPollMax = 30 * time.Second
)

// errHTTP is a download answered with a status that is not the body.
type errHTTP struct{ code int }

func (e errHTTP) Error() string { return fmt.Sprintf("下载失败 HTTP %d", e.code) }

// notYet reports an answer worth waiting out: 404 while a release's assets
// are still being uploaded, or the server failing for a while.
func notYet(err error) (int, bool) {
	var h errHTTP
	if errors.As(err, &h) && (h.code == 404 || h.code == 429 || h.code >= 500) {
		return h.code, true
	}
	return 0, false
}

// downloadVia is downloadResume on an upgrade's route. A direct attempt that
// fails at the transport (a stall, refused, reset, TLS, a timeout) switches
// the route to HX-PXY once when one answers, and the proxy gets its own
// tries. A 404 or 5xx is waited out with backoff for up to notYetWait
// without using up a try: the release may still be uploading.
func downloadVia(ctx context.Context, nt *upgradeNet, url, dst string, progress io.Writer) error {
	var err error
	switched := false
	poll, waitUntil := notYetPoll, time.Time{}
	for try := 1; try <= downloadTries; try++ {
		if err = fetchRange(ctx, nt.client(0), url, dst, progress); err == nil || ctx.Err() != nil {
			break
		}
		if code, ok := notYet(err); ok {
			if waitUntil.IsZero() {
				waitUntil = time.Now().Add(notYetWait)
			}
			if time.Now().Add(poll).Before(waitUntil) {
				fmt.Fprintf(progress, "%s HTTP %d (发布可能还在上传), %v 后再试 (%s)\n", time.Now().Format("15:04:05"), code, poll, nt.note())
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(poll):
				}
				if poll *= 2; poll > notYetPollMax {
					poll = notYetPollMax
				}
				try-- // not a failed try
				continue
			}
		}
		fmt.Fprintf(progress, "%s 第 %d/%d 次下载中断 (%s): %v\n", time.Now().Format("15:04:05"), try, downloadTries, nt.note(), err)
		if transportErr(err) && !switched && nt.fallback(ctx, progress, directWhy(err)) {
			switched = true
			try = 0 // the proxy gets its own tries
		}
	}
	if err != nil {
		return err
	}
	if st, e := os.Stat(dst); e != nil || st.Size() < 1<<20 {
		os.Remove(dst)
		return fmt.Errorf("下载不完整 (%s)", dst)
	}
	return nil
}

func fetchRange(ctx context.Context, hc *http.Client, url, dst string, progress io.Writer) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	defer f.Close()
	have, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(downloadIdle, cancel)
	defer idle.Stop()
	stalled := func(err error) error {
		if ctx.Err() != nil && !idle.Stop() {
			return fmt.Errorf("%v 内没收到数据%w", downloadIdle, quiet(errStalled))
		}
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := hc.Do(req)
	if err != nil {
		return stalled(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0:
		return nil // already complete; the checksum decides
	case resp.StatusCode == http.StatusOK:
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		have = 0
	case resp.StatusCode != http.StatusPartialContent:
		return errHTTP{resp.StatusCode}
	}
	total := int64(-1)
	if resp.ContentLength >= 0 {
		total = have + resp.ContentLength
	}
	buf, last := make([]byte, 64<<10), time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			idle.Reset(downloadIdle)
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			have += int64(n)
			if have > 200<<20 {
				return errors.New("下载超过 200 MB")
			}
		}
		done := rerr == io.EOF
		if done || time.Since(last) >= 15*time.Second {
			last = time.Now()
			pct := ""
			if total > 0 {
				pct = fmt.Sprintf(" %d%%", have*100/total)
			}
			fmt.Fprintf(progress, "%s 已下载 %.1f MB%s\n", last.Format("15:04:05"), float64(have)/(1<<20), pct)
		}
		if done {
			if total > 0 && have < total {
				return fmt.Errorf("连接提前结束 (%d/%d 字节)%w", have, total, quiet(errCutShort))
			}
			return nil
		}
		if rerr != nil {
			return stalled(rerr)
		}
	}
}

// Restart replaces this process with the staged binary.
func (u *Updater) Restart() error {
	return u.execInto(stagedPath(u.DataDir))
}

// RestartSelf re-runs the binary this process started from, keeping the
// PID. A newer staged binary still takes over on the way (ExecStaged).
func (u *Updater) RestartSelf() error {
	p := startExe
	if p == "" {
		return errors.New("找不到当前程序的路径")
	}
	return u.execInto(p)
}

func (u *Updater) execInto(p string) error {
	if _, err := os.Stat(p); err != nil {
		return err
	}
	if u.Hot != nil {
		return u.Hot.Exec(p)
	}
	if u.Before != nil {
		u.Before()
	}
	return syscall.Exec(p, append([]string{p}, os.Args[1:]...), os.Environ())
}

// ExecStaged hands over to a newer hxoad installed from the panel. It returns
// when there is none, or when this process already is that binary. A source
// build keeps the version number between releases, so at the same version
// the staged binary wins while it was built after the running one.
func ExecStaged(dataDir string) {
	p := stagedPath(dataDir)
	if _, err := os.Stat(p); err != nil {
		return
	}
	self, _ := os.Executable()
	if a, err := filepath.EvalSymlinks(self); err == nil {
		if b, err := filepath.EvalSymlinks(p); err == nil && a == b {
			return
		}
	}
	v, err := binaryVersion(p)
	if err != nil {
		log.Printf("忽略面板安装的版本: %v", err)
		return
	}
	if !newerVersion(v, ServerVersion) && !(plainVersion(v) == plainVersion(ServerVersion) && builtAfter(p, self)) {
		log.Printf("面板安装的 %s 不比当前 %s 新, 删除", v, ServerVersion)
		os.Remove(p)
		return
	}
	log.Printf("切换到面板安装的 %s", v)
	if err := syscall.Exec(p, append([]string{p}, os.Args[1:]...), os.Environ()); err != nil {
		log.Printf("切换失败, 继续用当前版本: %v", err)
	}
}

// builtAfter reports whether file a was written after file b.
func builtAfter(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && sa.ModTime().After(sb.ModTime())
}

// quiet wraps err so %w keeps it for errors.Is without printing it.
func quiet(err error) error { return quietErr{err} }

type quietErr struct{ err error }

func (q quietErr) Error() string { return "" }
func (q quietErr) Unwrap() error { return q.err }
