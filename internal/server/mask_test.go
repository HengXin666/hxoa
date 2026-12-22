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
		{"empty secret", []MaskRule{{"", ""}}, "至少"},
		{"short", []MaskRule{{"ab", "cd"}}, "至少"},
		{"length", []MaskRule{{"secret1", "alias"}}, "字节数相同"},
		{"same", []MaskRule{{"secret1", "secret1"}}, "不能等于"},
		{"newline", []MaskRule{{"sec\nret", "abcdefg"}}, "换行"},
		{"alias newline", []MaskRule{{"secret1", "abc\ndef"}}, "换行"},
		{"duplicate alias", []MaskRule{{"secret1", "ALIAS01"}, {"secret2", "ALIAS01"}}, "包含"},
		{"duplicate secret", []MaskRule{{"secret1", "ALIAS01"}, {"secret1", "ALIAS02"}}, "包含"},
		{"substring", []MaskRule{{"secret1", "ALIAS01"}, {"cret", "QQQQ"}}, "包含"},
		{"alias holds a secret", []MaskRule{{"secret1", "xxcretx"}, {"cret", "QQQQ"}}, "包含"},
		{"overlap", []MaskRule{{"abcdef1", "ALIAS01"}, {"ef1zzzz", "ALIAS02"}}, "重叠"},
		{"alias in a file", []MaskRule{{"secret", "TAKEN1"}}, "已出现在某个工作区"},
		{"alias not in the workspace", []MaskRule{{"secret1", "NAMED7x"}}, ""},
		{"alias in a dir name", []MaskRule{{"secret", "NAMED7"}}, "已出现在某个工作区"},
	}
	for _, c := range cases {
		_, err := PrepareMask([]string{root}, c.rules)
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
	if _, err := PrepareMask([]string{root}, []MaskRule{{"secret", "SKIPD1"}}); err != nil {
		t.Fatalf("skipped dir counted: %v", err)
	}
}

// The owner's own example: a self-overlapping alias is accepted, but text where
// two copies of it overlap is refused instead of guessed
func TestMaskSelfOverlapAlias(t *testing.T) {
	m := mustMask(t, MaskRule{"AAA", "GGG"})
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
	rules, err := PrepareMask([]string{root}, []MaskRule{{Secret: "sk-live-abcdef"}, {Secret: "密码是一二三"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if len(r.Alias) != len(r.Secret) || r.Alias == r.Secret {
			t.Fatalf("alias %q for %d bytes", r.Alias, len(r.Secret))
		}
		for _, c := range []byte(r.Alias) {
			if !strings.ContainsRune(aliasChars, rune(c)) {
				t.Fatalf("alias not [A-Za-z0-9]: %q", r.Alias)
			}
		}
	}
	// a drawn alias found in the workspace is drawn again
	seen := 0
	got, err := fillAliases([]MaskRule{{Secret: "secret-x"}}, func(c []string) map[string]bool {
		seen++
		return map[string]bool{c[0]: seen < 3}
	})
	if err != nil || seen != 3 || len(got[0].Alias) != 8 {
		t.Fatalf("redraw: %v %d %+v", err, seen, got)
	}
	// a hand-picked alias is kept as given
	got, err = PrepareMask([]string{root}, []MaskRule{{"AAA", "GGG"}})
	if err != nil || got[0].Alias != "GGG" {
		t.Fatalf("hand alias: %v %+v", err, got)
	}
}

func TestMaskMapping(t *testing.T) {
	m := mustMask(t,
		MaskRule{`pa"ss\wd`, `G"G-G-GG`},               // JSON-escaped secret and alias
		MaskRule{"密码一二", "MIMA-1234567"[:len("密码一二")]}, // non-ASCII secret, ASCII alias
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
	r := httptest.NewRequest("POST", "/v1/write?path=G%22G-G-GG.txt", strings.NewReader(`{"content":"k=G\"G-G-GG","if_match":"new"}`))
	if err := maskRequest(m, r); err != nil {
		t.Fatal(err)
	}
	var body proto.WriteReq
	decodeJSON(r, &body)
	if body.IfMatch != "new" || body.Content != `k=pa"ss\wd` || r.URL.Query().Get("path") != `pa"ss\wd.txt` {
		t.Fatalf("request: %+v %q", body, r.URL.Query().Get("path"))
	}
	// the AI sending a secret itself would not survive the trip back
	r = httptest.NewRequest("POST", "/v1/write", strings.NewReader(`{"content":"k=pa\"ss\\wd"}`))
	if err := maskRequest(m, r); err == nil || strings.Contains(err.Error(), "pa\"ss") {
		t.Fatalf("secret in a request: %v", err)
	}
}

func TestMaskCutOutput(t *testing.T) {
	m := mustMask(t, MaskRule{"sk-0123456789", "XX-fakefake00"})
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
