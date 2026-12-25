package server

import (
	"regexp"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// strictGrep is grep over what a strict connection sees. The disk holds
// secrets where the AI sees aliases, so every line holding a secret is
// searched too, and a line that held one is kept only when its masked form
// matches the AI's pattern (rg already judged the rest on the text the AI sees):
// an alias finds the lines cat shows it on, in a plain, -i, -F or regex
// search, and the secret itself (or a piece of it) finds nothing. The search
// is local and read-only, and the reply is masked like any other
func (m *maskSet) strictGrep(root string, scope []string, req *proto.GrepReq) (*proto.TextReply, error) {
	max := req.Max
	if max <= 0 {
		max = 200
	}
	sub := *req
	sub.Fixed, sub.Max = false, 1<<20
	if req.Fixed {
		sub.Pattern = regexp.QuoteMeta(req.Pattern)
	}
	var also []string
	for _, r := range m.rules {
		also = append(also, grepLiteral(r.Secret, r.ICase))
	}
	out, err := scopedGrep(root, scope, &sub, also...)
	if err != nil || out.Text == "" {
		return out, err
	}
	match := grepMatch(req)
	var keep []string
	for _, l := range strings.Split(strings.TrimSuffix(out.Text, "\n"), "\n") {
		if v := m.OutS(l); v != l {
			if loc := grepHead.FindStringIndex(v); loc != nil {
				v = v[loc[1]:]
			}
			if !match(v) {
				continue
			}
		}
		keep = append(keep, l)
	}
	out.Text = ""
	if len(keep) > max {
		keep, out.Truncated = keep[:max], true
	}
	if len(keep) > 0 {
		out.Text = strings.Join(keep, "\n") + "\n"
	}
	return out, nil
}

// grepHead is the "path:line:" grep puts before each matching line
var grepHead = regexp.MustCompile(`^.*?:\d+:`)

// grepLiteral is a regex for s as text, any ASCII casing when fold; it uses
// only syntax rg and grep -E share
func grepLiteral(s string, fold bool) string {
	if !fold {
		return regexp.QuoteMeta(s)
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; isASCIILetter(c) {
			b.WriteString("[" + string(c|0x20) + string(c&^0x20) + "]")
		} else {
			b.WriteString(regexp.QuoteMeta(s[i : i+1]))
		}
	}
	return b.String()
}

// grepMatch tells whether one line's text matches req as grep would; a
// pattern Go cannot compile matches nothing
func grepMatch(req *proto.GrepReq) func(string) bool {
	if req.Fixed {
		if req.Icase {
			p := strings.ToLower(req.Pattern)
			return func(s string) bool { return strings.Contains(strings.ToLower(s), p) }
		}
		return func(s string) bool { return strings.Contains(s, req.Pattern) }
	}
	p := req.Pattern
	if req.Icase {
		p = "(?i)" + p
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return func(string) bool { return false }
	}
	return re.MatchString
}
