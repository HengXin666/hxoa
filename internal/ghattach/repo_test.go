package ghattach

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// fakeGit plays the REST endpoints viaRepo uses: repository, user, blobs,
// trees, commits and refs. Missing repositories start empty.
type fakeGit struct {
	mu      sync.Mutex
	repos   map[string]bool
	private bool
	tip     string
	n       int
	blobs   map[string][]byte
	trees   map[string]map[string]string
	commits map[string]string
	race    int // ref updates to refuse with 422 first
	created string
	comment string
}

func newFakeGit(t *testing.T) (*fakeGit, *httptest.Server) {
	g := &fakeGit{repos: map[string]bool{}, blobs: map[string][]byte{}, trees: map[string]map[string]string{"t0": {}}, commits: map[string]string{"c0": "t0"}, tip: "c0"}
	srv := httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(srv.Close)
	return g, srv
}

func (g *fakeGit) id(p string) string { g.n++; return fmt.Sprintf("%s%d", p, g.n) }

func (g *fakeGit) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, `{"message":"Bad credentials"}`, 401)
		return
	}
	var in map[string]any
	json.NewDecoder(r.Body).Decode(&in)
	out := func(v any) { json.NewEncoder(w).Encode(v) }
	p := strings.TrimPrefix(r.URL.Path, "/api")
	switch {
	case r.Method == "GET" && p == "/user":
		out(map[string]string{"login": "octo"})
	case r.Method == "POST" && p == "/user/repos":
		g.created = in["name"].(string)
		g.repos["octo/"+g.created] = true
		out(map[string]any{"default_branch": "main"})
	case r.Method == "GET" && strings.Count(p, "/") == 3 && strings.HasPrefix(p, "/repos/"):
		if !g.repos[strings.TrimPrefix(p, "/repos/")] {
			http.Error(w, `{"message":"Not Found"}`, 404)
			return
		}
		out(map[string]any{"default_branch": "main", "private": g.private})
	case r.Method == "POST" && strings.HasSuffix(p, "/git/blobs"):
		b, _ := base64.StdEncoding.DecodeString(in["content"].(string))
		id := g.id("b")
		g.blobs[id] = b
		out(map[string]string{"sha": id})
	case r.Method == "GET" && strings.HasSuffix(p, "/git/ref/heads/main"):
		out(map[string]any{"object": map[string]string{"sha": g.tip}})
	case r.Method == "GET" && strings.Contains(p, "/git/commits/"):
		out(map[string]any{"tree": map[string]string{"sha": g.commits[p[strings.LastIndex(p, "/")+1:]]}})
	case r.Method == "POST" && strings.HasSuffix(p, "/git/trees"):
		t := map[string]string{}
		for k, v := range g.trees[in["base_tree"].(string)] {
			t[k] = v
		}
		for _, e := range in["tree"].([]any) {
			m := e.(map[string]any)
			t[m["path"].(string)] = m["sha"].(string)
		}
		id := g.id("t")
		g.trees[id] = t
		out(map[string]string{"sha": id})
	case r.Method == "POST" && strings.HasSuffix(p, "/git/commits"):
		id := g.id("c")
		g.commits[id] = in["tree"].(string)
		out(map[string]string{"sha": id})
	case r.Method == "PATCH" && strings.HasSuffix(p, "/git/refs/heads/main"):
		if g.race > 0 {
			g.race--
			g.tip = g.id("c")
			g.commits[g.tip] = "t0"
			http.Error(w, `{"message":"Update is not a fast forward"}`, 422)
			return
		}
		g.tip = in["sha"].(string)
		out(map[string]string{})
	case r.Method == "POST" && p == "/repos/o/r/issues/5/comments":
		g.comment = in["body"].(string)
		out(map[string]string{"html_url": "https://github.com/o/r/issues/5#c1"})
	default:
		http.NotFound(w, r)
	}
}

func repoOpts(srv *httptest.Server, body string) Options {
	return Options{Repo: "o/r", Issue: 5, Body: body, API: srv.URL + "/api", Raw: "https://raw.example",
		Assets: "octo/hxoa-assets", Token: func() string { return "tok" },
		Files: []File{{"流程 图.svg", []byte("<svg/>")}, {"b.png", []byte("PNG")}}}
}

var pinned = regexp.MustCompile(`^https://raw\.example/octo/hxoa-assets/c[0-9]+/o/r/\d{4}-\d{2}/[0-9a-f]{8}-[A-Za-z0-9._-]+\.(svg|png)$`)

func TestRepoCreatesAssetsAndPinsLinks(t *testing.T) {
	g, srv := newFakeGit(t)
	res, err := Attach(context.Background(), repoOpts(srv, ""))
	if err != nil {
		t.Fatal(err)
	}
	if g.created != "hxoa-assets" {
		t.Fatalf("assets repo not created: %q", g.created)
	}
	if res.Browser != ModeRepo || res.Profile != "octo/hxoa-assets" || len(res.Uploads) != 2 {
		t.Fatalf("result %+v", res)
	}
	for _, u := range res.Uploads {
		if !pinned.MatchString(u.URL) || !strings.Contains(u.URL, "/"+g.tip+"/") {
			t.Fatalf("link not pinned to the new commit %s: %s", g.tip, u.URL)
		}
	}
	if res.Uploads[0].Name != "流程 图.svg" || !strings.HasSuffix(res.Uploads[0].URL, "-file.svg") {
		t.Fatalf("name kept for alt, path made safe: %+v", res.Uploads[0])
	}
	if len(g.trees[g.commits[g.tip]]) != 2 {
		t.Fatalf("both files in one commit: %v", g.trees[g.commits[g.tip]])
	}
}

func TestRepoRetriesRacingRefAndComments(t *testing.T) {
	g, srv := newFakeGit(t)
	g.repos["octo/hxoa-assets"] = true
	g.race = 2
	res, err := Attach(context.Background(), repoOpts(srv, "图: {{流程 图.svg}}"))
	if err != nil {
		t.Fatal(err)
	}
	if res.CommentURL == "" || !strings.Contains(g.comment, "![流程 图.svg](https://raw.example/octo/hxoa-assets/") {
		t.Fatalf("comment %q", g.comment)
	}
}

func TestRepoRefusesPrivateAndNoToken(t *testing.T) {
	g, srv := newFakeGit(t)
	g.repos["octo/hxoa-assets"] = true
	g.private = true
	if _, err := Attach(context.Background(), repoOpts(srv, "")); err == nil || !strings.Contains(err.Error(), "私有") {
		t.Fatalf("private assets repo must be refused, got %v", err)
	}
	o := repoOpts(srv, "")
	o.Token = func() string { return "" }
	if _, err := Attach(context.Background(), o); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("missing token must say how to fix, got %v", err)
	}
}

func TestAssetsRepoDefault(t *testing.T) {
	t.Setenv("HXOA_ATTACH_REPO", "")
	if got := AssetsRepo("HengXin666/HX-AIOA"); got != "HengXin666/hxoa-assets" {
		t.Fatal(got)
	}
	t.Setenv("HXOA_ATTACH_REPO", "team/pics")
	if got := AssetsRepo("HengXin666/HX-AIOA"); got != "team/pics" {
		t.Fatal(got)
	}
}

func TestRepoTokenForWinsPerRepo(t *testing.T) {
	g, srv := newFakeGit(t)
	g.repos["octo/hxoa-assets"] = true
	o := repoOpts(srv, "")
	o.Token = func() string { return "owner" }
	o.TokenFor = func(repo string) string {
		if repo == "octo/hxoa-assets" {
			return "tok"
		}
		return ""
	}
	if _, err := Attach(context.Background(), o); err != nil {
		t.Fatalf("the assets repo's own token should upload: %v", err)
	}
	o.Body = "{{b.png}}"
	if _, err := Attach(context.Background(), o); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("a repo TokenFor does not cover falls back to Token: %v", err)
	}
}
