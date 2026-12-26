package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Hiding a repo's remote (#88): the panel proposes rules for the parts of a
// workspace's git remotes that name the owner (account or org, repo name,
// a private host, credentials in the url), the owner confirms, and a second
// call saves them with the usual rule validation. Rules cannot contain each
// other, so the full url and owner/name are not rules of their own: masking
// their parts masks them. All proposed rules ignore case.

// remotePart is one proposed secret and what it is.
type remotePart struct {
	Secret string
	Kind   string // owner, repo, host, user, password
}

// publicGitHosts are hosts that name nobody; others (a company's gitlab) are proposed.
var publicGitHosts = map[string]bool{"github.com": true, "www.github.com": true, "ssh.github.com": true, "gitlab.com": true,
	"bitbucket.org": true, "codeberg.org": true, "gitee.com": true, "sr.ht": true, "git.sr.ht": true}

// remoteParts lists the distinct parts of the remotes in `git remote -v`
// output worth hiding, at least maskMinLen bytes each, in order of appearance.
func remoteParts(out string) []remotePart {
	var parts []remotePart
	seen := map[string]bool{}
	add := func(s, kind string) {
		k := strings.ToLower(s)
		if len(s) < maskMinLen || seen[k] || strings.ContainsAny(s, "\n\x00") {
			return
		}
		seen[k] = true
		parts = append(parts, remotePart{s, kind})
	}
	for _, ln := range strings.Split(out, "\n") {
		f := strings.Fields(ln)
		if len(f) < 2 {
			continue
		}
		url := f[1]
		if i := strings.Index(url, "://"); i >= 0 {
			if m := credPart.FindString(url[i+3:]); m != "" {
				user, pass, _ := strings.Cut(strings.TrimSuffix(m, "@"), ":")
				if user != "git" {
					add(user, "user")
				}
				add(pass, "password")
			}
		}
		r := parseRemote(f[0], url)
		if r.Host != "" && !publicGitHosts[r.Host] {
			add(r.Host, "host")
		}
		segs := strings.Split(strings.Trim(r.Path, "/"), "/")
		if r.Host == "" || len(segs) < 2 {
			continue // a local path or a bare name: nothing that names an account
		}
		for _, s := range segs[:len(segs)-1] {
			add(s, "owner")
		}
		add(segs[len(segs)-1], "repo")
	}
	return parts
}

const (
	aliasCons  = "bcdfghjklmnprstvwz"
	aliasVowel = "aeiou"
)

// wordAlias is a pronounceable lowercase alias of the secret's shape:
// consonants and vowels alternate where the secret has letters, digits stay
// digits (random), every other byte stays as it is. It suits an icase rule.
func wordAlias(secret string) string {
	b := []byte(secret)
	vowel := false
	for i, c := range b {
		switch {
		case isASCIILetter(c):
			if vowel {
				b[i] = randFrom(aliasVowel)
			} else {
				b[i] = randFrom(aliasCons)
			}
			vowel = !vowel
		case c >= '0' && c <= '9':
			b[i] = randFrom(aliasDigits)
			vowel = false
		default:
			vowel = false
		}
	}
	return string(b)
}

// remoteProposal is one proposed rule as the panel shows it: never the
// secret's text, like every other mask reply.
type remoteProposal struct {
	N      int    `json:"n"`
	Kind   string `json:"kind"`
	Secret string `json:"secret"` // maskedView
	Bytes  int    `json:"bytes"`
	Alias  string `json:"alias"`
	Skip   string `json:"skip,omitempty"` // why it is not proposed: already hidden, conflicts
}

// proposeRemoteRules turns parts into rules that fit after existing: a part
// an existing rule already hides is skipped, so is one whose rule would not
// validate together with the others (one part inside another is the
// common case: the shorter one is kept, as it hides both).
func proposeRemoteRules(existing []MaskRule, parts []remotePart) ([]MaskRule, []remoteProposal) {
	// shorter first, so a part containing another is the one that drops
	order := make([]int, len(parts))
	for i := range order {
		order[i] = i
	}
	for i := 1; i < len(order); i++ {
		for j := i; j > 0 && len(parts[order[j]].Secret) < len(parts[order[j-1]].Secret); j-- {
			order[j], order[j-1] = order[j-1], order[j]
		}
	}
	views := make([]remoteProposal, len(parts))
	picked := make([]*MaskRule, len(parts))
	rules := append([]MaskRule(nil), existing...)
	for _, i := range order {
		p := parts[i]
		v := remoteProposal{Kind: p.Kind, Secret: maskedView(p.Secret), Bytes: len(p.Secret)}
		if covered(existing, p.Secret) {
			v.Skip = "已经有规则隐藏它"
			views[i] = v
			continue
		}
		var ok *MaskRule
		for try := 0; try < 8 && ok == nil; try++ {
			r := MaskRule{Secret: p.Secret, Alias: wordAlias(p.Secret), ICase: true}
			if try >= 4 {
				r.Alias = randAliasFor(r)
			}
			if _, err := compileMask(append(append([]MaskRule(nil), rules...), r)); err == nil {
				ok = &r
			}
		}
		if ok == nil {
			v.Skip = "和其它规则冲突 (互相包含或首尾重叠), 不能单独成一条; 包含另一条时已由那一条隐藏一部分"
			views[i] = v
			continue
		}
		rules = append(rules, *ok)
		picked[i] = ok
		v.Alias = ok.Alias
		views[i] = v
	}
	var out []MaskRule
	n := 0
	for i := range parts {
		if picked[i] != nil {
			out = append(out, *picked[i])
			n++
			views[i].N = n
		}
	}
	return out, views
}

// covered reports whether an existing rule's secret is s or sits inside it
// (in any casing for an icase rule), so s never reaches the AI whole.
func covered(rules []MaskRule, s string) bool {
	for _, r := range rules {
		if r.Secret == s || strings.Contains(s, r.Secret) ||
			r.ICase && strings.Contains(strings.ToLower(s), strings.ToLower(r.Secret)) {
			return true
		}
	}
	return false
}

// remotesKey identifies the remote list a proposal was made from, so a save
// never applies aliases to parts that changed in between.
func remotesKey(parts []remotePart) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p.Kind + "\x00" + p.Secret + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// gitRemotesOut is `git remote -v` in dir (var for tests).
var gitRemotesOut = func(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "remote", "-v").Output()
	return string(out), err
}

// maskRemoteRoutes: POST /api/mask/remote {workspace} proposes; with save and
// the key the proposal returned it saves the proposed rules, aliases as
// confirmed (an alias may be edited, by its n). Panel only.
func (s *Server) maskRemoteRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/mask/remote", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Workspace string         `json:"workspace"`
			Save      bool           `json:"save"`
			Key       string         `json:"key"`
			Aliases   map[int]string `json:"aliases"` // n -> alias the owner set instead
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "请求格式不对"})
			return
		}
		ws := s.Store.Workspace(in.Workspace)
		if ws == nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "工作区不存在"})
			return
		}
		out, err := gitRemotesOut(ws.Path)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "读不到 git 远端: " + err.Error()})
			return
		}
		parts := remoteParts(out)
		key := remotesKey(parts)
		existing := s.Store.MaskRules()
		if !in.Save {
			_, views := proposeRemoteRules(existing, parts)
			writeJSON(w, 200, map[string]any{"ok": true, "key": key, "proposal": views})
			return
		}
		if in.Key != key {
			writeJSON(w, 409, map[string]any{"ok": false, "error": "远端在这期间变了, 请重新生成"})
			return
		}
		rules, _ := proposeRemoteRules(existing, parts)
		for n, a := range in.Aliases {
			if n >= 1 && n <= len(rules) && a != "" {
				rules[n-1].Alias = a
			}
		}
		if len(rules) == 0 {
			writeJSON(w, 200, map[string]any{"ok": true, "rules": maskViews(existing), "added": 0})
			return
		}
		prep, err := s.Store.SetMask(append(existing, rules...))
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "mask", Target: "隐藏 " + ws.Name + " 的仓库远端: " + strconv.Itoa(len(rules)) + " 条脱敏规则", OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "added": len(rules), "rules": maskViews(prep.Rules), "found": foundList(prep), "found_partial": prep.Partial})
	})
}
