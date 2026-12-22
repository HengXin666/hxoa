package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// writeGuard sees a file's current and new content inside its lock, right
// before the change lands, and refuses it with an error; remove is set for rm
type writeGuard func(abs string, old []byte, exists bool, data []byte, remove bool) error

// contentView is the content as the connection sees it: versions (version,
// range_version, current_version, if_match, range_match) are hashes over the
// viewed bytes, so a masked connection only ever sees and checks hashes of the
// aliased content. nil is the real content. Every check happens on bytes read
// inside the file lock, the same read the write guard and the rename use.
type contentView func([]byte) []byte

func (v contentView) of(b []byte) []byte {
	if v == nil {
		return b
	}
	return v(b)
}

// hash is the version of real content b as the connection sees it
func (v contentView) hash(b []byte) string { return proto.Hash(v.of(b)) }

// lines are b's lines as the connection sees them; a view never changes line
// breaks or byte lengths, so line numbers agree with the real content
func (v contentView) lines(b []byte) []string {
	l, _ := splitLines(v.of(b))
	return l
}

func conflict(cur string) error {
	return &apiErr{code: proto.CodeConflict, msg: "文件在你读取之后被改过, 请重新读取再改", current: cur}
}

// atomicWrite writes via a temp file + rename and keeps the old mode. expect
// is the version the caller checked ("" = file must not exist): it is checked
// again right before the rename, which shrinks the window in which an editor
// outside hxoad could slip a change in to a few microseconds.
func atomicWrite(abs string, data []byte, expect string, g writeGuard, v contentView) error {
	mode := fs.FileMode(0o644)
	if st, err := os.Stat(abs); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".hxoa-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	os.Chmod(tmp.Name(), mode)
	cur, old, exists := currentVersion(abs, v)
	if expect != "*" && ((expect == "" && exists) || (expect != "" && cur != expect)) {
		os.Remove(tmp.Name())
		return conflict(cur)
	}
	if g != nil {
		if err := g(abs, old, exists, data, false); err != nil {
			os.Remove(tmp.Name())
			return err
		}
	}
	return os.Rename(tmp.Name(), abs)
}

// currentVersion is the file's version in view v, with its real bytes
func currentVersion(abs string, v contentView) (string, []byte, bool) {
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", nil, false
	}
	return v.hash(b), b, true
}

func doWrite(root string, req *proto.WriteReq) (*proto.WriteReply, error) {
	return doWriteG(root, req, nil, nil)
}

func doWriteG(root string, req *proto.WriteReq, g writeGuard, v contentView) (*proto.WriteReply, error) {
	abs, err := resolve(root, req.Path, true)
	if err != nil {
		return nil, err
	}
	defer lockPath(abs)()
	cur, _, exists := currentVersion(abs, v)
	switch {
	case req.IfMatch == "*":
	case req.IfMatch == "new" || req.IfMatch == "":
		if exists {
			return nil, &apiErr{code: proto.CodeExists, msg: "文件已存在; 改已有文件需要带上读取时的 version", current: cur}
		}
	default:
		if !exists {
			return nil, errf(proto.CodeNotFound, "文件已不存在: "+req.Path)
		}
		if cur != req.IfMatch {
			return nil, conflict(cur)
		}
	}
	data := []byte(req.Content)
	expect := cur
	if req.IfMatch == "*" {
		expect = "*"
	}
	if err := atomicWrite(abs, data, expect, g, v); err != nil {
		return nil, asAPI(err)
	}
	lines, _ := splitLines(data)
	return &proto.WriteReply{OK: true, Path: relTo(root, abs), Version: v.hash(data), Lines: len(lines), Created: !exists}, nil
}

func doPatch(root string, req *proto.PatchReq) (*proto.WriteReply, error) {
	return doPatchG(root, req, nil, nil)
}

func doPatchG(root string, req *proto.PatchReq, g writeGuard, v contentView) (*proto.WriteReply, error) {
	if len(req.Edits) == 0 {
		return nil, errf(proto.CodeBadRequest, "没有 edits")
	}
	if (req.IfMatch == "") == (req.RangeMatch == "") {
		return nil, errf(proto.CodeBadRequest, "需要且只能给一个: if_match 或 range_match")
	}
	abs, err := resolve(root, req.Path, true)
	if err != nil {
		return nil, err
	}
	defer lockPath(abs)()
	cur, b, exists := currentVersion(abs, v)
	if !exists {
		return nil, errf(proto.CodeNotFound, "文件不存在: "+req.Path)
	}
	lines, nl := splitLines(b)
	if req.IfMatch != "" && req.IfMatch != cur {
		return nil, conflict(cur)
	}
	if req.RangeMatch != "" {
		e := req.Edits
		if len(e) != 1 || e[0].Op != "lines" {
			return nil, errf(proto.CodeBadRequest, "range_match 只能配一个 lines 编辑")
		}
		if e[0].Start < 1 || e[0].End > len(lines) || e[0].End < e[0].Start-1 {
			return nil, conflict(cur)
		}
		if proto.RangeHash(v.lines(b)[e[0].Start-1:e[0].End]) != req.RangeMatch {
			return nil, conflict(cur)
		}
	}
	var lineEdits, strEdits []proto.Edit
	for _, e := range req.Edits {
		switch e.Op {
		case "lines":
			lineEdits = append(lineEdits, e)
		case "replace":
			strEdits = append(strEdits, e)
		default:
			return nil, errf(proto.CodeBadRequest, "未知 op: "+e.Op)
		}
	}
	if len(lineEdits) > 0 && len(strEdits) > 0 {
		return nil, errf(proto.CodeBadRequest, "一次 patch 里不要混用 lines 和 replace")
	}
	var out []byte
	if len(lineEdits) > 0 {
		sort.Slice(lineEdits, func(i, j int) bool { return lineEdits[i].Start > lineEdits[j].Start })
		prevStart := len(lines) + 1
		for _, e := range lineEdits {
			if e.Start < 1 || e.Start > len(lines)+1 || e.End < e.Start-1 || e.End > len(lines) {
				return nil, errf(proto.CodeBadRequest, "行号越界 "+itoa(e.Start)+"-"+itoa(e.End)+" (共 "+itoa(len(lines))+" 行)")
			}
			if e.End >= prevStart {
				return nil, errf(proto.CodeBadRequest, "lines 编辑范围重叠")
			}
			prevStart = e.Start
			nlines := append([]string{}, lines[:e.Start-1]...)
			nlines = append(nlines, e.Lines...)
			lines = append(nlines, lines[e.End:]...)
		}
		if !nl && len(b) == 0 {
			nl = true
		}
		out = joinLines(lines, nl)
	} else {
		s := string(b)
		for i, e := range strEdits {
			if e.Old == "" {
				return nil, errf(proto.CodeBadRequest, "replace 的 old 不能为空")
			}
			n := strings.Count(s, e.Old)
			if n == 0 {
				return nil, &apiErr{code: proto.CodeNoMatch, msg: "第 " + itoa(i+1) + " 个 replace 没找到 old", current: cur}
			}
			if n > 1 && !e.All {
				return nil, &apiErr{code: proto.CodeAmbiguous, msg: "第 " + itoa(i+1) + " 个 replace 的 old 出现 " + itoa(n) + " 次, 请多带几行上下文", current: cur}
			}
			if e.All {
				s = strings.ReplaceAll(s, e.Old, e.New)
			} else {
				s = strings.Replace(s, e.Old, e.New, 1)
			}
		}
		out = []byte(s)
	}
	if err := atomicWrite(abs, out, cur, g, v); err != nil {
		return nil, asAPI(err)
	}
	nlines, _ := splitLines(out)
	return &proto.WriteReply{OK: true, Path: relTo(root, abs), Version: v.hash(out), Lines: len(nlines)}, nil
}

func doRm(root string, req *proto.RmReq) error { return doRmG(root, req, nil, nil) }

func doRmG(root string, req *proto.RmReq, g writeGuard, v contentView) error {
	abs, err := resolve(root, req.Path, true)
	if err != nil {
		return err
	}
	defer lockPath(abs)()
	st, err := os.Stat(abs)
	if err != nil {
		return errf(proto.CodeNotFound, "不存在: "+req.Path)
	}
	if st.IsDir() {
		ents, _ := os.ReadDir(abs)
		if len(ents) > 0 {
			return errf(proto.CodeBadRequest, "目录不为空; 删目录请用 exec")
		}
		return os.Remove(abs)
	}
	cur, old, _ := currentVersion(abs, v)
	if req.IfMatch != "*" && req.IfMatch != cur {
		return conflict(cur)
	}
	if g != nil {
		if err := g(abs, old, true, nil, true); err != nil {
			return err
		}
	}
	return os.Remove(abs)
}
