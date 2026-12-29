package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/ghapp"
)

// fakeLimits is the remaining core and graphql calls each token has left, out of 5000
type fakeLimits struct {
	mu   sync.Mutex
	left map[string][2]int
}

func (f *fakeLimits) set(tok string, core, gql int) {
	f.mu.Lock()
	f.left[tok] = [2]int{core, gql}
	f.mu.Unlock()
}

// poolServer has an author App (token tok-author), a review App (tok-review), both installed on all of
// HengXin666's repos, and the owner's gh login (tok-owner)
func poolServer(t *testing.T) (*Server, *fakeLimits) {
	t.Helper()
	lim := &fakeLimits{left: map[string][2]int{}}
	reset := time.Now().Add(time.Hour).Unix()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/app/installations/"):
			tok := map[string]string{"7": "tok-author", "8": "tok-review"}[strings.Split(r.URL.Path, "/")[3]]
			fmt.Fprintf(w, `{"token":%q,"expires_at":%q,"repository_selection":"all"}`, tok, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case r.URL.Path == "/rate_limit":
			lim.mu.Lock()
			l, ok := lim.left[strings.TrimPrefix(r.Header.Get("Authorization"), "token ")]
			lim.mu.Unlock()
			if !ok {
				http.Error(w, "bad token", 401)
				return
			}
			fmt.Fprintf(w, `{"resources":{"core":{"limit":5000,"remaining":%d,"reset":%d},"graphql":{"limit":5000,"remaining":%d,"reset":%d}}}`, l[0], reset, l[1], reset)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gh.Close)
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	kp := filepath.Join(dir, "app.pem")
	os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
	for _, c := range []struct {
		role, slug string
		inst, bot  int64
	}{{"author", "hx-agent", 7, 9001}, {"review", "hx-review", 8, 9002}} {
		name, _ := ghapp.RoleFile(c.role)
		cfg := &ghapp.Config{AppID: 42, InstallationID: c.inst, KeyPath: kp, Account: "HengXin666", Slug: c.slug, BotID: c.bot, Coauthors: &[]string{}}
		if err := ghapp.Save(filepath.Join(dir, name), cfg); err != nil {
			t.Fatal(err)
		}
	}
	old := ghOwnerToken
	t.Cleanup(func() { ghOwnerToken = old })
	ghOwnerToken = func(context.Context) (string, error) { return "tok-owner", nil }
	s := &Server{Store: store}
	s.ghAppSource().Client.API = gh.URL
	for _, tok := range []string{"tok-author", "tok-review", "tok-owner"} {
		lim.set(tok, 5000, 5000)
	}
	return s, lim
}

// settle reads every member's limits now, so a pick sees them
func settle(t *testing.T, s *Server) {
	t.Helper()
	s.refreshPool(context.Background(), s.poolMembers(s.ghApps(context.Background())), true)
}

func tokenOf(r *ghAppRun) string {
	if r == nil {
		return "owner-login"
	}
	return r.token
}

func TestWritesKeepTheirRole(t *testing.T) {
	s, lim := poolServer(t)
	lim.set("tok-author", 10, 10) // a nearly spent author still writes: writes never move
	settle(t, s)
	for cmd, want := range map[string]string{
		"git commit -qm x && git push":                "tok-author",
		"gh pr create --fill":                         "tok-author",
		"gh pr review 3 --approve":                    "tok-review",
		"gh api repos/a/b/pulls/3/comments -f body=x": "tok-review",
	} {
		if got := tokenOf(s.ghAppRunFor(t.TempDir(), cmd, "")); got != want {
			t.Errorf("%s -> %s, want %s", cmd, got, want)
		}
	}
	if got := tokenOf(s.ghAppRunFor(t.TempDir(), "gh pr create --fill", "review")); got != "tok-review" {
		t.Errorf("--gh-role review wins over the command line: %s", got)
	}
	if r := s.ghAppRunFor(t.TempDir(), "gh pr review 3 --approve", ""); r.cfg.BotName() != "hx-review[bot]" {
		t.Errorf("a review acts as the review bot: %s", r.cfg.BotName())
	}
}

func TestReviewFallsBackToAuthor(t *testing.T) {
	s, _ := poolServer(t)
	name, _ := ghapp.RoleFile("review")
	os.Remove(filepath.Join(s.Store.DataDir(), name))
	if got := tokenOf(s.ghAppRunFor(t.TempDir(), "gh pr review 3 --approve", "")); got != "tok-author" {
		t.Fatalf("no review App: the author reviews, got %s", got)
	}
	if got := tokenOf(s.ghAppRunFor(t.TempDir(), "gh pr view 3", "triage")); got != "tok-author" {
		t.Fatalf("an unknown role is the author's, got %s", got)
	}
}

func TestReadsGoToTheLeastLoaded(t *testing.T) {
	s, lim := poolServer(t)
	lim.set("tok-author", 1000, 4900)
	lim.set("tok-review", 3000, 1000)
	lim.set("tok-owner", 4500, 4500) // 500 used of a usable 4000: 12.5%, the least
	settle(t, s)
	read := func(cmd string) string { return tokenOf(s.ghAppRunFor(t.TempDir(), cmd, "")) }
	if got := read("gh run list"); got != "owner-login" {
		t.Fatalf("core: the owner is least loaded and runs on its own login, got %s", got)
	}
	if got := read("gh pr checks 3"); got != "tok-author" {
		t.Fatalf("graphql is counted apart: the author used 100 of it, got %s", got)
	}
	lim.set("tok-owner", 1100, 4500) // 3900 of a usable 4000: 97.5%
	lim.set("tok-review", 4000, 1000)
	settle(t, s)
	if got := read("gh api repos/a/b/pulls"); got != "tok-review" {
		t.Fatalf("core: review 20%% beats author 80%% and owner 97.5%%, got %s", got)
	}
	lim.set("tok-author", 0, 0)
	lim.set("tok-review", 0, 0)
	lim.set("tok-owner", 1000, 1000) // inside the owner's reserve
	settle(t, s)
	if got := read("gh run list"); got != "tok-author" {
		t.Fatalf("a spent pool falls back to the author rather than the owner's reserve, got %s", got)
	}
}

func TestPoolConfigWeightsAndOwnerOptOut(t *testing.T) {
	s, lim := poolServer(t)
	lim.set("tok-author", 4000, 5000)
	lim.set("tok-review", 3000, 5000)
	settle(t, s)
	if err := ghapp.SavePool(s.Store.DataDir(), &ghapp.Pool{NoOwner: true, Weights: map[string]float64{"app:hx-review": 3}}); err != nil {
		t.Fatal(err)
	}
	if got := tokenOf(s.ghAppRunFor(t.TempDir(), "gh run list", "")); got != "tok-author" {
		t.Fatalf("review 40%% weighs 120%% against the author's 20%%; the owner is out: %s", got)
	}
	names := []string{}
	for _, r := range s.ghApp.pool.Rows() {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "app:hx-agent,app:hx-review" {
		t.Fatalf("pool members: %v", names)
	}
}

func TestBackgroundReadsUseThePool(t *testing.T) {
	s, lim := poolServer(t)
	lim.set("tok-author", 100, 100)
	lim.set("tok-owner", 100, 100)
	settle(t, s)
	env := strings.Join(s.ghReadEnv([]string{"pr", "view", "3", "-R", "HengXin666/hxoa", "--json", "state"}), " ")
	if !strings.Contains(env, "GH_TOKEN=tok-review") {
		t.Fatalf("a background read of a named repo goes to the least loaded App: %q", env)
	}
	if env := s.ghReadEnv([]string{"api", "graphql", "-f", "query=query { viewer { login } }"}); env != nil {
		t.Fatalf("a read with no repository stays the owner's: %v", env)
	}
	if env := s.ghReadEnv([]string{"pr", "comment", "3", "-R", "a/b", "-b", "x"}); env != nil {
		t.Fatalf("a background write stays the owner's: %v", env)
	}
	if o, n, ok := repoOfArgs([]string{"api", "repos/a/b/actions/runs?per_page=5"}); !ok || o != "a" || n != "b" {
		t.Fatalf("repos path: %s %s %v", o, n, ok)
	}
}

func TestPanelShowsRolesAndPool(t *testing.T) {
	s, lim := poolServer(t)
	lim.set("tok-review", 1234, 4321)
	h := panelOf(t, s)
	v, raw := ghAppCall(t, h, "GET")
	if len(v.Roles) != 1 || v.Roles[0].Role != "review" || v.Roles[0].App == nil || v.Roles[0].App.Bot != "hx-review[bot]" || !v.Roles[0].OK {
		t.Fatalf("roles: %+v", v.Roles)
	}
	if len(v.Pool) != 3 || v.Pool[1].Name != "app:hx-review" || v.Pool[1].Usage["core"].Remaining != 1234 || v.Pool[1].Usage["graphql"].Remaining != 4321 {
		t.Fatalf("pool: %+v", v.Pool)
	}
	if v.Pool[2].Name != "owner" || v.Pool[2].Reserve != 0.2 || strings.Join(v.Pool[0].Roles, ",") != "author" {
		t.Fatalf("owner row and roles: %+v", v.Pool)
	}
	for _, tok := range []string{"tok-author", "tok-review", "tok-owner"} {
		if strings.Contains(raw, tok) {
			t.Fatalf("the panel never gets a token: %s", raw)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/gh-app?role=review", nil))
	if w.Code != 200 {
		t.Fatalf("delete review: %d %s", w.Code, w.Body)
	}
	if v, _ := ghAppCall(t, h, "GET"); len(v.Roles) != 0 || !v.Configured {
		t.Fatalf("only the review App is gone: %+v", v)
	}
}
