package server

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

// grepView turns one result line ("path:line:text", as on disk) into what
// the caller shows; keep false drops it. nil shows every line as it is
type grepView func(line string) (shown string, keep bool)

// grepCols is where a shown line is cut, after the view ran on the whole line,
// so a cut never splits text the view would have changed (a secret)
const grepCols = 300

const grepCutMark = " [... omitted end of long line]"

// doGrep searches for req.Pattern and every pattern in also (any one matches).
// Lines come back whole from the search; each goes through view and is then
// cut to grepCols bytes of text
func doGrep(root string, req *proto.GrepReq, view grepView, also ...string) (*proto.TextReply, error) {
	if req.Pattern == "" {
		return nil, errf(proto.CodeBadRequest, "pattern 为空")
	}
	dir := "."
	if req.Path != "" {
		abs, err := resolve(root, req.Path, false)
		if err != nil {
			return nil, err
		}
		dir = relTo(root, abs) // relative, so every result line stays short
	}
	max := req.Max
	if max <= 0 {
		max = 200
	}
	var args []string
	bin := "rg"
	if _, err := exec.LookPath("rg"); err == nil {
		args = []string{"-n", "--no-heading", "--color=never", "-g", "!.hxoa"}
		if req.Fixed {
			args = append(args, "-F")
		}
		if req.Icase {
			args = append(args, "-i")
		}
		if req.Glob != "" {
			args = append(args, "-g", req.Glob)
		}
		args = append(grepPats(args, req.Pattern, also), dir)
	} else {
		bin = "grep"
		args = []string{"-rnI", "--exclude-dir=.git", "--exclude-dir=node_modules", "--exclude-dir=.hxoa"}
		if req.Fixed {
			args = append(args, "-F")
		} else {
			args = append(args, "-E")
		}
		if req.Icase {
			args = append(args, "-i")
		}
		if req.Glob != "" {
			args = append(args, "--include="+req.Glob)
		}
		args = append(grepPats(args, req.Pattern, also), dir)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = root
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return &proto.TextReply{OK: true}, nil
	}
	r := &proto.TextReply{OK: true}
	var lines []string
	rd := bufio.NewReader(pipe)
	for {
		l, err := rd.ReadString('\n')
		if l = strings.TrimSuffix(l, "\n"); l != "" {
			if shown, keep := viewLine(view, strings.TrimPrefix(l, "./")); keep {
				if len(lines) == max {
					r.Truncated = true
					cancel()
					break
				}
				lines = append(lines, cutGrepLine(shown))
			}
		}
		if err != nil {
			break
		}
	}
	io.Copy(io.Discard, pipe)
	cmd.Wait()
	if len(lines) > 0 {
		r.Text = strings.Join(lines, "\n") + "\n"
	}
	return r, nil
}

func viewLine(view grepView, l string) (string, bool) {
	if view == nil {
		return l, true
	}
	return view(l)
}

// cutGrepLine cuts the text after "path:line:" to grepCols bytes, on a rune boundary
func cutGrepLine(l string) string {
	head := 0
	if loc := grepHead.FindStringIndex(l); loc != nil {
		head = loc[1]
	}
	if len(l)-head <= grepCols {
		return l
	}
	n := head + grepCols
	for n > head && !utf8.RuneStart(l[n]) {
		n--
	}
	return l[:n] + grepCutMark
}

func grepPats(args []string, pat string, also []string) []string {
	args = append(args, "-e", pat)
	for _, p := range also {
		args = append(args, "-e", p)
	}
	return args
}

// writeTar streams a gzip tarball of a subtree, skipping heavy dirs. keep,
// when set, sees each path relative to root and drops what it refuses.
func writeTar(root, rel string, w io.Writer, skipHeavy bool, keep func(rel string, dir bool) bool) error {
	return writeTarF(root, rel, w, skipHeavy, keep, nil)
}

// tarFilter rewrites a name, and a regular file's content when data is not
// nil, on the way into the tar; skip leaves the entry out
type tarFilter func(name string, data []byte) (string, []byte, bool)

func writeTarF(root, rel string, w io.Writer, skipHeavy bool, keep func(rel string, dir bool) bool, f tarFilter) error {
	abs, err := resolve(root, rel, false)
	if err != nil {
		return err
	}
	realRoot, _ := filepath.EvalSymlinks(root)
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	base := filepath.Dir(abs)
	if abs == root {
		base = abs
	}
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && p != abs && (d.Name() == ".hxoa" || (skipHeavy && skipDirs[d.Name()])) {
			return filepath.SkipDir
		}
		if keep != nil {
			if r, err := filepath.Rel(realRoot, p); err == nil && !keep(cleanRel(r), d.IsDir()) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			link, _ = os.Readlink(p)
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return nil
		}
		name, _ := filepath.Rel(base, p)
		if name == "." {
			return nil
		}
		hdr.Name = filepath.ToSlash(name)
		if f != nil {
			return tarFiltered(tw, hdr, p, info, f)
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(p)
			if err != nil {
				return nil
			}
			io.Copy(tw, f)
			f.Close()
		}
		return nil
	})
	tw.Close()
	gz.Close()
	return err
}

// tarFiltered writes one entry through f; a regular file is read whole so its
// content can be rewritten before its header goes out
func tarFiltered(tw *tar.Writer, hdr *tar.Header, p string, info fs.FileInfo, f tarFilter) error {
	var data []byte
	if info.Mode().IsRegular() {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		data = b
	}
	name, data, skip := f(hdr.Name, data)
	if skip {
		return nil
	}
	hdr.Name = name
	if hdr.Linkname != "" {
		hdr.Linkname, _, _ = f(hdr.Linkname, nil)
	}
	if data != nil {
		hdr.Size = int64(len(data))
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}
