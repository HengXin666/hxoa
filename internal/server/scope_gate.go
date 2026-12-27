package server

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// scopeGate holds a connection to its token's scope (token_scope.go):
//
//   - ro refuses every op that changes the workspace or runs a command;
//   - paths refuses any path outside its prefixes, checked on the name the
//     request gives and on where it lands after symlinks; ls, grep and tar
//     of a directory above the prefixes are let through and their output
//     keeps only what lies inside them;
//   - exec is off while paths is set, since a shell is not held to a folder;
//     so is gh-attach, which acts as the owner on github.com, and so is
//     hxoa desk, which drives the whole desktop (desk.go).
//
// Through -H the request runs as the paired home token. ro and the exec
// switch come from the login as well as that token, so a read-only login
// stays read-only in its home repo. paths do not carry over: the home repo
// is another tree, so only the home token's own paths apply there.
var roRefused = map[string]bool{"write": true, "patch": true, "rm": true, "mv": true, "mkdir": true, "exec": true, "merge": true, "ws-push": true}

// scopedOps name paths of the workspace; listOps may start above a prefix.
var (
	scopedOps = map[string]bool{"read": true, "write": true, "patch": true, "rm": true, "mv": true, "mkdir": true, "ls": true, "grep": true, "tar": true}
	listOps   = map[string]bool{"ls": true, "grep": true, "tar": true}
)

func (s *Server) scopeGate(c *reqCtx, login *Token, op string, paths []string) error {
	c.ro = login.RO || c.tok.RO
	c.scope = c.tok.Paths
	c.limited = len(login.Paths) > 0 || len(c.tok.Paths) > 0
	if c.ro && roRefused[op] {
		return errf(proto.CodeDenied, "这个连接是只读的, 不能 "+op)
	}
	if op == "exec" && (len(login.Paths) > 0 || len(c.tok.Paths) > 0) {
		return errf(proto.CodeDenied, "这个连接只开放了部分目录, 不能执行命令")
	}

	if len(c.scope) == 0 || !scopedOps[op] {
		return nil
	}
	if len(paths) == 0 {
		paths = []string{""}
	}
	for _, p := range paths {
		if err := scopeCheck(c.root, c.scope, p, listOps[op]); err != nil {
			return err
		}
	}
	return nil
}

// scopeCheck holds one path to the scope, by the name given and by where it
// lands after symlinks; list also lets through a directory above a prefix.
func scopeCheck(root string, scope []string, p string, list bool) error {
	ok := func(rel string) bool {
		return inScope(scope, rel) || (list && aboveScope(scope, rel))
	}
	if !ok(cleanRel(p)) {
		return errf(proto.CodeDenied, "这个连接只开放了 "+strings.Join(scope, ", ")+", 不能碰 "+shownRel(p))
	}
	if abs, err := resolve(root, p, false); err == nil && !ok(cleanRel(relTo(root, abs))) {
		return errf(proto.CodeDenied, "这个连接只开放了 "+strings.Join(scope, ", ")+", "+shownRel(p)+" 经符号链接指到了外面")
	}
	return nil
}

func shownRel(p string) string {
	if p = cleanRel(p); p == "" {
		return "根目录"
	}
	return p
}

// inScope: rel is one of the prefixes or inside one.
func inScope(scope []string, rel string) bool {
	for _, p := range scope {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

// aboveScope: rel is a directory some prefix lies under (the root included).
func aboveScope(scope []string, rel string) bool {
	for _, p := range scope {
		if rel == "" || strings.HasPrefix(p, rel+"/") {
			return true
		}
	}
	return false
}

// visible says whether an entry may be shown: inside the scope, or a
// directory on the way down to it.
func visible(scope []string, rel string, dir bool) bool {
	return inScope(scope, rel) || (dir && aboveScope(scope, rel))
}

func filterLs(scope []string, out *proto.LsReply) {
	if len(scope) == 0 || out == nil {
		return
	}
	keep := out.Entries[:0]
	for _, e := range out.Entries {
		if visible(scope, cleanRel(e.Path), e.Dir) {
			keep = append(keep, e)
		}
	}
	out.Entries = keep
}

// scopedGrep runs a grep that starts above the scope once per prefix under
// its directory, so files outside are never searched.
func scopedGrep(root string, scope []string, req *proto.GrepReq, view grepView, also ...string) (*proto.TextReply, error) {
	rel := cleanRel(req.Path)
	if len(scope) == 0 || inScope(scope, rel) {
		return doGrep(root, req, view, also...)
	}
	max := req.Max
	if max <= 0 {
		max = 200
	}
	out := &proto.TextReply{OK: true}
	var lines []string
	for _, p := range scope {
		if rel != "" && !strings.HasPrefix(p, rel+"/") {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			continue
		}
		sub := *req
		sub.Path = p
		sub.Max = max - len(lines)
		r, err := doGrep(root, &sub, view, also...)
		if err != nil {
			continue
		}
		if t := strings.TrimRight(r.Text, "\n"); t != "" {
			lines = append(lines, strings.Split(t, "\n")...)
		}
		if r.Truncated || len(lines) >= max {
			out.Truncated = true
			break
		}
	}
	if len(lines) > 0 {
		out.Text = strings.Join(lines, "\n") + "\n"
	}
	return out, nil
}

// tarKeep is writeTar's filter for a scoped connection; nil keeps everything.
func tarKeep(scope []string) func(rel string, dir bool) bool {
	if len(scope) == 0 {
		return nil
	}
	return func(rel string, dir bool) bool { return visible(scope, rel, dir) }
}
