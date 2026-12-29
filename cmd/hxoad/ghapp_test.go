package main

import (
	"bytes"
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
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/ghapp"
)

// fakeApp answers the calls gh-app set makes; installs lists the installations
func fakeApp(t *testing.T, installs string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/app" && strings.HasPrefix(auth, "Bearer "):
			fmt.Fprint(w, `{"id":42,"slug":"hx-agent"}`)
		case r.URL.Path == "/app/installations" && strings.HasPrefix(auth, "Bearer "):
			fmt.Fprint(w, installs)
		case r.URL.Path == "/app/installations/7/access_tokens" && strings.HasPrefix(auth, "Bearer "):
			fmt.Fprintf(w, `{"token":"ghs_secret123","expires_at":%q,"repository_selection":"all"}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case r.URL.Path == "/users/hx-agent[bot]" && auth == "token ghs_secret123":
			fmt.Fprint(w, `{"id":9001}`)
		default:
			http.Error(w, `{"message":"Not Found"}`, 404)
		}
	}))
	t.Cleanup(srv.Close)
	ghAPI = srv.URL
	t.Cleanup(func() { ghAPI = "" })
}

func writeKey(t *testing.T, dir string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "app.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestGhAppSetWritesConfig(t *testing.T) {
	fakeApp(t, `[{"id":7,"account":{"login":"HengXin666"},"repository_selection":"all"}]`)
	data := t.TempDir()
	key := writeKey(t, t.TempDir())
	var out bytes.Buffer
	if code := ghAppCLI([]string{"set", "--data", data, "--app-id", "42", "--key", key}, &out); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
	if strings.Contains(out.String(), "ghs_secret123") {
		t.Fatalf("set printed the token:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "hx-agent[bot] <9001+hx-agent[bot]@users.noreply.github.com>") {
		t.Fatalf("set should show the bot identity:\n%s", out.String())
	}
	path := filepath.Join(data, ghapp.FileName)
	cfg, err := ghapp.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := ghapp.Config{AppID: 42, InstallationID: 7, KeyPath: key, Account: "HengXin666", Slug: "hx-agent", BotID: 9001}
	if *cfg != want {
		t.Fatalf("config %+v, want %+v", *cfg, want)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v", st.Mode())
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "ghs_") || strings.Contains(string(raw), "PRIVATE KEY") {
		t.Fatalf("config holds a secret:\n%s", raw)
	}
	out.Reset()
	if code := ghAppCLI([]string{"off", "--data", data}, &out); code != 0 {
		t.Fatalf("off exit %d", code)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("off should remove the config")
	}
}

func TestGhAppSetAsksWhichInstallation(t *testing.T) {
	fakeApp(t, `[{"id":7,"account":{"login":"HengXin666"}},{"id":8,"account":{"login":"some-org"}}]`)
	data := t.TempDir()
	key := writeKey(t, t.TempDir())
	var out bytes.Buffer
	if code := ghAppCLI([]string{"set", "--data", data, "--app-id", "42", "--key", key}, &out); code != 1 || !strings.Contains(out.String(), "--installation") {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
	out.Reset()
	if code := ghAppCLI([]string{"set", "--data", data, "--app-id", "42", "--key", key, "--installation", "7"}, &out); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
}

func TestGhAppStatusWithoutConfig(t *testing.T) {
	var out bytes.Buffer
	if code := ghAppCLI([]string{"status", "--data", t.TempDir()}, &out); code != 0 || !strings.Contains(out.String(), "没配置") {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
}

func TestGhAppCoauthor(t *testing.T) {
	fakeApp(t, `[{"id":7,"account":{"login":"HengXin666"},"repository_selection":"all"}]`)
	data := t.TempDir()
	key := writeKey(t, t.TempDir())
	var out bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		return ghAppCLI(append([]string{"coauthor", "--data", data}, args...), &out)
	}
	if code := ghAppCLI([]string{"set", "--data", data, "--app-id", "42", "--key", key}, &out); code != 0 || !strings.Contains(out.String(), "默认") {
		t.Fatalf("set shows the default co-author: %d\n%s", code, out.String())
	}
	path := filepath.Join(data, ghapp.FileName)
	if code := run("A <a@b.c>", "B <b@c.d>"); code != 0 || !strings.Contains(out.String(), "A <a@b.c>, B <b@c.d>") {
		t.Fatalf("set two: %d\n%s", code, out.String())
	}
	if code := ghAppCLI([]string{"set", "--data", data, "--app-id", "42", "--key", key}, &out); code != 0 {
		t.Fatal(out.String())
	}
	if cfg, _ := ghapp.Load(path); cfg.Coauthors == nil || len(*cfg.Coauthors) != 2 {
		t.Fatalf("re-running set keeps the co-authors: %+v", cfg)
	}
	if code := run("no email"); code != 1 {
		t.Fatalf("a bad entry fails: %d", code)
	}
	if code := run("--off"); code != 0 || !strings.Contains(out.String(), "不带") {
		t.Fatalf("off: %d\n%s", code, out.String())
	}
	if code := run("--default"); code != 0 || !strings.Contains(out.String(), "默认") {
		t.Fatalf("default: %d\n%s", code, out.String())
	}
	if code := run("--off", "--default"); code != 1 {
		t.Fatalf("two choices at once fail: %d", code)
	}
}

func TestGhAppRolesAndPool(t *testing.T) {
	fakeApp(t, `[{"id":7,"account":{"login":"HengXin666"},"repository_selection":"all"}]`)
	data := t.TempDir()
	key := writeKey(t, t.TempDir())
	var out bytes.Buffer
	cli := func(args ...string) int {
		out.Reset()
		return ghAppCLI(append(args[:1:1], append([]string{"--data", data}, args[1:]...)...), &out)
	}
	if code := cli("set", "--app-id", "42", "--key", key, "--role", "review"); code != 0 {
		t.Fatalf("set review: %d\n%s", code, out.String())
	}
	if _, err := os.Stat(filepath.Join(data, "github-app.review.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, ghapp.FileName)); !os.IsNotExist(err) {
		t.Fatalf("a review App leaves the author's file alone: %v", err)
	}
	if code := cli("set", "--app-id", "42", "--key", key, "--role", "Bad Role"); code != 2 {
		t.Fatalf("a bad role name: %d", code)
	}
	if code := cli("status"); code != 0 || !strings.Contains(out.String(), "[review]") || !strings.Contains(out.String(), "保留 20%") {
		t.Fatalf("status lists the roles and the pool: %d\n%s", code, out.String())
	}
	if code := cli("pool", "--owner-reserve", "0.3", "--weight", "app:hx-agent=2"); code != 0 || !strings.Contains(out.String(), "保留 30%") || !strings.Contains(out.String(), "app:hx-agent = 2") {
		t.Fatalf("pool: %d\n%s", code, out.String())
	}
	if code := cli("pool", "--owner-reserve", "1.5"); code != 1 {
		t.Fatalf("a reserve above 1 fails: %d", code)
	}
	if code := cli("pool", "--no-owner"); code != 0 || !strings.Contains(out.String(), "不在池里") {
		t.Fatalf("no owner: %d\n%s", code, out.String())
	}
	if p, _ := ghapp.LoadPool(data); p.Reserve() != 0.3 || p.Weights["app:hx-agent"] != 2 || !p.NoOwner {
		t.Fatalf("saved pool: %+v", p)
	}
	if code := cli("off", "--role", "review"); code != 0 || !strings.Contains(out.String(), "review") {
		t.Fatalf("off review: %d\n%s", code, out.String())
	}
	if _, err := os.Stat(filepath.Join(data, "github-app.review.json")); !os.IsNotExist(err) {
		t.Fatalf("off --role review removes its file")
	}
}
