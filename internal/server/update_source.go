package server

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// Updating from a source checkout. When hxoad runs from a build of a git
// checkout of this repo (bin/hxoad in the repo, a copy in ~/.local/bin, ...),
// the panel updates by pulling that checkout, building the panel and hxoad,
// and staging the result like a downloaded release. The checkout is found
// in this order: HXOA_SOURCE_DIR, the panel setting, the dir baked in by a
// panel build (BuildSource), the repo around the running binary.

// BuildSource is the checkout this binary was built from, set by the panel's
// source build: -ldflags "-X github.com/HengXin666/hxoa/internal/server.BuildSource=<dir>".
var BuildSource string

const moduleLine = "module github.com/HengXin666/hxoa"

// BuildInfo is what the Go toolchain recorded about this binary.
type BuildInfo struct {
	Revision string `json:"revision,omitempty"` // git commit
	Time     string `json:"time,omitempty"`     // commit time
	Modified bool   `json:"modified,omitempty"` // built from a dirty tree
	Go       string `json:"go,omitempty"`
}

func readBuildInfo() BuildInfo {
	var b BuildInfo
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return b
	}
	b.Go = bi.GoVersion
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			b.Revision = s.Value
		case "vcs.time":
			b.Time = s.Value
		case "vcs.modified":
			b.Modified = s.Value == "true"
		}
	}
	return b
}

// SourceCommit is one upstream commit not in the checkout yet.
type SourceCommit struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
}

// SourceInfo is the state of the source checkout.
type SourceInfo struct {
	Dir             string         `json:"dir"`
	From            string         `json:"from"` // env | setting | build | exe
	Branch          string         `json:"branch,omitempty"`
	Upstream        string         `json:"upstream,omitempty"`
	Head            string         `json:"head,omitempty"`
	HeadVersion     string         `json:"head_version,omitempty"`
	UpstreamVersion string         `json:"upstream_version,omitempty"`
	Ahead           int            `json:"ahead"`
	Behind          int            `json:"behind"`
	Commits         []SourceCommit `json:"commits,omitempty"`
	Dirty           []string       `json:"dirty,omitempty"`
	Built           bool           `json:"built"` // the running binary is a build of HEAD
	FetchedAt       time.Time      `json:"fetched_at,omitempty"`
	FetchError      string         `json:"fetch_error,omitempty"`
	Ready           bool           `json:"ready"`            // the update button may run
	Reason          string         `json:"reason,omitempty"` // why not, or what it would do
	Error           string         `json:"error,omitempty"`
}

// checkSourceDir accepts a git checkout of this repo.
func checkSourceDir(dir string) (string, error) {
	abs, err := filepath.Abs(expandHome(dir))
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(abs, "go.mod"))
	if err != nil || !strings.Contains(string(raw), moduleLine) {
		return "", errors.New(abs + " 不是 hxoa 的源码目录 (没有 " + moduleLine + " 的 go.mod)")
	}
	if _, err := os.Stat(filepath.Join(abs, "web", "ui", "package.json")); err != nil {
		return "", errors.New(abs + " 里没有 web/ui")
	}
	if !isGitRepo(abs) {
		return "", errors.New(abs + " 不是 git 仓库根目录")
	}
	return abs, nil
}

// sourceDir finds the checkout to update from, and where that came from.
func (u *Updater) sourceDir() (string, string) {
	if d := os.Getenv("HXOA_SOURCE_DIR"); d != "" {
		if abs, err := checkSourceDir(d); err == nil {
			return abs, "env"
		}
	}
	if u.Store != nil {
		if d := u.Store.UpdateConfig().SourceDir; d != "" {
			if abs, err := checkSourceDir(d); err == nil {
				return abs, "setting"
			}
		}
	}
	if BuildSource != "" {
		if abs, err := checkSourceDir(BuildSource); err == nil {
			return abs, "build"
		}
	}
	if startExe != "" {
		exe, _ := filepath.EvalSymlinks(startExe)
		if exe == "" {
			exe = startExe
		}
		for _, d := range []string{filepath.Dir(exe), filepath.Dir(filepath.Dir(exe))} {
			if abs, err := checkSourceDir(d); err == nil {
				return abs, "exe"
			}
		}
	}
	return "", ""
}

// candidates lists workspaces that are hxoa checkouts.
func (u *Updater) candidates() []string {
	if u.Store == nil {
		return nil
	}
	ws, _ := u.Store.Snapshot()
	var out []string
	for _, w := range ws {
		if abs, err := checkSourceDir(w.Path); err == nil {
			out = append(out, abs)
		}
	}
	return out
}

var versionRe = regexp.MustCompile(`ServerVersion\s*=\s*"([^"]+)"`)

// versionAt reads ServerVersion from the repo at a commit.
func versionAt(dir, rev string) string {
	out, err := git(dir, "show", rev+":internal/server/agent.go")
	if err != nil {
		return ""
	}
	if m := versionRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// upstreamOf is the branch's upstream, or origin/<branch> when none is set.
func upstreamOf(dir, branch string) string {
	if u, err := git(dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil && u != "" {
		return u
	}
	if _, err := git(dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
		return "origin/" + branch
	}
	return ""
}

func (u *Updater) fetch(ctx context.Context, dir, upstream string) (time.Time, error) {
	u.fetchMu.Lock()
	defer u.fetchMu.Unlock()
	if u.fetched == nil {
		u.fetched = map[string]time.Time{}
	}
	if t := u.fetched[dir]; time.Since(t) < 20*time.Second {
		return t, nil
	}
	remote := "origin"
	if i := strings.Index(upstream, "/"); i > 0 {
		remote = upstream[:i]
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "fetch", "--quiet", remote)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return u.fetched[dir], errors.New("git fetch 失败: " + msg)
	}
	u.fetched[dir] = time.Now()
	return u.fetched[dir], nil
}

// sourceStatus reads the checkout: branch, how far behind its upstream,
// local changes, and whether the update button may run.
func (u *Updater) sourceStatus(ctx context.Context, dir, from string, fetch bool) SourceInfo {
	si := SourceInfo{Dir: dir, From: from}
	branch, err := git(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		si.Error = "读不到分支: " + err.Error()
		return si
	}
	si.Branch = branch
	head, _ := git(dir, "rev-parse", "HEAD")
	si.Head = head
	si.HeadVersion = versionAt(dir, "HEAD")
	if b := readBuildInfo(); b.Revision != "" && b.Revision == head && !b.Modified {
		si.Built = true
	}
	if st, err := git(dir, "status", "--porcelain", "--untracked-files=normal"); err == nil && st != "" {
		for _, l := range strings.Split(st, "\n") {
			if len(si.Dirty) == 20 {
				si.Dirty = append(si.Dirty, "…")
				break
			}
			si.Dirty = append(si.Dirty, strings.TrimSpace(l))
		}
	}
	if branch == "HEAD" {
		si.Error = "源码目录不在任何分支上 (detached HEAD)"
		si.Reason = si.Error
		return si
	}
	si.Upstream = upstreamOf(dir, branch)
	if si.Upstream == "" {
		si.Reason = "分支 " + branch + " 没有对应的远端分支, 只能重新构建"
	} else {
		if fetch {
			t, err := u.fetch(ctx, dir, si.Upstream)
			si.FetchedAt = t
			if err != nil {
				si.FetchError = err.Error()
			}
		}
		if out, err := git(dir, "rev-list", "--left-right", "--count", "HEAD..."+si.Upstream); err == nil {
			if f := strings.Fields(out); len(f) == 2 {
				si.Ahead, _ = strconv.Atoi(f[0])
				si.Behind, _ = strconv.Atoi(f[1])
			}
		}
		if si.Behind > 0 {
			if out, err := git(dir, "log", "--format=%h%x09%s", "-n", "30", "HEAD.."+si.Upstream); err == nil && out != "" {
				for _, l := range strings.Split(out, "\n") {
					h, subj, _ := strings.Cut(l, "\t")
					si.Commits = append(si.Commits, SourceCommit{Hash: h, Subject: subj})
				}
			}
		}
		si.UpstreamVersion = versionAt(dir, si.Upstream)
	}
	switch {
	case len(si.Dirty) > 0:
		si.Reason = "源码目录有未提交的改动, 先提交或处理掉再更新"
	case si.Ahead > 0 && si.Behind > 0:
		si.Reason = "本地分支和 " + si.Upstream + " 分叉了 (领先 " + strconv.Itoa(si.Ahead) + ", 落后 " + strconv.Itoa(si.Behind) + "), 需要你手动合并"
	case si.Behind > 0:
		si.Ready = true
		si.Reason = "拉取 " + strconv.Itoa(si.Behind) + " 个提交, 构建并重启"
	default:
		si.Ready = true
		if si.Reason == "" {
			si.Reason = "已是最新, 可以按当前源码重新构建并重启"
		}
	}
	return si
}
