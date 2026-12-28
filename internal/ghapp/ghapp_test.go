package ghapp

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeGitHub answers the App endpoints and checks every JWT against pub
type fakeGitHub struct {
	pub       *rsa.PublicKey
	now       func() time.Time
	selection string
	repos     []string
	tokens    atomic.Int32
	down      atomic.Bool
}

func (f *fakeGitHub) jwtOK(t *testing.T, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 {
		return false
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(f.pub, crypto.SHA256, sum[:], sig) != nil {
		t.Errorf("JWT signature does not verify")
		return false
	}
	body, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iat, Exp int64
		Iss      string
	}
	json.Unmarshal(body, &c)
	now := f.now().Unix()
	if c.Iss != "42" || c.Iat > now || c.Exp <= now || c.Exp-c.Iat > 600 {
		t.Errorf("bad claims %+v", c)
		return false
	}
	return true
}

func (f *fakeGitHub) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case f.down.Load():
			http.Error(w, `{"message":"down"}`, 502)
		case r.URL.Path == "/app/installations/7/access_tokens" && r.Method == "POST":
			if !f.jwtOK(t, r) {
				http.Error(w, `{"message":"bad jwt"}`, 401)
				return
			}
			n := f.tokens.Add(1)
			fmt.Fprintf(w, `{"token":"ghs_tok%d","expires_at":%q,"repository_selection":%q}`, n,
				f.now().Add(time.Hour).UTC().Format(time.RFC3339), f.selection)
		case r.URL.Path == "/installation/repositories":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "token ghs_tok") {
				http.Error(w, `{"message":"no token"}`, 401)
				return
			}
			var l []map[string]string
			if r.URL.Query().Get("page") == "1" {
				for _, n := range f.repos {
					l = append(l, map[string]string{"full_name": n})
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"repositories": l})
		case r.URL.Path == "/app":
			if f.jwtOK(t, r) {
				fmt.Fprint(w, `{"id":42,"slug":"hx-agent"}`)
			}
		case r.URL.Path == "/app/installations":
			if f.jwtOK(t, r) {
				fmt.Fprint(w, `[{"id":7,"account":{"login":"HengXin666"},"repository_selection":"all"}]`)
			}
		case r.URL.Path == "/users/hx-agent[bot]":
			fmt.Fprint(w, `{"id":9001}`)
		default:
			http.NotFound(w, r)
		}
	})
}

// newApp writes a key and a config into a temp dir and starts a fake GitHub
func newApp(t *testing.T, selection string, repos ...string) (*Source, *fakeGitHub, *time.Time) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	kp := filepath.Join(dir, "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(kp, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	f := &fakeGitHub{pub: &key.PublicKey, now: clock, selection: selection, repos: repos}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	path := filepath.Join(dir, FileName)
	cfg := &Config{AppID: 42, InstallationID: 7, KeyPath: kp, Account: "HengXin666", Slug: "hx-agent", BotID: 9001}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	return &Source{Path: path, Client: &Client{API: srv.URL, Now: clock}}, f, &now
}

func TestNoConfigMeansNoApp(t *testing.T) {
	s := &Source{Path: filepath.Join(t.TempDir(), FileName), Client: &Client{}}
	cfg, tok, err := s.Get(context.Background())
	if cfg != nil || tok != nil || err != nil {
		t.Fatalf("got %v %v %v", cfg, tok, err)
	}
}

func TestTokenReusedUntilLessThanFreshLeft(t *testing.T) {
	s, f, now := newApp(t, "all")
	ctx := context.Background()
	_, a, err := s.Get(ctx)
	if err != nil || a.Value != "ghs_tok1" {
		t.Fatalf("first: %v %v", a, err)
	}
	*now = now.Add(24 * time.Minute)
	if _, b, _ := s.Get(ctx); b.Value != "ghs_tok1" {
		t.Fatalf("36 minutes left should reuse, got %s", b.Value)
	}
	*now = now.Add(2 * time.Minute)
	if _, c, _ := s.Get(ctx); c.Value != "ghs_tok2" {
		t.Fatalf("34 minutes left should refresh, got %s", c.Value)
	}
	if n := f.tokens.Load(); n != 2 {
		t.Fatalf("token requests = %d, want 2", n)
	}
}

func TestAllCoversOnlyTheAccount(t *testing.T) {
	s, _, _ := newApp(t, "all")
	_, tok, err := s.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !tok.Covers("hengxin666", "hxoa") || tok.Covers("someone", "hxoa") {
		t.Fatalf("all selection covers the wrong repos")
	}
}

func TestSelectedCoversListedRepos(t *testing.T) {
	s, _, _ := newApp(t, "selected", "HengXin666/hxoa")
	_, tok, err := s.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !tok.Covers("HengXin666", "HXOA") || tok.Covers("HengXin666", "other") {
		t.Fatalf("selected covers the wrong repos: %v", tok.Repos)
	}
}

func TestFailureKeepsLiveTokenAndBacksOff(t *testing.T) {
	s, f, now := newApp(t, "all")
	ctx := context.Background()
	s.Get(ctx)
	f.down.Store(true)
	*now = now.Add(30 * time.Minute)
	_, tok, err := s.Get(ctx)
	if err == nil || tok == nil || tok.Value != "ghs_tok1" {
		t.Fatalf("want old token with error, got %v %v", tok, err)
	}
	f.down.Store(false)
	*now = now.Add(10 * time.Second)
	if _, _, err := s.Get(ctx); err == nil {
		t.Fatalf("within a minute of a failure no new request is made")
	}
	*now = now.Add(time.Minute)
	if _, tok, err := s.Get(ctx); err != nil || tok.Value != "ghs_tok2" {
		t.Fatalf("after the back-off: %v %v", tok, err)
	}
}

func TestConfigChangeDropsToken(t *testing.T) {
	s, f, _ := newApp(t, "all")
	ctx := context.Background()
	cfg, _, _ := s.Get(ctx)
	cfg2 := *cfg
	cfg2.Account = "HengXin666 "
	time.Sleep(10 * time.Millisecond)
	if err := Save(s.Path, &cfg2); err != nil {
		t.Fatal(err)
	}
	s.Get(ctx)
	if n := f.tokens.Load(); n != 2 {
		t.Fatalf("a changed config takes a new token, requests = %d", n)
	}
	os.Remove(s.Path)
	if cfg, tok, err := s.Get(ctx); cfg != nil || tok != nil || err != nil {
		t.Fatalf("removed config should turn the App off")
	}
}

func TestBotIdentity(t *testing.T) {
	c := &Config{Slug: "hx-agent", BotID: 9001}
	if c.BotName() != "hx-agent[bot]" || c.BotEmail() != "9001+hx-agent[bot]@users.noreply.github.com" {
		t.Fatalf("%s %s", c.BotName(), c.BotEmail())
	}
}
