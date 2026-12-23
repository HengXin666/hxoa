package server

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// What recycling reads from a worktree before it reclaims one (#97).
//
//   - last used: the newest of the connection's last request, the last reflog
//     entry (commit, checkout, merge, reset) and the newest uncommitted file.
//     The reflog's own timestamp, not the file's mtime: git gc rewrites every
//     worktree's logs/HEAD at once. Neither the directory's mtime (changes only
//     when a direct child is added or removed) nor the index's (any git status
//     may refresh it) says anyone used the tree.
//   - busy: a process whose working directory is inside the tree, or a
//     worktree nested inside it, holds it whatever the clock says.
//   - archive before removal: uncommitted work (modified, deleted, untracked)
//     becomes a commit under refs/hxoa/archive/, and ignored files that cannot
//     be regenerated (.env and the like) a tar.gz in <repo>/.hxoa/archive/. The
//     commit is checked by staging the tree again on top of it: the tree must
//     not change. Anything unreadable, or ignored files over the limit, holds.
//     Ignored files a generator rewrites (node_modules, dist, and files that
//     carry a generated header) are not someone's work and are not archived.
//
// Every git read here runs with --no-optional-locks so looking never refreshes
// the index, and so never makes a tree look used.

const archiveIgnoredMax = 50 << 20

// regenerable are ignored paths a fresh install or build brings back; they
// are left out of the archive.
var regenerable = map[string]bool{
	"node_modules": true, "dist": true, "build": true, "out": true, "target": true,
	".turbo": true, ".next": true, ".vite": true, ".svelte-kit": true, ".cache": true,
	"coverage": true, ".gradle": true, ".kotlin": true, "__pycache__": true, ".pytest_cache": true,
}

func isRegenerable(rel string) bool {
	for _, p := range strings.Split(strings.TrimSuffix(rel, "/"), "/") {
		if regenerable[p] {
			return true
		}
	}
	return strings.HasSuffix(rel, ".log") || strings.HasSuffix(rel, ".tsbuildinfo") || strings.HasSuffix(rel, ".pyc")
}

// generatedMark finds the header a generator writes into what it makes
// ("// Code generated ... DO NOT EDIT.", "@generated", "由 x 生成, 不要手改").
var generatedMark = regexp.MustCompile(`(?i)@generated|do not edit|code generated|auto-?generated|自动生成|不要手改|请勿手改|请勿修改`)

// generated reports whether an ignored path is a generator's output, so the
// generator (a postinstall, a codegen step) brings it back: a file whose
// first 512 bytes carry a generated mark, or a directory whose every file
// does. A symlink or a file without the mark is someone's and is kept.
func generated(p string) bool {
	marked := func(f string) bool {
		h, err := os.Open(f)
		if err != nil {
			return false
		}
		defer h.Close()
		b := make([]byte, 512)
		n, _ := io.ReadFull(h, b)
		return generatedMark.Match(b[:n])
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	if fi.Mode().IsRegular() {
		return marked(p)
	}
	if !fi.IsDir() {
		return false
	}
	ok := true
	filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() && !(d.Type().IsRegular() && marked(f)) {
			ok = false
			return filepath.SkipAll
		}
		return nil
	})
	return ok
}

// gitRead runs git for its stdout alone, never taking optional locks.
func gitRead(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"--no-optional-locks"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"), env...)
	var errb strings.Builder
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return string(out), nil
}

// workState is what a sweep reads from one worktree.
type workState struct {
	LastUsed time.Time
	Dirty    []string // paths with uncommitted changes, untracked included
}

func readWork(dir string) (workState, error) {
	var st workState
	gd, err := gitRead(dir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return st, err
	}
	st.LastUsed = lastReflog(filepath.Join(strings.TrimSpace(gd), "logs", "HEAD"))
	out, err := gitRead(dir, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil {
		return st, err
	}
	f := strings.Split(out, "\x00")
	for i := 0; i < len(f); i++ {
		e := f[i]
		if len(e) < 4 {
			continue
		}
		st.Dirty = append(st.Dirty, e[3:])
		if e[0] == 'R' || e[0] == 'C' {
			i++ // the rename's source follows
		}
		if fi, err := os.Lstat(filepath.Join(dir, e[3:])); err == nil && fi.ModTime().After(st.LastUsed) {
			st.LastUsed = fi.ModTime()
		}
	}
	if st.LastUsed.IsZero() { // no reflog: when the worktree was made
		if fi, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			st.LastUsed = fi.ModTime()
		}
	}
	return st, nil
}

// lastReflog is the time of the last entry in a reflog file:
// "<old> <new> <name> <email> <epoch> <tz>\t<message>".
func lastReflog(p string) time.Time {
	f, err := os.Open(p)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > 4096 {
		f.Seek(fi.Size()-4096, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	head, _, _ := strings.Cut(lines[len(lines)-1], "\t")
	fs := strings.Fields(head)
	if len(fs) < 2 {
		return time.Time{}
	}
	sec, err := strconv.ParseInt(fs[len(fs)-2], 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// busyDir reports whether a process works inside dir (Linux /proc; elsewhere
// it finds none).
func busyDir(dir string) bool {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		if c, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd")); err == nil && (c == dir || strings.HasPrefix(c, dir+"/")) {
			return true
		}
	}
	return false
}

// nestedWorktree reports whether another worktree of repo lives inside dir.
func nestedWorktree(repo, dir string) bool {
	out, err := gitRead(repo, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	for _, l := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok && strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

// keptIgnored lists ignored paths in dir that are not regenerable, and their size.
func keptIgnored(dir string) ([]string, int64, error) {
	out, err := gitRead(dir, nil, "ls-files", "-z", "-o", "-i", "--exclude-standard", "--directory")
	if err != nil {
		return nil, 0, err
	}
	var keep []string
	var size int64
	for _, p := range strings.Split(out, "\x00") {
		if p == "" || isRegenerable(p) || generated(filepath.Join(dir, p)) {
			continue
		}
		keep = append(keep, strings.TrimSuffix(p, "/"))
		filepath.WalkDir(filepath.Join(dir, p), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if fi, err := d.Info(); err == nil {
					size += fi.Size()
				}
			}
			return nil
		})
	}
	return keep, size, nil
}

// archiveRef is where a worktree's uncommitted work goes.
func archiveRef(key string, now time.Time) string {
	return "refs/hxoa/archive/" + key + "-" + now.UTC().Format("20060102-150405")
}

// archiveWork saves dir's uncommitted work and returns the ref, or "" when
// there is nothing to save. dry only checks that it could.
func archiveWork(repo, dir, key string, now time.Time, dry bool) (string, error) {
	st, err := readWork(dir)
	if err != nil {
		return "", err
	}
	keep, size, err := keptIgnored(dir)
	if err != nil {
		return "", err
	}
	if size > archiveIgnoredMax {
		return "", errors.New("被忽略的非生成文件超过 50M")
	}
	if len(st.Dirty) == 0 && len(keep) == 0 {
		return "", nil
	}
	ref := archiveRef(key, now)
	if dry {
		return ref, nil
	}
	tmp, err := os.MkdirTemp("", "hxoa-archive-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	tree := func(idx, base string) (string, error) {
		env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, idx)}
		if _, err := gitRead(dir, env, "read-tree", base); err != nil {
			return "", err
		}
		if _, err := gitRead(dir, env, "add", "-A"); err != nil {
			return "", err
		}
		t, err := gitRead(dir, env, "write-tree")
		return strings.TrimSpace(t), err
	}
	t1, err := tree("a", "HEAD")
	if err != nil {
		return "", err
	}
	who := []string{"GIT_AUTHOR_NAME=hxoa", "GIT_AUTHOR_EMAIL=hxoa@localhost", "GIT_COMMITTER_NAME=hxoa", "GIT_COMMITTER_EMAIL=hxoa@localhost"}
	c, err := gitRead(dir, who, "commit-tree", t1, "-p", "HEAD", "-m", "hxoa archive "+key+"\n\n回收前的未提交改动. 恢复: git worktree add <目录> "+ref)
	if err != nil {
		return "", err
	}
	c = strings.TrimSpace(c)
	if t2, err := tree("b", c); err != nil || t2 != t1 {
		return "", errors.New("归档校验没过: 归档时工作树在变")
	}
	if len(keep) > 0 {
		if err := tarPaths(filepath.Join(repo, ".hxoa", "archive", strings.TrimPrefix(ref, "refs/hxoa/archive/")+".tar.gz"), dir, keep); err != nil {
			return "", err
		}
	}
	if _, err := gitRead(repo, nil, "update-ref", ref, c); err != nil {
		return "", err
	}
	return ref, nil
}

func tarPaths(dst, root string, rels []string) error {
	os.MkdirAll(filepath.Dir(dst), 0o755)
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	for _, rel := range rels {
		err = filepath.WalkDir(filepath.Join(root, rel), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			link := ""
			if fi.Mode()&fs.ModeSymlink != 0 {
				link, _ = os.Readlink(p)
			}
			h, err := tar.FileInfoHeader(fi, link)
			if err != nil {
				return err
			}
			h.Name, _ = filepath.Rel(root, p)
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			if fi.Mode().IsRegular() {
				src, err := os.Open(p)
				if err != nil {
					return err
				}
				defer src.Close()
				_, err = io.Copy(tw, src)
				return err
			}
			return nil
		})
		if err != nil {
			break
		}
	}
	if e := tw.Close(); err == nil {
		err = e
	}
	if e := zw.Close(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}
