package server

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

// apiErr carries a protocol error code up to the HTTP layer.
type apiErr struct {
	code    string
	msg     string
	current string
	mask    bool // produced by masking; a strict connection gets strictErr instead (strict.go)
}

func (e *apiErr) Error() string { return e.msg }

func errf(code, msg string) error { return &apiErr{code: code, msg: msg} }

// fileLocks serialise check-then-write per absolute path, so two API callers
// can never both pass the same version check.
var fileLocks sync.Map

func lockPath(p string) func() {
	v, _ := fileLocks.LoadOrStore(p, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

// resolve maps a workspace-relative path to an absolute one and refuses
// anything that escapes root, including through symlinks.
func resolve(root, rel string, write bool) (string, error) {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "/")
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", errf(proto.CodeDenied, "路径里不能有 ..: "+rel)
		}
	}
	clean := filepath.Clean("/" + rel)
	abs := filepath.Join(root, clean)
	// Follow symlinks on the longest existing prefix.
	probe := abs
	var tail []string
	for {
		if _, err := os.Lstat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		tail = append([]string{filepath.Base(probe)}, tail...)
		probe = parent
	}
	real, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return "", errf(proto.CodeDenied, "无法解析路径: "+rel)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errf(proto.CodeNotFound, "工作区目录不存在: "+root)
	}
	full := filepath.Join(append([]string{real}, tail...)...)
	if full != realRoot && !strings.HasPrefix(full, realRoot+string(os.PathSeparator)) {
		return "", errf(proto.CodeDenied, "路径越出工作区: "+rel)
	}
	if write {
		r, _ := filepath.Rel(realRoot, full)
		first := strings.Split(filepath.ToSlash(r), "/")[0]
		if first == ".git" || first == ".hxoa" {
			return "", errf(proto.CodeDenied, "不允许直接写 "+first+"/, 请用 exec 调 git")
		}
	}
	return full, nil
}

func relTo(root, abs string) string {
	realRoot, _ := filepath.EvalSymlinks(root)
	r, err := filepath.Rel(realRoot, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(r)
}

var skipDirs = map[string]bool{".git": true, ".hxoa": true, "node_modules": true}

func doLs(root, rel string, depth, max int) (*proto.LsReply, error) {
	abs, err := resolve(root, rel, false)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, errf(proto.CodeNotFound, "不存在: "+rel)
	}
	if !st.IsDir() {
		return &proto.LsReply{OK: true, Entries: []proto.Entry{{Path: relTo(root, abs), Bytes: st.Size()}}}, nil
	}
	if depth < 1 {
		depth = 1
	}
	if max < 1 {
		max = 2000
	}
	out := &proto.LsReply{OK: true}
	base := strings.Count(abs, string(os.PathSeparator))
	_ = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == abs {
			return nil
		}
		lvl := strings.Count(p, string(os.PathSeparator)) - base
		if d.IsDir() && skipDirs[d.Name()] {
			out.Entries = append(out.Entries, proto.Entry{Path: relTo(root, p), Dir: true})
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() == ".git" { // a worktree's .git pointer file
			return nil
		}
		if len(out.Entries) >= max {
			out.Truncated = true
			return filepath.SkipAll
		}
		e := proto.Entry{Path: relTo(root, p), Dir: d.IsDir()}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				e.Bytes = info.Size()
			}
		}
		out.Entries = append(out.Entries, e)
		if d.IsDir() && lvl >= depth {
			return filepath.SkipDir
		}
		return nil
	})
	sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Path < out.Entries[j].Path })
	return out, nil
}

// splitLines splits text into lines without the trailing newline, and reports
// whether the file ended with one so writes can preserve it.
func splitLines(b []byte) ([]string, bool) {
	s := string(b)
	if s == "" {
		return nil, false
	}
	nl := strings.HasSuffix(s, "\n")
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n"), nl
}

func joinLines(lines []string, nl bool) []byte {
	if len(lines) == 0 {
		return nil
	}
	s := strings.Join(lines, "\n")
	if nl {
		s += "\n"
	}
	return []byte(s)
}

const maxWholeRead = 512 << 10

func doRead(root, rel string, start, end int) (*proto.ReadReply, error) {
	return doReadV(root, rel, start, end, nil)
}

// doReadV reads with versions in view v; content stays real (the reply layer maps it)
func doReadV(root, rel string, start, end int, v contentView) (*proto.ReadReply, error) {
	abs, err := resolve(root, rel, false)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errf(proto.CodeNotFound, "文件不存在: "+rel)
		}
		return nil, errf(proto.CodeBadRequest, err.Error())
	}
	r := &proto.ReadReply{OK: true, Path: relTo(root, abs), Version: v.hash(b)}
	if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 || !utf8.Valid(b) {
		r.Binary = true
		r.Lines = 0
		return r, nil
	}
	lines, _ := splitLines(b)
	r.Lines = len(lines)
	if start <= 0 && end <= 0 {
		if len(b) > maxWholeRead {
			return nil, errf(proto.CodeTooLarge, "文件太大, 请按行读取 (共 "+itoa(len(lines))+" 行)")
		}
		r.Content = string(b)
		return r, nil
	}
	if start < 1 {
		start = 1
	}
	if end <= 0 || end > len(lines) {
		end = len(lines)
	}
	if start > len(lines) {
		r.Start, r.End = start, start-1
		r.RangeVersion = proto.RangeHash(nil)
		return r, nil
	}
	span := lines[start-1 : end]
	r.Start, r.End = start, end
	r.RangeVersion = proto.RangeHash(v.lines(b)[start-1 : end])
	r.Content = strings.Join(span, "\n") + "\n"
	return r, nil
}

// doMkdir creates a directory inside the workspace; created is false when it
// already existed. A file in the way is an exists error.
func doMkdir(root string, req *proto.MkdirReq) (created bool, err error) {
	if strings.Trim(filepath.ToSlash(req.Path), "/") == "" {
		return false, errf(proto.CodeBadRequest, "path 必填")
	}
	abs, err := resolve(root, req.Path, true)
	if err != nil {
		return false, err
	}
	if st, e := os.Stat(abs); e == nil {
		if st.IsDir() {
			return false, nil
		}
		return false, errf(proto.CodeExists, "已有同名文件: "+req.Path)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return false, errf(proto.CodeBadRequest, err.Error())
	}
	return true, nil
}

func doMv(root string, req *proto.MvReq) error { return doMvV(root, req, nil) }

func doMvV(root string, req *proto.MvReq, v contentView) error {
	from, err := resolve(root, req.From, true)
	if err != nil {
		return err
	}
	to, err := resolve(root, req.To, true)
	if err != nil {
		return err
	}
	defer lockPath(from)()
	st, err := os.Stat(from)
	if err != nil {
		return errf(proto.CodeNotFound, "不存在: "+req.From)
	}
	if !st.IsDir() && req.IfMatch != "*" {
		cur, _, _ := currentVersion(from, v)
		if cur != req.IfMatch {
			return conflict(cur)
		}
	}
	if _, err := os.Stat(to); err == nil {
		return errf(proto.CodeExists, "目标已存在: "+req.To)
	}
	os.MkdirAll(filepath.Dir(to), 0o755)
	return os.Rename(from, to)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

func asAPI(err error) error {
	if _, ok := err.(*apiErr); ok {
		return err
	}
	return errf(proto.CodeBadRequest, err.Error())
}
