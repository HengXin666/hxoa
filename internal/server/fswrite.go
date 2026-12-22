package server

import (
	"bytes"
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

// restorer turns the content a connection sent into the bytes to write,
// given the file as it is inside the lock (see maskSet.restore); nil keeps it
type restorer func(old []byte, exists bool, n []byte) ([]byte, error)

// atomicWrite writes via a temp file + rename and keeps the old mode. expect
// is the version the caller checked ("" = file must not exist): it is checked
// again right before the rename, which shrinks the window in which an editor
// outside hxoad could slip a change in to a few microseconds.
func atomicWrite(abs string, data []byte, expect string, g writeGuard, v contentView) error {
	_, err := atomicWriteR(abs, data, expect, g, v, nil)
	return err
}

// atomicWriteR is atomicWrite with the content passed through in first; it
// returns the bytes written
func atomicWriteR(abs string, data []byte, expect string, g writeGuard, v contentView, in restorer) ([]byte, error) {
	mode := fs.FileMode(0o644)
	if st, err := os.Stat(abs); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	cur, old, exists := currentVersion(abs, v)
	if expect != "*" && ((expect == "" && exists) || (expect != "" && cur != expect)) {
		return nil, conflict(cur)
	}
	if in != nil {
		var err error
		if data, err = in(old, exists, data); err != nil {
			return nil, err
		}
	}
	if g != nil {
		if err := g(abs, old, exists, data, false); err != nil {
			return nil, err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".hxoa-*")
	if err != nil {
		return nil, err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, err
	}
	tmp.Close()
	os.Chmod(tmp.Name(), mode)
	// the file must still be what the version check, the restore and the guard saw
	if expect != "*" || in != nil || g != nil {
		cur2, old2, exists2 := currentVersion(abs, v)
		if exists2 != exists || !bytes.Equal(old2, old) {
			os.Remove(tmp.Name())
			return nil, conflict(cur2)
		}
	}
	return data, os.Rename(tmp.Name(), abs)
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
	return doWriteR(root, req, g, v, nil)
}

// doWriteR is a write whose content in maps against the file inside the lock
func doWriteR(root string, req *proto.WriteReq, g writeGuard, v contentView, in restorer) (*proto.WriteReply, error) {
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
	data, err = atomicWriteR(abs, data, expect, g, v, in)
	if err != nil {
		return nil, asAPI(err)
	}
	lines, _ := splitLines(data)
	return &proto.WriteReply{OK: true, Path: relTo(root, abs), Version: v.hash(data), Lines: len(lines), Created: !exists}, nil
}

func doPatch(root string, req *proto.PatchReq) (*proto.WriteReply, error) {
	return doPatchG(root, req, nil, nil)
}

func doPatchG(root string, req *proto.PatchReq, g writeGuard, v contentView) (*proto.WriteReply, error) {
	return doPatchM(root, req, g, v, nil)
}

// doPatchM applies the edits of a masked connection (m set): they are located
// in the alias view of the file and applied to the real bytes at the same
// offsets, each edited region restored against what it replaces (restoreSeg),
// and the result must map back to exactly the AI's edited view
func doPatchM(root string, req *proto.PatchReq, g writeGuard, v contentView, m *maskSet) (*proto.WriteReply, error) {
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
	a := b // what the edits are located in: the alias view when masked
	seg := func(r, a, n []byte) []byte { return n }
	if m != nil {
		a = m.Out(b)
		seg = m.restoreSeg
	}
	var out, view []byte
	if len(lineEdits) > 0 {
		al, _ := splitLines(a)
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
			nr := e.Lines
			if m != nil && len(e.Lines) > 0 {
				got := seg(joinLines(lines[e.Start-1:e.End], true), joinLines(al[e.Start-1:e.End], true), joinLines(e.Lines, true))
				nr = strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
			}
			lines = append(append(append([]string{}, lines[:e.Start-1]...), nr...), lines[e.End:]...)
			al = append(append(append([]string{}, al[:e.Start-1]...), e.Lines...), al[e.End:]...)
		}
		if !nl && len(b) == 0 {
			nl = true
		}
		out, view = joinLines(lines, nl), joinLines(al, nl)
	} else {
		s, sa := string(b), string(a)
		for i, e := range strEdits {
			if e.Old == "" {
				return nil, errf(proto.CodeBadRequest, "replace 的 old 不能为空")
			}
			n := strings.Count(sa, e.Old)
			if n == 0 {
				return nil, &apiErr{code: proto.CodeNoMatch, msg: "第 " + itoa(i+1) + " 个 replace 没找到 old", current: cur}
			}
			if n > 1 && !e.All {
				return nil, &apiErr{code: proto.CodeAmbiguous, msg: "第 " + itoa(i+1) + " 个 replace 的 old 出现 " + itoa(n) + " 次, 请多带几行上下文", current: cur}
			}
			var rb, ab strings.Builder
			last := 0
			for {
				at := strings.Index(sa[last:], e.Old)
				if at < 0 {
					break
				}
				at += last
				end := at + len(e.Old)
				rb.WriteString(s[last:at])
				rb.Write(seg([]byte(s[at:end]), []byte(sa[at:end]), []byte(e.New)))
				ab.WriteString(sa[last:at])
				ab.WriteString(e.New)
				last = end
				if !e.All {
					break
				}
			}
			rb.WriteString(s[last:])
			ab.WriteString(sa[last:])
			s, sa = rb.String(), ab.String()
		}
		out, view = []byte(s), []byte(sa)
	}
	if m != nil && !bytes.Equal(m.Out(out), view) {
		return nil, maskDenied(m.secretIn(view), "发来的内容里有明文本身, 或改动拼出了明文, 回传后无法一一还原")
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
