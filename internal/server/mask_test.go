package server

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

func mustMask(t *testing.T, rules ...MaskRule) *maskSet {
	t.Helper()
	m, err := compileMask(rules)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMaskRulesRejected(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello TAKEN1 world\n"), 0o644)
	os.MkdirAll(filepath.Join(root, "dirNAMED7"), 0o755)
	os.MkdirAll(filepath.Join(root, "node_modules"), 0o755)
	os.WriteFile(filepath.Join(root, "node_modules", "x.js"), []byte("SKIPD1"), 0o644)
	cases := []struct {
		name  string
		rules []MaskRule
		want  string
	}{
		{"empty secret", []MaskRule{{Secret: "", Alias: ""}}, "至少"},
		{"short", []MaskRule{{Secret: "ab", Alias: "cd"}}, "至少"},
		{"length", []MaskRule{{Secret: "secret1", Alias: "alias"}}, "字节数相同"},
		{"same", []MaskRule{{Secret: "secret1", Alias: "secret1"}}, "不能等于"},
		{"newline", []MaskRule{{Secret: "sec\nret", Alias: "abcdefg"}}, "换行"},
		{"alias newline", []MaskRule{{Secret: "secret1", Alias: "abc\ndef"}}, "换行"},
		{"duplicate alias", []MaskRule{{Secret: "secret1", Alias: "ALIAS01"}, {Secret: "secret2", Alias: "ALIAS01"}}, "包含"},
		{"duplicate secret", []MaskRule{{Secret: "secret1", Alias: "ALIAS01"}, {Secret: "secret1", Alias: "ALIAS02"}}, "包含"},
		{"substring", []MaskRule{{Secret: "secret1", Alias: "ALIAS01"}, {Secret: "cret", Alias: "QQQQ"}}, "包含"},
		{"alias holds a secret", []MaskRule{{Secret: "secret1", Alias: "xxcretx"}, {Secret: "cret", Alias: "QQQQ"}}, "包含"},
		{"overlap", []MaskRule{{Secret: "abcdef1", Alias: "ALIAS01"}, {Secret: "ef1zzzz", Alias: "ALIAS02"}}, "重叠"},
		{"alias in a file is allowed", []MaskRule{{Secret: "secret", Alias: "TAKEN1"}}, ""},
		{"alias not in the workspace", []MaskRule{{Secret: "secret1", Alias: "NAMED7x"}}, ""},
		{"alias in a dir name is allowed", []MaskRule{{Secret: "secret", Alias: "NAMED7"}}, ""},
	}
	for _, c := range cases {
		_, err := PrepareMask(pathRoots(root), c.rules)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: error names the secret: %v", c.name, err)
		}
	}
	// node_modules is skipped like ls and grep skip it
	if _, err := PrepareMask(pathRoots(root), []MaskRule{{Secret: "secret", Alias: "SKIPD1"}}); err != nil {
		t.Fatalf("skipped dir counted: %v", err)
	}
}

// The owner's own example: a self-overlapping alias is accepted, but text where
// two copies of it overlap is refused instead of guessed
func TestMaskSelfOverlapAlias(t *testing.T) {
	m := mustMask(t, MaskRule{Secret: "AAA", Alias: "GGG"})
	if got := m.OutS("x GAAA y"); got != "x GGGG y" {
		t.Fatalf("out: %q", got)
	}
	if _, err := m.inbound("x GGGG y"); err == nil {
		t.Fatal("overlapping aliases must be refused")
	}
	if got, err := m.inbound("x GGG y GGG"); err != nil || got != "x AAA y AAA" {
		t.Fatalf("in: %q %v", got, err)
	}
}

func TestMaskAutoAlias(t *testing.T) {
	root := t.TempDir()
	rules, err := PrepareMask(pathRoots(root), []MaskRule{{Secret: "sk-live-abcdef"}, {Secret: "密码是一二三"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules.Rules {
		if len(r.Alias) != len(r.Secret) || r.Alias == r.Secret {
			t.Fatalf("alias %q for %d bytes", r.Alias, len(r.Secret))
		}
		if !sameShape(r.Secret, r.Alias) {
			t.Fatalf("alias %q is not shaped like its secret", r.Alias)
		}
	}
	// spare candidates are drawn, each valid against the other rules
	got, cands, err := drawAliases([]MaskRule{{Secret: "secret-x"}, {Secret: "other-1", Alias: "OTHER-9"}})
	if err != nil || len(cands[0]) < 2 || got[0].Alias != cands[0][0] || got[1].Alias != "OTHER-9" {
		t.Fatalf("draw: %v %+v %v", err, got, cands)
	}
	// a hand-picked alias is kept as given
	prep, err := PrepareMask(pathRoots(root), []MaskRule{{Secret: "AAA", Alias: "GGG"}})
	if err != nil || prep.Rules[0].Alias != "GGG" {
		t.Fatalf("hand alias: %v %+v", err, prep)
	}
}

func TestMaskMapping(t *testing.T) {
	m := mustMask(t,
		MaskRule{Secret: `pa"ss\wd`, Alias: `G"G-G-GG`},               // JSON-escaped secret and alias
		MaskRule{Secret: "密码一二", Alias: "MIMA-1234567"[:len("密码一二")]}, // non-ASCII secret, ASCII alias
	)
	text := "a=pa\"ss\\wd b=密码一二\n"
	out := m.OutS(text)
	if strings.Contains(out, `pa"ss`) || strings.Contains(out, "密码") || len(out) != len(text) {
		t.Fatalf("out: %q", out)
	}
	if m.InS(out) != text {
		t.Fatalf("in: %q", m.InS(out))
	}
	// a reply: the secret is gone in every form JSON could carry it
	raw := encodeAny(map[string]any{"content": text})
	got, ok := m.mapReplyJSON(raw, map[int]bool{})
	if !ok || bytes.Contains(got, []byte(`pa\"ss\\wd`)) || !bytes.Contains(got, []byte(`G\"G-G-GG`)) {
		t.Fatalf("reply: %s", got)
	}
	// a request carrying the hand-picked alias with a quote, escaped in JSON
	// (free text and an existing path map back; write content stays for its endpoint)
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, `pa"ss\wd.txt`), nil, 0o644)
	c := &reqCtx{mask: m, root: root, tok: &Token{ID: "t"}}
	r := httptest.NewRequest("POST", "/v1/exec?path=G%22G-G-GG.txt", strings.NewReader(`{"cmd":"k=G\"G-G-GG","if_match":"new"}`))
	if err := maskRequest(c, r, "exec"); err != nil {
		t.Fatal(err)
	}
	var body proto.ExecReq
	decodeJSON(r, &body)
	if body.Cmd != `k=pa"ss\wd` || r.URL.Query().Get("path") != `pa"ss\wd.txt` {
		t.Fatalf("request: %+v %q", body, r.URL.Query().Get("path"))
	}
	r = httptest.NewRequest("POST", "/v1/write", strings.NewReader(`{"path":"n.txt","content":"k=G\"G-G-GG"}`))
	if err := maskRequest(c, r, "write"); err != nil {
		t.Fatal(err)
	}
	var wb proto.WriteReq
	decodeJSON(r, &wb)
	if wb.Content != `k=G"G-G-GG` || wb.Path != "n.txt" {
		t.Fatalf("write request: %+v", wb)
	}
	// the AI sending a secret itself would not survive the trip back
	r = httptest.NewRequest("POST", "/v1/exec", strings.NewReader(`{"cmd":"k=pa\"ss\\wd"}`))
	if err := maskRequest(c, r, "exec"); err == nil || strings.Contains(err.Error(), "pa\"ss") {
		t.Fatalf("secret in a request: %v", err)
	}
}

func TestMaskCutOutput(t *testing.T) {
	m := mustMask(t, MaskRule{Secret: "sk-0123456789", Alias: "XX-fakefake00"})
	s := "head sk-0123" + cutMark + "456789 tail"
	got := m.outString(s, map[int]bool{})
	if strings.Contains(got, "sk-0123") || strings.Contains(got, "456789") || len(got) != len(s) {
		t.Fatalf("cut: %q", got)
	}
}

func TestMaskedView(t *testing.T) {
	if v := maskedView("sk-live-1234567890"); v != "s…0 (18 字节)" {
		t.Fatalf("long: %q", v)
	}
	if v := maskedView("abc"); strings.Contains(v, "a") || !utf8.ValidString(v) {
		t.Fatalf("short: %q", v)
	}
}

// byteClass is what an auto alias keeps of each secret byte
func byteClass(c byte) string {
	switch {
	case c >= 'a' && c <= 'z':
		return "a"
	case c >= 'A' && c <= 'Z':
		return "A"
	case c >= '0' && c <= '9':
		return "0"
	case c >= 0x80:
		return "x"
	}
	return string(c)
}

// sameShape: separators and punctuation in place, letters and digits in
// their class, a non-ASCII byte turned into a letter or digit
func sameShape(sec, al string) bool {
	if len(sec) != len(al) {
		return false
	}
	for i := 0; i < len(sec); i++ {
		want, got := byteClass(sec[i]), byteClass(al[i])
		if want == "x" {
			want = got
			if !strings.ContainsRune(aliasChars, rune(al[i])) {
				return false
			}
		}
		if want != got {
			return false
		}
	}
	return true
}

// An auto alias looks like the token it hides: prefix kept, hex stays hex,
// separators in place; a hand-picked or stored alias is never redrawn
func TestMaskAliasShape(t *testing.T) {
	hex := "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	cases := []struct {
		secret, prefix string
		icase          bool
	}{
		{"hk_live_" + hex[:48], "hk_live_", false},
		{"sk-proj-Ab3dEf9hIj2kLm5nOp8qRs1tUv4wXy7z", "sk-proj-", false},
		{"ghp_16C7e42F292c6912E7710c838347Ae178B4a", "ghp_", false},
		{"AKIAIOSFODNN7EXAMPLE", "AKIA", false},
		{"AKIAIOSFODNN7EXAMPLA", "", false}, // ends with A: the kept prefix would overlap it
		{"550e8400-e29b-41d4-a716-446655440000", "", false},
		{"my-org-name", "", true},
		{"short_9", "", false},
	}
	for _, c := range cases {
		rules, _, err := drawAliases([]MaskRule{{Secret: c.secret, ICase: c.icase}})
		if err != nil {
			t.Fatalf("%s: %v", c.secret, err)
		}
		al := rules[0].Alias
		if al == c.secret || !sameShape(c.secret, al) || !strings.HasPrefix(al, c.prefix) {
			t.Fatalf("%s: alias %q", c.secret, al)
		}
		if c.prefix != "" && al[len(c.prefix):] == c.secret[len(c.prefix):] {
			t.Fatalf("%s: tail not redrawn: %q", c.secret, al)
		}
		if strings.HasPrefix(c.secret, "hk_live_") || strings.HasPrefix(c.secret, "550e") {
			for _, ch := range strings.ReplaceAll(al[len(c.prefix):], "-", "") {
				if !strings.ContainsRune("0123456789abcdef", ch) {
					t.Fatalf("%s: hex not kept: %q", c.secret, al)
				}
			}
		}
		if c.secret == "AKIAIOSFODNN7EXAMPLA" && strings.HasPrefix(al, "AKIA") {
			t.Fatalf("prefix kept although it overlaps the end: %q", al)
		}
	}
	// a secret of punctuation alone still gets an alias
	if rules, _, err := drawAliases([]MaskRule{{Secret: "!!!!"}}); err != nil || rules[0].Alias == "!!!!" {
		t.Fatalf("punctuation: %v %+v", err, rules)
	}
	// a stored alias stays as it is
	if rules, _, err := drawAliases([]MaskRule{{Secret: "hk_live_" + hex[:48], Alias: "qJLAC" + strings.Repeat("x", 51)}}); err != nil || rules[0].Alias != "qJLAC"+strings.Repeat("x", 51) {
		t.Fatalf("stored alias redrawn: %v %+v", err, rules)
	}
}
