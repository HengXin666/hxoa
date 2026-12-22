package server

import (
	"bytes"
	"math/rand"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Random files (natural aliases included) and random edits made on the alias
// view, written back through the three-way restore and the write guard: a
// write either lands exactly what the AI sent (Out(disk) == sent) with every
// secret kept and none created, or is refused with the file byte-identical
func TestMaskWriteProperty(t *testing.T) {
	m := mustMask(t, MaskRule{Secret: maskS1, Alias: maskA1}, MaskRule{Secret: maskS2, Alias: maskA2}, MaskRule{Secret: "AAA", Alias: "QQQ"})
	bits := []string{"a", "b", "G", "Q", "A", "\n", " ", "=", maskS1, maskS2, "AAA", "XX-fake", "G\"G", maskA1, "QQQ", maskA2}
	edits := []string{"", "z", "G", "Q", "QQ", "\n", maskA1, maskA2, "QQQ", maskA1[:5], maskS1}
	maskWriteProperty(t, m, 79, bits, edits)
}

// The same property with an icase rule beside exact ones: occurrences of the
// secret and the alias come in mixed casings, and the folded count must hold
func TestMaskWritePropertyICase(t *testing.T) {
	m := mustMask(t, MaskRule{Secret: maskS1, Alias: maskA1}, MaskRule{Secret: "Acme-7", Alias: "Zorb-4", ICase: true}, MaskRule{Secret: "BBB", Alias: "QQQ"})
	bits := []string{"a", "c", "Z", "z", "-", "7", "\n", " ", maskS1, "BBB", "Acme-7", "ACME-7", "acme-7", "aCmE-7", "Acm", "e-7", "zorb-4", "QQQ"}
	edits := []string{"", "z", "Z", "Q", "\n", "-4", maskA1, "QQQ", "Zorb-4", "ZORB-4", "zorb-4", "zOrB-4", "ZoR", "acme-7", "ACME-7"}
	maskWriteProperty(t, m, 81, bits, edits)
}

func maskWriteProperty(t *testing.T, m *maskSet, seed int64, bits, edits []string) {
	t.Helper()
	root := t.TempDir()
	abs := filepath.Join(root, "f.txt")
	rng := rand.New(rand.NewSource(seed))
	gen := func(n int, from []string) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString(from[rng.Intn(len(from))])
		}
		return b.String()
	}
	in := (&reqCtx{mask: m}).restorer()
	aliasCounts := func(b []byte) []int {
		n := make([]int, len(m.rules))
		for k, p := range m.in.from {
			n[k] = p.count(b)
		}
		return n
	}
	allowed, refused, natural := 0, 0, 0
	for i := 0; i < 3000; i++ {
		old := gen(rng.Intn(12), bits)
		os.WriteFile(abs, []byte(old), 0o644)
		view := m.OutS(old)
		a := rng.Intn(len(view) + 1)
		b := a + rng.Intn(len(view)-a+1)
		edited := view[:a] + gen(rng.Intn(3), edits) + view[b:]
		backedUp := false
		g := func(_ string, o []byte, ex bool, d []byte, rm bool) error {
			return m.guard(o, ex, d, rm, func() error { backedUp = true; return nil })
		}
		whole := rng.Intn(2) == 0
		var err error
		if whole {
			_, err = doWriteR(root, &proto.WriteReq{Path: "f.txt", Content: edited, IfMatch: "*"}, g, m.Out, in)
		} else {
			_, err = doPatchM(root, &proto.PatchReq{Path: "f.txt", IfMatch: proto.Hash([]byte(view)),
				Edits: []proto.Edit{{Op: "lines", Start: 1, End: len(splitLinesN(old)), Lines: splitLinesN(edited)}}}, g, m.Out, m)
		}
		disk, _ := os.ReadFile(abs)
		if err != nil {
			refused++
			if string(disk) != old || backedUp {
				t.Fatalf("refused edit changed the file or backed up: %q -> %q", old, disk)
			}
			continue
		}
		allowed++
		if m.aliasIn([]byte(old)) >= 0 {
			natural++
		}
		oc, dc := m.counts([]byte(old)), m.counts(disk)
		for k := range oc {
			if dc[k] != oc[k] {
				t.Fatalf("secret #%d count %d -> %d: %q -> %q (sent %q)", k+1, oc[k], dc[k], old, disk, edited)
			}
		}
		if whole && m.OutS(string(disk)) != edited {
			t.Fatalf("landed %q, AI sent %q", m.OutS(string(disk)), edited)
		}
		// the natural aliases on disk are exactly the AI's aliases minus the secrets:
		// none appears or vanishes except where the AI wrote it
		if whole && m.in.overlapping([]byte(edited)) < 0 {
			ac, ec := aliasCounts(disk), aliasCounts([]byte(edited))
			for k := range ac {
				if ac[k] != ec[k]-dc[k] {
					t.Fatalf("natural alias #%d: %d on disk, sent %d with %d secrets: %q -> %q (sent %q)", k+1, ac[k], ec[k], dc[k], old, disk, edited)
				}
			}
		}
		if backedUp != (m.secretIn([]byte(old)) >= 0 && !bytes.Equal(disk, []byte(old))) {
			t.Fatalf("backup %v for %q -> %q", backedUp, old, disk)
		}
	}
	if allowed < 100 || refused < 100 || natural < 50 {
		t.Fatalf("property did not exercise every side: %d allowed, %d refused, %d with natural aliases", allowed, refused, natural)
	}
}

func splitLinesN(s string) []string {
	l, _ := splitLines([]byte(s))
	return l
}

// Stored rules that no longer validate shut the workspace instead of leaking
func TestMaskFailsClosed(t *testing.T) {
	s, _, tok := pstackWS(t, false)
	quiesce(t, s)
	s.Store.mu.Lock()
	s.Store.loadMasksLocked([]MaskRule{{Secret: maskS1, Alias: "short"}}, nil)
	s.Store.mu.Unlock()
	code, body, _ := agentCall(t, s, tok, "/v1/read?path=x", "")
	if code != 403 || !strings.Contains(body, "脱敏规则无效") || strings.Contains(body, maskS1) {
		t.Fatalf("invalid set: %d %s", code, body)
	}
}

// The panel API is global, shows rules masked, checks aliases against every
// workspace, and is reachable neither through remote admin nor by an agent
func TestMaskPanelAPI(t *testing.T) {
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	os.WriteFile(filepath.Join(ws.Path, "a.txt"), []byte("k="+maskS1), 0o644)
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "b.txt"), []byte("ALIAS2"), 0o644)
	if _, err := s.Store.AddWorkspace("other", other, false, false); err != nil {
		t.Fatal(err)
	}
	s.Auth, _ = NewAuth(t.TempDir(), AuthNone, "", true)
	h := s.AdminHandler(os.DirFS(t.TempDir()))
	call := func(method, path, body string) string {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), maskS1) {
			t.Fatalf("%s %s shows the secret: %s", method, path, w.Body.String())
		}
		return w.Body.String()
	}
	base := "/api/mask"
	if out := call("POST", base+"/check", `{"rules":[{"secret":"`+maskS1+`","alias":"k=sk-"}]}`); !strings.Contains(out, `"valid":false`) {
		t.Fatalf("check: %s", out)
	}
	// an alias found in another workspace is allowed and listed where it is
	if out := call("POST", base+"/check", `{"rules":[{"secret":"secret","alias":"ALIAS2"}]}`); !strings.Contains(out, `"valid":true`) ||
		!strings.Contains(out, `"workspace":"other","path":"b.txt","line":1`) || !strings.Contains(out, `"found_partial":false`) {
		t.Fatalf("check across workspaces: %s", out)
	}
	if out := call("PUT", base, `{"rules":[{"secret":"`+maskS1+`","alias":"`+maskA1+`"},{"secret":"zzzzz"}]}`); !strings.Contains(out, maskA1) || !strings.Contains(out, "s…0 (18 字节)") {
		t.Fatalf("put: %s", out)
	}
	if out := call("DELETE", base+"/rules/2", ""); strings.Count(out, `"n":`) != 1 {
		t.Fatalf("delete: %s", out)
	}
	if out := call("POST", base+"/rules", `{"secret":"yyyyyy","alias":"YYYYYY"}`); strings.Count(out, `"n":`) != 2 {
		t.Fatalf("append: %s", out)
	}
	if out := call("GET", base, ""); !strings.Contains(out, maskA1) || !strings.Contains(out, "YYYYYY") {
		t.Fatalf("get: %s", out)
	}
	admin, _, _ := s.Store.AddAdminToken("ops")
	for _, p := range []string{"/v1/admin/mask", "/v1/admin/api/mask", "/v1/admin/workspaces/" + ws.ID + "/mask"} {
		r := httptest.NewRequest("GET", p, nil)
		r.Header.Set("Authorization", "Bearer "+admin)
		w := httptest.NewRecorder()
		s.AgentHandler().ServeHTTP(w, r)
		if w.Code == 200 || strings.Contains(w.Body.String(), maskA1) {
			t.Fatalf("remote admin reached the rules at %s: %d %s", p, w.Code, w.Body.String())
		}
	}
	for _, p := range []string{"/api/mask", "/v1/mask", "/v1/api/mask"} {
		r := httptest.NewRequest("GET", p, nil)
		r.Header.Set("Authorization", "Bearer "+tok.Secret)
		w := httptest.NewRecorder()
		s.AgentHandler().ServeHTTP(w, r)
		if w.Code == 200 || strings.Contains(w.Body.String(), maskA1) || strings.Contains(w.Body.String(), "YYYYYY") {
			t.Fatalf("agent reached the rules at %s: %d %s", p, w.Code, w.Body.String())
		}
	}
}
