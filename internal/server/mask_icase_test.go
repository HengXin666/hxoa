package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// Case is carried per position: letters take the matched casing, every other
// byte (digits, punctuation, non-ASCII) is copied as is and compared exactly
func TestMaskICaseTransfer(t *testing.T) {
	m := mustMask(t,
		MaskRule{Secret: "Acme", Alias: "Zorb", ICase: true},
		MaskRule{Secret: "ab-12cD", Alias: "xy-34zW", ICase: true},
		MaskRule{Secret: "Kéy9m", Alias: "Qéz7n", ICase: true},
		MaskRule{Secret: "Hello1", Alias: "Pqrst1"}, // exact
	)
	cases := []struct{ in, out string }{
		{"Acme", "Zorb"},
		{"ACME", "ZORB"},
		{"acme", "zorb"},
		{"aCmE", "zOrB"},
		{"x=ACME;acme.Acme", "x=ZORB;zorb.Zorb"},
		{"AB-12CD", "XY-34ZW"},
		{"aB-12Cd", "xY-34Zw"},
		{"ab-12cd", "xy-34zw"},
		{"ab_12cd", "ab_12cd"}, // punctuation compares exactly
		{"ab-13cd", "ab-13cd"}, // so do digits
		{"KéY9M", "QéZ7N"},
		{"kéy9m", "qéz7n"},
		{"KÉY9M", "KÉY9M"}, // non-ASCII never folds
		{"Hello1", "Pqrst1"},
		{"HELLO1", "HELLO1"}, // exact rules stay exact
		{"hello1", "hello1"},
	}
	for _, c := range cases {
		if got := m.OutS(c.in); got != c.out {
			t.Errorf("Out(%q) = %q, want %q", c.in, got, c.out)
		}
		if got := m.InS(c.out); got != c.in {
			t.Errorf("In(%q) = %q, want %q", c.out, got, c.in)
		}
		if got, err := m.inbound(c.out); err != nil || got != c.in {
			t.Errorf("inbound(%q) = %q %v", c.out, got, err)
		}
	}
	// the helper alone: a position with no letter in the matched text takes to as is
	dst := []byte("A1b-")
	transferCase(dst, []byte("zZ9q"))
	if string(dst) != "ZZ9q" {
		t.Fatalf("transferCase: %q", dst)
	}
	// the AI sending any casing of the secret itself is refused
	for _, s := range []string{"k=acme", "k=ACME", "k=aCmE"} {
		if _, err := m.inbound(s); err == nil || strings.Contains(strings.ToLower(err.Error()), "acme") {
			t.Fatalf("secret %q in a request: %v", s, err)
		}
	}
	// a secret cut in half where long output was shortened, in any casing
	if got := m.outString("head AC"+cutMark+"mE tail", map[int]bool{}); got != "head ZO"+cutMark+"rB tail" {
		t.Fatalf("cut: %q", got)
	}
	// counts fold all casings together
	if n := m.counts([]byte("Acme ACME acme Hello1 HELLO1")); n[0] != 3 || n[3] != 1 {
		t.Fatalf("counts: %v", n)
	}
}

func TestMaskICaseRejected(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello zORb world\n"), 0o644)
	os.MkdirAll(filepath.Join(root, "dirQUUX9"), 0o755)
	ic := func(s, a string) MaskRule { return MaskRule{Secret: s, Alias: a, ICase: true} }
	cases := []struct {
		name  string
		rules []MaskRule
		want  string
	}{
		{"letter misaligned", []MaskRule{ic("Acme1", "Zor12")}, "第 4 字节"},
		{"digit where a letter is", []MaskRule{ic("1cme", "Zorb")}, "第 1 字节"},
		{"alias is a recasing", []MaskRule{ic("Acme", "aCME")}, "大小写"},
		{"folded duplicate secret", []MaskRule{ic("Acme", "Wxyz"), {Secret: "ACME", Alias: "Qqqq"}}, "包含"},
		{"folded duplicate alias", []MaskRule{ic("Acme", "Wxyz"), {Secret: "Beta", Alias: "WXYZ"}}, "包含"},
		{"exact secret holds folded alias", []MaskRule{{Secret: "xxWXYZxx", Alias: "QQQQQQQQ"}, ic("Acme", "wxyz")}, "包含"},
		{"folded overlap with exact", []MaskRule{ic("abcdef", "uvwxyz"), {Secret: "DEFghi", Alias: "QQQQQQ"}}, "重叠"},
		{"two icase overlap", []MaskRule{ic("abcdef", "uvwxyz"), ic("XYZqrs", "mnopkl")}, "重叠"},
		{"alias in a file, other casing, is allowed", []MaskRule{ic("Acme", "Zorb")}, ""},
		{"letter against a digit", []MaskRule{ic("Secret", "Quux9a")}, "第 5 字节"},
		{"alias in a dir name, folded, is allowed", []MaskRule{ic("Abcd1", "Quux9")}, ""},
		// exact rules keep exact checks
		{"exact alias other casing is fine", []MaskRule{{Secret: "Acme", Alias: "Zorb"}}, ""},
		{"exact rules differing in case are fine", []MaskRule{{Secret: "Acme", Alias: "Wxyz"}, {Secret: "ACME", Alias: "Qqqq"}}, ""},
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
		if err != nil && (strings.Contains(strings.ToLower(err.Error()), "acme") || strings.Contains(err.Error(), "abcdef")) {
			t.Errorf("%s: error names the secret: %v", c.name, err)
		}
	}
}

// A drawn alias for an icase rule has letters exactly where the secret has them
func TestMaskICaseAutoAlias(t *testing.T) {
	sec := "Ab-1é_z9"
	for i := 0; i < 20; i++ {
		rules, err := PrepareMask(pathRoots(t.TempDir()), []MaskRule{{Secret: sec, ICase: true}})
		if err != nil {
			t.Fatal(err)
		}
		a := rules.Rules[0].Alias
		if len(a) != len(sec) || !rules.Rules[0].ICase {
			t.Fatalf("alias %q", a)
		}
		for k := 0; k < len(sec); k++ {
			if isASCIILetter(sec[k]) != isASCIILetter(a[k]) {
				t.Fatalf("alias %q misaligned at %d", a, k)
			}
		}
	}
}

const icaseFile = "x Acme y ACME z acme\n"

func icaseWS(t *testing.T) (*Server, *Workspace, *Token) {
	t.Helper()
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	if err := os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte(icaseFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.SetMask([]MaskRule{{Secret: "Acme", Alias: "Zorb", ICase: true}}); err != nil {
		t.Fatal(err)
	}
	return s, ws, tok
}

// icaseCall fails when any casing of the secret is in the reply bytes
func icaseCall(t *testing.T, s *Server, tok *Token, path, body string) (int, string, []string) {
	t.Helper()
	code, out, notes := agentCall(t, s, tok, path, body)
	if all := strings.ToLower(out + strings.Join(notes, "\n")); strings.Contains(all, "acme") {
		t.Fatalf("%s leaks a casing of the secret: %s %v", path, out, notes)
	}
	return code, out, notes
}

func TestMaskICaseAgent(t *testing.T) {
	s, ws, tok := icaseWS(t)
	disk := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(ws.Path, rel))
		return string(b)
	}
	view := "x Zorb y ZORB z zorb\n"
	code, body, _ := icaseCall(t, s, tok, "/v1/read?path=a.txt", "")
	var rr proto.ReadReply
	json.Unmarshal([]byte(body), &rr)
	if code != 200 || rr.Content != view || rr.Version != proto.Hash([]byte(view)) {
		t.Fatalf("read: %d %s", code, body)
	}
	_, body, _ = icaseCall(t, s, tok, "/v1/exec", execBody("cat a.txt; echo ZoRb"))
	var er proto.ExecReply
	json.Unmarshal([]byte(body), &er)
	if er.Stdout != view+"ZoRb\n" {
		t.Fatalf("exec: %s", body)
	}
	// a new file keeps the alias literally: secrets only exist where the owner put them
	if code, body, _ := icaseCall(t, s, tok, "/v1/write", `{"path":"b.txt","content":"k=ZORB v=zOrb\n","if_match":"new"}`); code != 200 || disk("b.txt") != "k=ZORB v=zOrb\n" {
		t.Fatalf("write: %d %s %q", code, body, disk("b.txt"))
	}
	patch := func(old, new string) (int, string) {
		b, _ := json.Marshal(proto.PatchReq{Path: "a.txt", IfMatch: proto.Hash([]byte(view)), Edits: []proto.Edit{{Op: "replace", Old: old, New: new}}})
		code, body, _ := icaseCall(t, s, tok, "/v1/patch", string(b))
		return code, body
	}
	// deleting one casing is refused even though other casings remain
	for _, e := range [][2]string{{"y ZORB ", "y "}, {"z zorb", "z"}, {"x Zorb", "x Acme"}} {
		if code, body := patch(e[0], e[1]); code != 403 || !strings.Contains(body, "脱敏规则 #1") {
			t.Fatalf("patch %q not refused: %d %s", e[0], code, body)
		}
		if disk("a.txt") != icaseFile {
			t.Fatalf("refused patch touched disk: %q", disk("a.txt"))
		}
	}
	// recasing an occurrence keeps the folded count and lands the new casing
	if code, body := patch("y ZORB ", "y zorB! "); code != 200 || disk("a.txt") != "x Acme y acmE! z acme\n" {
		t.Fatalf("recase patch: %d %s %q", code, body, disk("a.txt"))
	}
}

func TestMaskICaseCopyRoundTrip(t *testing.T) {
	s, ws, tok := icaseWS(t)
	_, body, _ := icaseCall(t, s, tok, "/v1/ws/pull?origin="+testCopy, "")
	var pr wsync.PullReply
	json.Unmarshal([]byte(body), &pr)
	var got string
	for _, o := range pr.Ops {
		if o.Path == "a.txt" {
			got = string(o.Data)
		}
	}
	if got != "x Zorb y ZORB z zorb\n" {
		t.Fatalf("pull: %q", got)
	}
	edited := got + "new ZORB\n"
	code, body, _ := icaseCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("a.txt", sha(got), edited)))
	if r := pushed(t, body); code != 200 || len(r) != 1 || r[0].Status != wsync.Applied || r[0].Hash != sha(edited) {
		t.Fatalf("push: %d %s", code, body)
	}
	want := icaseFile + "new ZORB\n" // a line the AI added keeps its alias literally
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "a.txt")); string(b) != want {
		t.Fatalf("disk after push: %q", b)
	}
	drop := strings.Replace(edited, " z zorb", "", 1)
	_, body, _ = icaseCall(t, s, tok, "/v1/ws/push", pushBody(writeOp("a.txt", sha(edited), drop)))
	if r := pushed(t, body); len(r) != 1 || r[0].Status != wsync.Refused {
		t.Fatalf("dropping push: %s", body)
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "a.txt")); string(b) != want {
		t.Fatalf("refused push touched disk: %q", b)
	}
}

// The panel API takes icase on both write routes and shows it back
func TestMaskICasePanelAPI(t *testing.T) {
	s, _, _ := pstackWS(t, false)
	quiesce(t, s)
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	h := s.AdminHandler(os.DirFS(t.TempDir()))
	call := func(method, path, body string) string {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Body.String()
	}
	if out := call("PUT", "/api/mask", `{"rules":[{"secret":"Acme-key","alias":"Zorb-qux","icase":true}]}`); !strings.Contains(out, `"icase":true`) {
		t.Fatalf("put: %s", out)
	}
	if out := call("POST", "/api/mask/rules", `{"secret":"Beta-key","alias":"Wxyz-abc"}`); !strings.Contains(out, `"icase":false`) {
		t.Fatalf("append exact: %s", out)
	}
	if out := call("POST", "/api/mask/rules", `{"secret":"BETA-KEY","alias":"Qrst-def","icase":true}`); !strings.Contains(out, `"ok":false`) {
		t.Fatalf("append folded duplicate: %s", out)
	}
	if r := s.Store.MaskRules(); len(r) != 2 || !r[0].ICase || r[1].ICase {
		t.Fatalf("stored: %+v", r)
	}
	// an empty alias on append gets a generated one of the same byte length
	if out := call("POST", "/api/mask/rules", `{"secret":"Gamma-secret-9"}`); !strings.Contains(out, `"ok":true`) {
		t.Fatalf("append auto alias: %s", out)
	}
	if r := s.Store.MaskRules(); len(r) != 3 || r[2].Alias == "" || len(r[2].Alias) != len(r[2].Secret) || r[2].Alias == r[2].Secret {
		t.Fatalf("auto alias: %+v", r)
	}
}
