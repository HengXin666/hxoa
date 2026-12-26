package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRemoteParts(t *testing.T) {
	out := "origin\thttps://github.com/HengXin666/hxoa.git (fetch)\n" +
		"origin\thttps://github.com/HengXin666/hxoa.git (push)\n" +
		"corp\tgit@gitlab.corp-example.net:team/sub/proj.git (fetch)\n" +
		"tok\thttps://bob:tok123456@github.com/acme/widget (fetch)\n" +
		"local\t/srv/git/x.git (fetch)\n" +
		"short\thttps://github.com/ab/cd.git (fetch)\n"
	got := remoteParts(out)
	want := []remotePart{{"HengXin666", "owner"}, {"hxoa", "repo"}, {"gitlab.corp-example.net", "host"}, {"team", "owner"},
		{"sub", "owner"}, {"proj", "repo"}, {"bob", "user"}, {"tok123456", "password"}, {"acme", "owner"}, {"widget", "repo"}}
	want = append([]remotePart{{"github.com", "host"}}, want...)
	if len(got) != len(want) {
		t.Fatalf("parts %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("part %d: %v want %v", i, got[i], want[i])
		}
	}
}

func TestWordAliasShape(t *testing.T) {
	for _, s := range []string{"HengXin666", "hxoa-assets", "a.b_c"} {
		a := wordAlias(s)
		if len(a) != len(s) {
			t.Fatalf("%s -> %s", s, a)
		}
		for i := range s {
			if isASCIILetter(s[i]) != isASCIILetter(a[i]) || (s[i] >= '0' && s[i] <= '9') != (a[i] >= '0' && a[i] <= '9') {
				t.Fatalf("%s -> %s: byte %d", s, a, i)
			}
			if !isASCIILetter(s[i]) && !(s[i] >= '0' && s[i] <= '9') && s[i] != a[i] {
				t.Fatalf("%s -> %s: punctuation moved", s, a)
			}
		}
	}
}

func TestProposeRemoteRules(t *testing.T) {
	// owner inside the repo name: the shorter one is kept, it hides both
	parts := []remotePart{{"HengXin666", "owner"}, {"HengXin666.github.io", "repo"}, {"hxoa", "repo"}, {"existing", "repo"}}
	existing := []MaskRule{{Secret: "existing", Alias: "zzzzzzzz"}}
	rules, views := proposeRemoteRules(existing, parts, "seed")
	if len(rules) != 2 || rules[0].Secret != "HengXin666" || rules[1].Secret != "hxoa" {
		t.Fatalf("rules %+v", rules)
	}
	if views[1].Skip == "" || views[3].Skip == "" || views[0].N != 1 || views[2].N != 2 {
		t.Fatalf("views %+v", views)
	}
	for _, r := range rules {
		if !r.ICase || len(r.Alias) != len(r.Secret) {
			t.Fatalf("rule %+v", r)
		}
	}
	if _, err := compileMask(append(existing, rules...)); err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if strings.Contains(v.Secret, "HengXin666") || strings.Contains(v.Secret, "hxoa") {
			t.Fatalf("a proposal shows a secret: %+v", v)
		}
	}
}

// The panel flow on a real repo: propose, save with confirmed aliases, and the
// agent sees the remote only in alias form
func TestMaskRemoteRoute(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	if out, err := exec.Command("git", "-C", ws.Path, "remote", "add", "origin", "https://github.com/HengXin666/hxoa.git").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	os.WriteFile(filepath.Join(ws.Path, "README.md"), []byte("clone https://github.com/hengxin666/HXOA.git\n"), 0o644)
	mux := http.NewServeMux()
	s.maskRemoteRoutes(mux)
	call := func(body string) map[string]any {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/mask/remote", strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return out
	}
	p := call(`{"workspace":"` + ws.ID + `"}`)
	props := p["proposal"].([]any)
	if len(props) != 3 || len(s.Store.MaskRules()) != 0 {
		t.Fatalf("proposal %v", p)
	}
	picked := map[string]string{}
	for _, x := range props {
		m := x.(map[string]any)
		picked[strconv.Itoa(int(m["n"].(float64)))] = m["alias"].(string)
	}
	picked["3"] = "qzwx" // the owner edits one
	ab, _ := json.Marshal(picked)
	saved := call(`{"workspace":"` + ws.ID + `","save":true,"key":"` + p["key"].(string) + `","aliases":` + string(ab) + `}`)
	if saved["added"].(float64) != 3 {
		t.Fatalf("save %v", saved)
	}
	all := s.Store.MaskRules()
	if len(all) != 3 || all[0].Secret != "github.com" || all[0].Alias != picked["1"] || !strings.HasPrefix(picked["1"], "git") {
		t.Fatalf("host rule %+v", all)
	}
	rules := all[1:]
	aliases := map[string]string{"1": picked["2"]}
	if len(rules) != 2 || rules[0].Secret != "HengXin666" || rules[0].Alias != aliases["1"] || rules[1].Alias != "qzwx" || !rules[1].ICase {
		t.Fatalf("rules %+v", rules)
	}
	// a stale key is refused
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/mask/remote", strings.NewReader(`{"workspace":"`+ws.ID+`","save":true,"key":"x"}`)))
	if w.Code != 409 {
		t.Fatalf("stale key: %d", w.Code)
	}
	if s.Store.GitKey(ws.ID) == nil {
		t.Fatal("saving did not turn on commit id fabrication")
	}
	_, body, _ := agentCall(t, s, tok, "/v1/read?path=README.md", "")
	low := strings.ToLower(body)
	if strings.Contains(low, "hengxin666") || strings.Contains(low, "hxoa.git") || !strings.Contains(body, "QZWX.git") {
		t.Fatalf("remote not hidden: %s", body)
	}
	if strings.Contains(low, "github.com") || !strings.Contains(body, all[0].Alias) {
		t.Fatalf("remote not hidden: %s", body)
	}
}
