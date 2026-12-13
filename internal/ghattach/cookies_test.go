package ghattach

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func byName(cs []Cookie) map[string]Cookie {
	m := map[string]Cookie{}
	for _, c := range cs {
		m[c.Name] = c
	}
	return m
}

func TestReadFirefox(t *testing.T) {
	cs, err := Store{Browser: "firefox", File: "testdata/firefox.sqlite"}.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("want user_session, logged_in, big for github.com only, got %d cookies", len(cs))
	}
	m := byName(cs)
	if m["user_session"].Value != "sess-ff" {
		t.Errorf("user_session from the default container, got %q", m["user_session"].Value)
	}
	if got := len(m["big"].Value); got != 5000 {
		t.Errorf("overflow value length %d", got)
	}
	want := time.Unix(4102444800, 0)
	if !m["user_session"].Expires.Equal(want) || !m["logged_in"].Expires.Equal(want) {
		t.Errorf("expiry in seconds and in milliseconds both read as %v: %v %v", want, m["user_session"].Expires, m["logged_in"].Expires)
	}
	if !m["big"].Expires.IsZero() {
		t.Errorf("expiry 0 is a session cookie")
	}
}

func TestReadFirefoxPendingWAL(t *testing.T) {
	cs, err := Store{Browser: "firefox", File: "testdata/firefox-wal.sqlite"}.Read()
	if err != nil {
		t.Fatal(err)
	}
	if byName(cs)["user_session"].Value != "sess-wal" {
		t.Fatalf("cookie only in the -wal file not seen: %+v", cs)
	}
}

func TestReadChromiumLinuxV10(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("v10 with the fixed key is the Linux format")
	}
	cs, err := Store{Browser: "chrome", File: "testdata/chrome.sqlite"}.Read()
	if err != nil {
		t.Fatal(err)
	}
	m := byName(cs)
	if len(cs) != 2 || m["user_session"].Value != "sess-chrome" || m["logged_in"].Value != "yes" {
		t.Fatalf("got %+v", cs)
	}
	if !m["user_session"].Expires.Equal(time.Unix(4102444800, 0)) {
		t.Errorf("expires_utc read as %v", m["user_session"].Expires)
	}
}

func TestV20IsExplained(t *testing.T) {
	d := &chromiumDecrypter{store: Store{Browser: "chrome"}}
	if _, err := d.decrypt([]byte("v20xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx")); err == nil || !strings.Contains(err.Error(), "Firefox") {
		t.Fatalf("v20 should say it cannot be read and what to do, got %v", err)
	}
}

func TestPBKDF2Vector(t *testing.T) {
	got := hex.EncodeToString(pbkdf2SHA1([]byte("password"), []byte("salt"), 2, 20))
	if got != "ea6c014dc72d6f8ccd1ed92ace1d41f0d8de8957" { // RFC 6070
		t.Fatal(got)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSessionsAutoFindsProfile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("profile layout under test is Linux's")
	}
	home := t.TempDir()
	t.Setenv("HXOA_BROWSER_HOME", home)
	copyFile(t, "testdata/firefox-wal.sqlite", filepath.Join(home, ".mozilla/firefox/old.default/cookies.sqlite"))
	copyFile(t, "testdata/firefox-wal.sqlite-wal", filepath.Join(home, ".mozilla/firefox/old.default/cookies.sqlite-wal"))
	copyFile(t, "testdata/firefox.sqlite", filepath.Join(home, ".config/mozilla/firefox/new.default-release/cookies.sqlite"))
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(home, ".mozilla/firefox/old.default/cookies.sqlite"), old, old)
	ss, err := Sessions("auto", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range ss {
		got = append(got, s.Store.Profile)
	}
	if len(ss) != 2 || !strings.HasSuffix(got[0], "new.default-release") {
		t.Fatalf("want both profiles, newest first, got %v", got)
	}
	if ss[1].Store.Browser != "firefox" {
		t.Fatalf("got %v", ss[1].Store)
	}
	if _, err := Sessions("auto", "", time.Unix(4102444801, 0)); !errors.Is(err, ErrNoSession) {
		t.Fatalf("expired user_session must not count, got %v", err)
	}
}

func TestNoSessionSaysWhatToDo(t *testing.T) {
	t.Setenv("HXOA_BROWSER_HOME", t.TempDir())
	_, err := Sessions("auto", "", time.Now())
	if !errors.Is(err, ErrNoSession) || !strings.Contains(err.Error(), "登录") || strings.Contains(err.Error(), "输入密码") {
		t.Fatalf("got %v", err)
	}
}

func TestExplicitProfile(t *testing.T) {
	dir := t.TempDir()
	copyFile(t, "testdata/firefox.sqlite", filepath.Join(dir, "cookies.sqlite"))
	ss, err := Sessions("auto", dir, time.Now())
	if err != nil || len(ss) != 1 || ss[0].Store.Browser != "firefox" {
		t.Fatalf("got %+v %v", ss, err)
	}
	if _, err := Sessions("chrome", dir, time.Now()); err == nil {
		t.Fatal("a Firefox profile given as chrome must be refused")
	}
}

func TestCookieHeader(t *testing.T) {
	got := CookieHeader([]Cookie{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}, {Name: "a", Value: "3"}})
	if got != "a=3; b=2" {
		t.Fatal(got)
	}
}
