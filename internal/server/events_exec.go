package server

import (
	"path"
	"strings"
)

// Best-effort reading of shell command lines, so `cat AGENTS.md` through
// hxoa exec counts as a read and a git commit's directory is known.

const shellScanMax = 64 << 10

// readerCmds print or search files; their path-looking arguments are reads.
var readerCmds = map[string]bool{
	"cat": true, "sed": true, "head": true, "tail": true, "less": true, "more": true, "bat": true, "batcat": true,
	"nl": true, "rg": true, "grep": true, "awk": true, "view": true, "glow": true, "tac": true, "wc": true,
}

// shellRead is one file a command line reads; Dir is the cd in effect, relative or absolute.
type shellRead struct {
	Dir  string
	Path string
}

// shellSegments splits a command line into simple commands of words,
// honouring quotes and backslashes; separators are ; & | newline ( ) and backticks.
func shellSegments(s string) [][]string {
	if len(s) > shellScanMax {
		s = s[:shellScanMax]
	}
	var segs [][]string
	var words []string
	var cur strings.Builder
	inWord, redir := false, false
	flushWord := func() {
		if inWord {
			w := cur.String()
			if redir {
				w, redir = redirMark+w, false
			}
			words = append(words, w)
			cur.Reset()
			inWord = false
		}
	}
	flushSeg := func() {
		flushWord()
		redir = false
		if len(words) > 0 {
			segs = append(segs, words)
			words = nil
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				j = len(s) - i - 1
			}
			cur.WriteString(s[i+1 : i+1+j])
			inWord, i = true, i+1+j
		case ch == '"':
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				cur.WriteByte(s[i])
			}
			inWord = true
		case ch == '\\' && i+1 < len(s):
			if s[i+1] != '\n' {
				cur.WriteByte(s[i+1])
				inWord = true
			}
			i++
		case ch == ';' || ch == '&' || ch == '|' || ch == '\n' || ch == '(' || ch == ')' || ch == '`':
			flushSeg()
		case ch == '$' && i+1 < len(s) && s[i+1] == '(':
			flushSeg()
			i++
		case ch == ' ' || ch == '\t' || ch == '\r':
			flushWord()
		case ch == '>':
			flushWord()
			redir = true
		case ch == '<':
			flushWord()
		default:
			cur.WriteByte(ch)
			inWord = true
		}
	}
	flushSeg()
	return segs
}

// command strips leading VAR=x assignments and wrappers like sudo.
func command(words []string) []string {
	for len(words) > 0 {
		w := words[0]
		if eq := strings.IndexByte(w, '='); eq > 0 && !strings.ContainsAny(w[:eq], "/-.") {
			words = words[1:]
			continue
		}
		if w == "sudo" || w == "command" || w == "exec" || w == "time" || w == "nice" {
			words = words[1:]
			continue
		}
		break
	}
	return words
}

// observed reports whether a path is worth logging as read.
func observed(p string) bool {
	base := path.Base(p)
	switch {
	case base == "AGENTS.md" || base == "SKILL.md":
		return true
	case strings.HasSuffix(p, ".agents/rules.md"):
		return true
	case strings.Contains("/"+p, "/.agents/skills/") || strings.Contains("/"+p, "/.codex/skills/"):
		return !strings.HasSuffix(p, "/")
	case strings.HasSuffix(p, ".md") && strings.Contains("/"+p, "/wiki/"):
		return true
	}
	return false
}

// shellReads lists the observed files a command line reads, with the cd in effect.
func shellReads(cmd string) []shellRead {
	var out []shellRead
	dir := ""
	for _, seg := range shellSegments(cmd) {
		w := command(seg)
		if len(w) == 0 {
			continue
		}
		name := path.Base(w[0])
		if name == "cd" || name == "pushd" {
			if len(w) > 1 {
				dir = joinDir(dir, w[1])
			}
			continue
		}
		if !readerCmds[name] {
			continue
		}
		for _, a := range w[1:] {
			if strings.HasPrefix(a, "-") || !observed(a) {
				continue
			}
			out = append(out, shellRead{Dir: dir, Path: a})
		}
	}
	return out
}

// commitDir is the directory a git commit in the command line runs in
// (cd before it, git -C), relative to the exec dir or absolute; ok is false
// when there is no commit.
func commitDir(cmd string) (string, bool) {
	dir := ""
	for _, seg := range shellSegments(cmd) {
		w := command(seg)
		if len(w) == 0 {
			continue
		}
		switch path.Base(w[0]) {
		case "cd", "pushd":
			if len(w) > 1 {
				dir = joinDir(dir, w[1])
			}
		case "git":
			at := dir
			for i := 1; i < len(w); i++ {
				switch {
				case w[i] == "-C" && i+1 < len(w):
					at = joinDir(at, w[i+1])
					i++
				case w[i] == "-c" && i+1 < len(w):
					i++
				case w[i] == "commit":
					return at, true
				case !strings.HasPrefix(w[i], "-"):
					i = len(w)
				}
			}
		}
	}
	return "", false
}

func joinDir(cur, next string) string {
	if strings.HasPrefix(next, "/") || cur == "" {
		return next
	}
	return path.Join(cur, next)
}
