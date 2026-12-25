package server

import (
	"errors"
	"path/filepath"
	"strings"
)

// The exec allow-list of a strict connection. A command is accepted only when
// every segment of every pipeline and list is git, gh or a harmless builtin,
// written so the shell does nothing but split words: no expansion, no command
// or process substitution, no redirection except to /dev/null or a plain
// relative path inside the workspace, and no git / gh argument that reads
// or writes a file outside it, runs a program, or emits content in an
// encoding masking cannot see. When unsure it refuses; the caller answers
// with the exec-disabled wording, so a refusal looks like configuration.

// strictWord is one shell word after quote removal; lit is set when a part of
// it was quoted, so it cannot be a glob, tilde or operator.
type strictWord struct {
	s      string
	quoted bool
}

// strictSeg is one simple command: its words and its redirections.
type strictSeg struct {
	words  []strictWord
	redirs []string // the operator and its target, joined: ">/dev/null", "2>&1", "<in.txt"
}

var errStrictCmd = errors.New("命令不在严格模式的允许范围内")

// strictLex splits cmd into simple commands joined by && || ; | or
// newlines. Anything else the shell would act on is refused.
func strictLex(cmd string) ([]strictSeg, error) {
	var segs []strictSeg
	var cur strictSeg
	var word strings.Builder
	inWord, quoted := false, false
	flushWord := func() {
		if inWord {
			cur.words = append(cur.words, strictWord{word.String(), quoted})
		}
		word.Reset()
		inWord, quoted = false, false
	}
	lastSep := "" // the separator before the current segment
	endSeg := func(sep string) error {
		flushWord()
		if len(cur.words) == 0 {
			if len(cur.redirs) == 0 && (sep == "\n" || sep == ";") && (lastSep == "" || lastSep == "\n" || lastSep == ";") {
				if sep == ";" && len(segs) == 0 {
					return errStrictCmd // "; git status"
				}
				lastSep = sep
				return nil // blank line, or a ; right after a newline or another ;
			}
			return errStrictCmd // "a && && b", a leading |, "a | ;"
		}
		segs = append(segs, cur)
		cur = strictSeg{}
		lastSep = sep
		return nil
	}
	b := []byte(cmd)
	for i := 0; i < len(b); i++ {
		ch := b[i]
		switch {
		case ch == '\'':
			j := strings.IndexByte(cmd[i+1:], '\'')
			if j < 0 {
				return nil, errStrictCmd
			}
			word.WriteString(cmd[i+1 : i+1+j])
			inWord, quoted = true, true
			i += j + 1
		case ch == '"':
			i++
			for ; i < len(b) && b[i] != '"'; i++ {
				switch b[i] {
				case '$', '`', '!':
					return nil, errStrictCmd
				case '\\':
					if i+1 < len(b) && strings.IndexByte("\"\\$`", b[i+1]) >= 0 {
						i++
					}
				}
				word.WriteByte(b[i])
			}
			if i >= len(b) {
				return nil, errStrictCmd
			}
			inWord, quoted = true, true
		case ch == '\\':
			if i+1 >= len(b) || b[i+1] == '\n' {
				return nil, errStrictCmd
			}
			i++
			word.WriteByte(b[i])
			inWord, quoted = true, true
		case ch == ' ' || ch == '\t':
			flushWord()
		case ch == '\n' || ch == ';':
			if err := endSeg(string(ch)); err != nil {
				return nil, err
			}
		case ch == '&':
			if i+1 < len(b) && b[i+1] == '&' {
				if err := endSeg("&&"); err != nil {
					return nil, err
				}
				i++
				continue
			}
			if i+1 < len(b) && b[i+1] == '>' && !inWord {
				// &>/dev/null
				r, n, err := strictRedir(cmd[i:])
				if err != nil {
					return nil, err
				}
				cur.redirs = append(cur.redirs, r)
				i += n - 1
				continue
			}
			return nil, errStrictCmd // background job
		case ch == '|':
			if i+1 < len(b) && b[i+1] == '&' {
				return nil, errStrictCmd
			}
			sep := "|"
			if i+1 < len(b) && b[i+1] == '|' {
				i++
				sep = "||"
			}
			if err := endSeg(sep); err != nil {
				return nil, err
			}
		case ch == '<' || ch == '>':
			// a word of digits right before is the fd: 2>&1
			fd := ""
			if inWord && !quoted && isDigits(word.String()) {
				fd = word.String()
				word.Reset()
				inWord = false
			}
			flushWord()
			r, n, err := strictRedir(cmd[i:])
			if err != nil {
				return nil, err
			}
			cur.redirs = append(cur.redirs, fd+r)
			i += n - 1
		case ch == '$' || ch == '`' || ch == '(' || ch == ')' || ch == '!':
			return nil, errStrictCmd
		case ch == '#' && !inWord:
			return nil, errStrictCmd
		case ch == '~' && !inWord:
			return nil, errStrictCmd
		case ch < 0x20 || ch == 0x7f:
			return nil, errStrictCmd
		default:
			word.WriteByte(ch)
			inWord = true
		}
	}
	flushWord()
	if len(cur.words) > 0 {
		segs = append(segs, cur)
	} else if len(cur.redirs) > 0 || lastSep == "&&" || lastSep == "||" || lastSep == "|" || len(segs) == 0 {
		return nil, errStrictCmd // "git status &&", nothing at all
	}
	return segs, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// strictRedir reads one redirection at the start of s and returns it with its
// target as a single string and the bytes consumed. Only fd duplication and
// plain targets (no quotes, no expansion) are read.
func strictRedir(s string) (string, int, error) {
	i := 0
	op := ""
	switch {
	case strings.HasPrefix(s, "&>>"):
		op = "&>>"
	case strings.HasPrefix(s, "&>"):
		op = "&>"
	case strings.HasPrefix(s, ">>"):
		op = ">>"
	case strings.HasPrefix(s, ">&"):
		op = ">&"
	case strings.HasPrefix(s, "<<"), strings.HasPrefix(s, "<>"), strings.HasPrefix(s, "<&"), strings.HasPrefix(s, ">|"):
		return "", 0, errStrictCmd // heredocs, here-strings, read-write, fd reads, clobber
	case strings.HasPrefix(s, ">"):
		op = ">"
	case strings.HasPrefix(s, "<"):
		op = "<"
	}
	i = len(op)
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	j := i
	for j < len(s) && strings.IndexByte(" \t\n;&|<>()'\"\\$`", s[j]) < 0 {
		j++
	}
	target := s[i:j]
	if target == "" {
		return "", 0, errStrictCmd
	}
	return op + target, j, nil
}

// strictRedirOK allows fd duplication, /dev/null, and a plain relative path
// that stays in the workspace and out of .git.
func strictRedirOK(r string) bool {
	r = strings.TrimLeft(r, "0123456789")
	for _, op := range []string{"&>>", "&>", ">>", ">&", ">", "<"} {
		if !strings.HasPrefix(r, op) {
			continue
		}
		t := r[len(op):]
		if op == ">&" {
			return t == "1" || t == "2"
		}
		if t == "/dev/null" {
			return true
		}
		return strictRelPath(t)
	}
	return false
}

// strictRelPath is a plain relative path inside the workspace, not in .git.
func strictRelPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || strings.ContainsAny(p, "*?[]{}=:") {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." || part == ".git" {
			return false
		}
	}
	return true
}

// strictPathArg reports whether an argument could name a file outside the
// workspace: absolute, home-relative, climbing out, inside .git, or a local
// transport (file:, ext::), also after an = or @ (--opt=/etc/x, -F a=@/x).
func strictPathArg(a string) bool {
	low := strings.ToLower(a)
	if strings.Contains(low, "ext::") || strings.Contains(low, "fd::") || strings.Contains(low, "file:") {
		return true
	}
	if strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "ssh://") || strings.HasPrefix(low, "git://") {
		return false
	}
	cands := []string{a}
	if len(a) > 2 && a[0] == '-' && a[1] != '-' {
		cands = append(cands, a[2:]) // a value glued to a short option: -O/etc/x
	}
	for _, sep := range []string{"=", "@", ":"} {
		if i := strings.Index(a, sep); i >= 0 {
			cands = append(cands, a[i+1:])
		}
	}
	for _, c := range cands {
		if strings.HasPrefix(c, "/") || strings.HasPrefix(c, "~") {
			return true
		}
		for _, part := range strings.Split(c, "/") {
			if part == ".." || part == ".git" {
				return true
			}
		}
	}
	return false
}

var strictBuiltins = map[string]bool{"cd": true, "echo": true, "printf": true, "true": true, "test": true, "pwd": true}

// strictCmdOK is the allow-list decision for one exec command line.
func strictCmdOK(cmd, git, gh string) error {
	if strings.TrimSpace(cmd) == "" {
		return errStrictCmd
	}
	segs, err := strictLex(cmd)
	if err != nil {
		return err
	}
	for _, sg := range segs {
		for _, r := range sg.redirs {
			if !strictRedirOK(r) {
				return errStrictCmd
			}
		}
		if err := strictSegOK(sg.words, git, gh); err != nil {
			return err
		}
	}
	return nil
}

func strictSegOK(ws []strictWord, git, gh string) error {
	head := ws[0]
	args := make([]string, 0, len(ws)-1)
	for _, w := range ws[1:] {
		args = append(args, w.s)
	}
	name := head.s
	if strings.Contains(name, "/") {
		// an absolute path only when it is the git or gh hxoad itself found
		switch {
		case git != "" && name == git:
			name = "git"
		case gh != "" && name == gh:
			name = "gh"
		default:
			return errStrictCmd
		}
	}
	switch name {
	case "git":
		return strictGitOK(args)
	case "gh":
		return strictGhOK(args)
	case "echo", "printf", "true", "pwd":
		return nil
	case "cd", "test":
		for _, a := range args {
			if strictPathArg(a) {
				return errStrictCmd
			}
		}
		return nil
	}
	return errStrictCmd
}

// strictGitSubs are the git subcommands a strict connection may run, with the
// options each refuses on top of the common ones in strictGitOK.
var strictGitSubs = map[string][]string{
	"status": nil, "log": nil, "show": nil, "diff": {"--no-index"}, "shortlog": nil, "describe": nil,
	"branch": nil, "checkout": nil, "switch": nil, "restore": nil, "add": nil, "rm": nil, "mv": nil,
	"commit": {"-F", "--file", "-t", "--template", "-C", "-c", "--reuse-message", "--reedit-message"},
	"reset":  nil, "revert": nil, "cherry-pick": nil, "merge": {"-F", "--file"},
	"rebase": {"-x", "--exec", "-i", "--interactive"}, "pull": {"--rebase=interactive", "-x", "--exec"},
	"push": {"--receive-pack", "--exec"}, "fetch": {"--upload-pack"}, "stash": nil,
	"tag": {"-F", "--file"}, "rev-parse": {"--git-path", "--git-common-dir", "--git-dir", "--absolute-git-dir"},
	"rev-list": nil, "ls-files": nil, "ls-tree": nil, "cat-file": {"--filters", "--textconv"}, "blame": {"--contents", "-S"},
	"grep": {"--no-index", "-O", "--open-files-in-pager", "-f"}, "reflog": nil, "show-ref": nil,
	"for-each-ref": nil, "symbolic-ref": nil, "merge-base": nil, "name-rev": nil, "count-objects": nil,
	"version": nil, "remote": nil, "worktree": nil, "clean": nil, "config": nil, "notes": {"-F", "--file", "-C", "-c"},
	"clone": {"--upload-pack", "-u", "--template", "--reference", "--reference-if-able", "--separate-git-dir"},
	"init":  {"--template", "--separate-git-dir"}, "check-ignore": nil, "check-attr": nil, "range-diff": nil,
	"whatchanged": nil, "show-branch": nil, "var": nil, "apply": nil,
}

// strictGitAlways are refused for every subcommand: they write files, run
// programs, or re-encode content so masking cannot see it.
var strictGitAlways = []string{"--output", "--output-directory", "--orderfile", "--ext-diff", "--textconv", "--binary",
	"--encoding", "--word-diff", "--word-diff-regex", "--color-words", "--color", "--color-moved", "--exec-path",
	"--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env", "--upload-pack", "--receive-pack",
	"--exec", "--open-files-in-pager", "--paginate", "--file", "--global", "--system", "--blob"}

// strictGitConfigKeys are the only keys git -c may set.
var strictGitConfigKeys = map[string]bool{"user.name": true, "user.email": true, "core.quotepath": true}

// strictOptIs reports whether arg is opt, its = form, or a short option
// with its value glued on (-ofile, -Ffile).
func strictOptIs(arg, opt string) bool {
	if arg == opt || strings.HasPrefix(arg, opt+"=") {
		return true
	}
	if len(opt) == 2 && opt[0] == '-' && opt[1] != '-' && strings.HasPrefix(arg, opt) && !strings.HasPrefix(arg, "--") {
		return true
	}
	return false
}

func strictGitOK(args []string) error {
	i := 0
	// global options before the subcommand
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		a := args[i]
		switch {
		case a == "--no-pager" || a == "-P" || a == "--no-replace-objects" || a == "--literal-pathspecs" ||
			a == "--no-optional-locks" || a == "--glob-pathspecs" || a == "--noglob-pathspecs" || a == "--icase-pathspecs":
		case a == "-C":
			i++
			if i >= len(args) || !strictRelPath(args[i]) && args[i] != "." {
				return errStrictCmd
			}
		case a == "-c":
			i++
			if i >= len(args) {
				return errStrictCmd
			}
			k, _, _ := strings.Cut(args[i], "=")
			if !strictGitConfigKeys[strings.ToLower(k)] {
				return errStrictCmd
			}
		default:
			return errStrictCmd // -p, --git-dir, --exec-path, --bare, --work-tree, -c..., unknown
		}
	}
	if i >= len(args) {
		return nil // plain "git": prints usage
	}
	sub, rest := args[i], args[i+1:]
	deny, ok := strictGitSubs[sub]
	if !ok {
		return errStrictCmd
	}
	for _, a := range rest {
		if a == "--" {
			continue
		}
		if strings.HasPrefix(a, "-") {
			for _, o := range append(append([]string(nil), strictGitAlways...), deny...) {
				if strictOptIs(a, o) {
					return errStrictCmd
				}
			}
		}
		if strictPathArg(a) {
			return errStrictCmd
		}
	}
	switch sub {
	case "config":
		return strictGitConfigOK(rest)
	case "remote":
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			switch rest[0] {
			case "show", "get-url", "prune", "update":
			default:
				return errStrictCmd // add, set-url, rename, remove ...: remotes are the owner's
			}
		}
	case "worktree":
		if len(rest) == 0 || rest[0] != "list" {
			return errStrictCmd
		}
	case "stash":
		if len(rest) > 0 && rest[0] == "show" {
			for _, a := range rest {
				if a == "--binary" {
					return errStrictCmd
				}
			}
		}
	case "clean":
		for _, a := range rest {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a, "xX") {
				return errStrictCmd // removes ignored files: the owner's untracked .env and friends
			}
		}
	}
	return nil
}

// strictGitConfigOK allows reading config only: a write could set a pager,
// hook path, filter or alias that runs a program.
func strictGitConfigOK(rest []string) error {
	if len(rest) == 0 {
		return errStrictCmd
	}
	switch rest[0] {
	case "--get", "--get-all", "--get-regexp", "-l", "--list", "get", "list", "--local", "--show-origin", "--name-only", "-z", "--null", "--includes", "--no-includes":
	default:
		return errStrictCmd
	}
	for _, a := range rest {
		switch a {
		case "--add", "--replace-all", "--unset", "--unset-all", "--rename-section", "--remove-section", "-e", "--edit", "set", "unset", "edit", "rename-section", "remove-section", "--file", "-f", "--blob":
			return errStrictCmd
		}
	}
	// "git config --local key value" is a write: reads take one key at most
	pos := 0
	for _, a := range rest {
		if !strings.HasPrefix(a, "-") && a != "get" && a != "list" {
			pos++
		}
	}
	if pos > 1 && rest[0] != "--get-regexp" {
		return errStrictCmd
	}
	return nil
}

// strictGhDeny are gh commands that run programs, print credentials, or
// publish files from this machine.
var strictGhDeny = map[string]bool{"gist": true, "extension": true, "extensions": true, "ext": true, "alias": true,
	"auth": true, "secret": true, "variable": true, "ssh-key": true, "gpg-key": true, "codespace": true, "cs": true,
	"config": true, "attestation": true, "copilot": true, "browse": true, "completion": true}

func strictGhOK(args []string) error {
	if len(args) == 0 {
		return nil
	}
	sub := args[0]
	if strings.HasPrefix(sub, "-") {
		if sub == "--version" || sub == "--help" || sub == "-h" {
			return nil
		}
		return errStrictCmd
	}
	if strictGhDeny[sub] {
		return errStrictCmd
	}
	if sub == "release" && len(args) > 1 && (args[1] == "create" || args[1] == "upload" || args[1] == "edit") {
		return errStrictCmd // asset files leave the machine
	}
	if sub == "repo" && len(args) > 1 && (args[1] == "create" || args[1] == "fork") {
		for _, a := range args[2:] {
			if strictOptIs(a, "--source") {
				return errStrictCmd
			}
		}
	}
	ep := -1
	if sub == "api" {
		ep = ghAPIEndpoint(args)
	}
	for i, a := range args[1:] {
		if i+1 == ep && strictAPIPath(a) {
			continue // an API path (/user), not a file
		}
		switch {
		case sub == "api" && strictOptIs(a, "--hostname"):
			return errStrictCmd // the token would go to another host
		case strictOptIs(a, "--input"), strictOptIs(a, "--body-file"), strictOptIs(a, "--notes-file"),
			strictOptIs(a, "--template"), strictOptIs(a, "--recover"):
			return errStrictCmd
		case sub != "api" && strictOptIs(a, "-F"):
			return errStrictCmd // --body-file for issue and pr
		case sub == "api" && (strictOptIs(a, "-F") || strictOptIs(a, "--field")):
			v := strings.TrimPrefix(strings.TrimPrefix(a, "--field"), "-F")
			v = strings.TrimPrefix(v, "=")
			if v == "" && i+2 < len(args) {
				v = args[i+2]
			}
			if strings.Contains(v, "=@") || strings.HasPrefix(v, "@") {
				return errStrictCmd
			}
		}
		if strictPathArg(a) {
			return errStrictCmd
		}
	}
	return nil
}

// ghAPIValue are the gh api options whose value is the next word
var ghAPIValue = map[string]bool{"-X": true, "--method": true, "-F": true, "--field": true, "-f": true,
	"--raw-field": true, "-H": true, "--header": true, "--hostname": true, "--input": true, "-q": true,
	"--jq": true, "-t": true, "--template": true, "--cache": true, "-p": true, "--preview": true}

// ghAPIEndpoint is the index in args (args[0] is "api") of the endpoint, the
// first word that is neither an option nor an option's value; -1 when none
func ghAPIEndpoint(args []string) int {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			if i+1 < len(args) {
				return i + 1
			}
			return -1
		case strings.HasPrefix(a, "-"):
			if ghAPIValue[a] {
				i++
			}
		default:
			return i
		}
	}
	return -1
}

// strictAPIPath is a gh api endpoint written as a path from the API root
// (/user, /repos/o/r/issues?state=all); gh never opens it as a file
func strictAPIPath(a string) bool {
	return strings.HasPrefix(a, "/") && !strings.HasPrefix(a, "//") && !strings.Contains(a+"/", "/../")
}
