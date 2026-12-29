package ghpool

import (
	"path"
	"regexp"
	"strings"
)

// Use is what a command needs from GitHub: a write as a fixed role, or a read the pool can place
type Use struct {
	Role string   // RoleAuthor or RoleReview for a write; "" for a read
	Res  Resource // the bucket a read spends
}

const (
	RoleAuthor = "author"
	RoleReview = "review"
)

func (u Use) Read() bool { return u.Role == "" }

// Classify reads a shell command line for its gh and git calls. Any write makes the whole command a write,
// a review beats nothing else, and only a command whose every GitHub call is a read is a read.
// A command with no GitHub call at all is the author's, as every command was before the pool
func Classify(cmd string) Use {
	var read *Use
	review := false
	for _, seg := range segments(cmd) {
		u, ok := classifySeg(seg)
		if !ok {
			continue
		}
		switch {
		case u.Role == RoleAuthor:
			return u
		case u.Role == RoleReview:
			review = true
		case read == nil:
			read = &u
		}
	}
	if review {
		return Use{Role: RoleReview}
	}
	if read != nil {
		return *read
	}
	return Use{Role: RoleAuthor}
}

var wrappers = map[string]bool{"env": true, "command": true, "exec": true, "time": true, "nohup": true, "builtin": true, "{": true, "!": true, "do": true, "then": true, "else": true, "elif": true, "if": true, "while": true, "until": true}

var assign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// classifySeg is one simple command; ok is false when it does not touch GitHub
func classifySeg(w []string) (Use, bool) {
	for len(w) > 0 && (assign.MatchString(w[0]) || wrappers[w[0]]) {
		w = w[1:]
	}
	if len(w) == 0 {
		return Use{}, false
	}
	switch path.Base(w[0]) {
	case "git":
		return classifyGit(w[1:])
	case "gh":
		return classifyGh(w[1:])
	}
	return Use{}, false
}

var gitWrites = map[string]bool{"commit": true, "push": true, "merge": true, "rebase": true, "tag": true, "am": true, "cherry-pick": true, "revert": true, "pull": true}

func classifyGit(a []string) (Use, bool) {
	for i := 0; i < len(a); i++ {
		switch x := a[i]; {
		case x == "-C" || x == "-c" || x == "--git-dir" || x == "--work-tree" || x == "--namespace":
			i++
		case strings.HasPrefix(x, "-"):
		default:
			if gitWrites[x] {
				return Use{Role: RoleAuthor}, true
			}
			return Use{}, false
		}
	}
	return Use{}, false
}

var (
	ghLocal = map[string]bool{"auth": true, "help": true, "version": true, "extension": true, "config": true, "alias": true, "completion": true, "--version": true, "--help": true}
	ghReads = map[string]map[string]Resource{
		"pr":       {"view": GraphQL, "list": GraphQL, "checks": GraphQL, "status": GraphQL, "diff": Core},
		"issue":    {"view": GraphQL, "list": GraphQL, "status": GraphQL},
		"run":      {"list": Core, "view": Core, "watch": Core, "download": Core},
		"repo":     {"view": GraphQL, "list": GraphQL, "clone": Core},
		"release":  {"view": Core, "list": Core, "download": Core},
		"workflow": {"list": Core, "view": Core},
		"label":    {"list": Core},
		"cache":    {"list": Core},
	}
	reviewPath = regexp.MustCompile(`(^|/)pulls/(\d+/(reviews|comments|requested_reviewers)|comments/)`)
)

func classifyGh(a []string) (Use, bool) {
	if len(a) == 0 || ghLocal[a[0]] {
		return Use{}, false
	}
	top, sub := a[0], ""
	if len(a) > 1 {
		sub = a[1]
	}
	switch top {
	case "api":
		return classifyAPI(a[1:]), true
	case "search":
		return Use{Res: Core}, true
	case "status":
		return Use{Res: GraphQL}, true
	case "pr":
		if sub == "review" {
			return Use{Role: RoleReview}, true
		}
	}
	if r, ok := ghReads[top][sub]; ok {
		return Use{Res: r}, true
	}
	return Use{Role: RoleAuthor}, true
}

func classifyAPI(a []string) Use {
	method, target, fields, query := "", "", false, ""
	for i := 0; i < len(a); i++ {
		x := a[i]
		val := func() string {
			if i+1 < len(a) {
				i++
				return a[i]
			}
			return ""
		}
		switch {
		case x == "-X" || x == "--method":
			method = val()
		case strings.HasPrefix(x, "--method="):
			method = strings.TrimPrefix(x, "--method=")
		case strings.HasPrefix(x, "-X") && len(x) > 2:
			method = x[2:]
		case x == "-f" || x == "-F" || x == "--field" || x == "--raw-field":
			fields = true
			if v := val(); strings.HasPrefix(v, "query=") {
				query = v
			}
		case x == "--input":
			fields = true
			val()
		case x == "-H" || x == "--header" || x == "-q" || x == "--jq" || x == "-t" || x == "--template" || x == "--hostname" || x == "--cache" || x == "-p" || x == "--preview":
			val()
		case strings.HasPrefix(x, "-"):
		case target == "":
			target = strings.TrimPrefix(x, "/")
		}
	}
	if target == "graphql" {
		if strings.Contains(query, "mutation") || (query == "" && fields && method != "") {
			return Use{Role: RoleAuthor}
		}
		return Use{Res: GraphQL}
	}
	method = strings.ToUpper(method)
	if method == "" && fields {
		method = "POST"
	}
	if method == "" || method == "GET" || method == "HEAD" {
		return Use{Res: Core}
	}
	if reviewPath.MatchString(target) {
		return Use{Role: RoleReview}
	}
	return Use{Role: RoleAuthor}
}

// segments splits a command line into simple commands of words, honouring quotes;
// command substitutions and subshells count as commands of their own
func segments(cmd string) [][]string {
	var out [][]string
	var words []string
	var cur strings.Builder
	inWord := false
	flushWord := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	flushSeg := func() {
		flushWord()
		if len(words) > 0 {
			out = append(out, words)
			words = nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch c {
		case '\'':
			inWord = true
			j := strings.IndexByte(cmd[i+1:], '\'')
			if j < 0 {
				cur.WriteString(cmd[i+1:])
				i = len(cmd)
				break
			}
			cur.WriteString(cmd[i+1 : i+1+j])
			i += j + 1
		case '"':
			inWord = true
			for i++; i < len(cmd) && cmd[i] != '"'; i++ {
				if cmd[i] == '\\' && i+1 < len(cmd) {
					i++
				}
				cur.WriteByte(cmd[i])
			}
		case '\\':
			if i+1 < len(cmd) {
				i++
				if cmd[i] != '\n' {
					inWord = true
					cur.WriteByte(cmd[i])
				}
			}
		case ' ', '\t':
			flushWord()
		case ';', '&', '|', '\n', '(', ')', '`':
			flushSeg()
		case '$':
			if i+1 < len(cmd) && cmd[i+1] == '(' {
				flushSeg()
				i++
				break
			}
			inWord = true
			cur.WriteByte(c)
		default:
			inWord = true
			cur.WriteByte(c)
		}
	}
	flushSeg()
	return out
}
