package ghattach

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Cookie is one github.com cookie as the browser stores it.
type Cookie struct {
	Name    string
	Value   string
	Expires time.Time // zero: session cookie
}

// Store is one browser profile's cookie file.
type Store struct {
	Browser string // firefox, chrome, chromium, edge, brave
	Profile string // profile directory
	File    string // cookie database
}

// Session is the github.com cookies of one profile that holds a live
// user_session.
type Session struct {
	Store   Store
	Cookies []Cookie
}

// Browsers accepted by --browser; auto tries them all.
var Browsers = []string{"firefox", "chrome", "chromium", "edge", "brave"}

// homeDir is where browser profiles are looked up: HXOA_BROWSER_HOME (for a
// container that mounts the owner's home at another path) or the user's home.
func homeDir() string {
	if h := os.Getenv("HXOA_BROWSER_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// Stores lists the cookie files of browser (or every browser for "auto"),
// Firefox first, then newest first. profile, when set, is a profile directory or cookie file.
func Stores(browser, profile string) ([]Store, []string, error) {
	if browser == "" {
		browser = "auto"
	}
	if browser != "auto" && !contains(Browsers, browser) {
		return nil, nil, fmt.Errorf("不认识的浏览器 %q, 可选 auto, %s", browser, strings.Join(Browsers, ", "))
	}
	if profile != "" {
		st, err := storeAt(browser, profile)
		if err != nil {
			return nil, nil, err
		}
		return []Store{st}, []string{profile}, nil
	}
	var out []Store
	var searched []string
	for _, b := range Browsers {
		if browser != "auto" && b != browser {
			continue
		}
		for _, root := range profileRoots(b, runtime.GOOS, homeDir(), os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA")) {
			searched = append(searched, root)
			out = append(out, profilesIn(b, root)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if fi, fj := out[i].Browser == "firefox", out[j].Browser == "firefox"; fi != fj {
			return fi // no keyring needed
		}
		return mtime(out[i].File).After(mtime(out[j].File))
	})
	return out, searched, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func mtime(p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	t := fi.ModTime()
	if w, err := os.Stat(p + "-wal"); err == nil && w.ModTime().After(t) {
		t = w.ModTime()
	}
	return t
}

// storeAt resolves an explicit --profile: a profile dir or the cookie file.
func storeAt(browser, p string) (Store, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return Store{}, fmt.Errorf("--profile %s 不存在", p)
	}
	file, dir := p, filepath.Dir(p)
	if fi.IsDir() {
		dir, file = p, ""
		for _, c := range []string{"cookies.sqlite", filepath.Join("Network", "Cookies"), "Cookies"} {
			if _, err := os.Stat(filepath.Join(p, c)); err == nil {
				file = filepath.Join(p, c)
				break
			}
		}
		if file == "" {
			return Store{}, errors.New("--profile " + p + " 里没有 cookies.sqlite 或 Cookies")
		}
	}
	isFF := filepath.Base(file) == "cookies.sqlite"
	switch {
	case browser == "auto" && isFF:
		browser = "firefox"
	case browser == "auto":
		browser = "chrome"
	case (browser == "firefox") != isFF:
		return Store{}, fmt.Errorf("--profile %s 不是 %s 的配置", p, browser)
	}
	if browser != "firefox" && filepath.Base(dir) == "Network" {
		dir = filepath.Dir(dir)
	}
	return Store{Browser: browser, Profile: dir, File: file}, nil
}

// profilesIn finds the profiles under one browser's root.
func profilesIn(browser, root string) []Store {
	var out []Store
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if browser == "firefox" {
			if f := filepath.Join(dir, "cookies.sqlite"); exists(f) {
				out = append(out, Store{browser, dir, f})
			}
			continue
		}
		if e.Name() != "Default" && !strings.HasPrefix(e.Name(), "Profile ") {
			continue
		}
		for _, c := range []string{filepath.Join(dir, "Network", "Cookies"), filepath.Join(dir, "Cookies")} {
			if exists(c) {
				out = append(out, Store{browser, dir, c})
				break
			}
		}
	}
	return out
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// profileRoots is where each browser keeps its profiles on goos.
func profileRoots(browser, goos, home, appData, localAppData string) []string {
	j := filepath.Join
	switch goos {
	case "darwin":
		as := j(home, "Library", "Application Support")
		return map[string][]string{
			"firefox":  {j(as, "Firefox", "Profiles")},
			"chrome":   {j(as, "Google", "Chrome")},
			"chromium": {j(as, "Chromium")},
			"edge":     {j(as, "Microsoft Edge")},
			"brave":    {j(as, "BraveSoftware", "Brave-Browser")},
		}[browser]
	case "windows":
		return map[string][]string{
			"firefox":  {j(appData, "Mozilla", "Firefox", "Profiles")},
			"chrome":   {j(localAppData, "Google", "Chrome", "User Data")},
			"chromium": {j(localAppData, "Chromium", "User Data")},
			"edge":     {j(localAppData, "Microsoft", "Edge", "User Data")},
			"brave":    {j(localAppData, "BraveSoftware", "Brave-Browser", "User Data")},
		}[browser]
	}
	cfg := j(home, ".config")
	flat := j(home, ".var", "app")
	return map[string][]string{
		"firefox": {j(cfg, "mozilla", "firefox"), j(home, ".mozilla", "firefox"),
			j(flat, "org.mozilla.firefox", ".mozilla", "firefox"), j(flat, "org.mozilla.firefox", "config", "mozilla", "firefox"),
			j(home, "snap", "firefox", "common", ".mozilla", "firefox")},
		"chrome":   {j(cfg, "google-chrome"), j(cfg, "google-chrome-beta"), j(flat, "com.google.Chrome", "config", "google-chrome")},
		"chromium": {j(cfg, "chromium"), j(flat, "org.chromium.Chromium", "config", "chromium"), j(home, "snap", "chromium", "common", "chromium")},
		"edge":     {j(cfg, "microsoft-edge"), j(flat, "com.microsoft.Edge", "config", "microsoft-edge")},
		"brave":    {j(cfg, "BraveSoftware", "Brave-Browser"), j(flat, "com.brave.Browser", "config", "BraveSoftware", "Brave-Browser")},
	}[browser]
}

// Read returns the store's github.com cookies.
func (s Store) Read() ([]Cookie, error) {
	if s.Browser == "firefox" {
		return readFirefox(s.File)
	}
	return readChromium(s)
}

// isGitHub keeps cookies github.com itself receives, not its subdomains'.
func isGitHub(host string) bool { return host == "github.com" || host == ".github.com" }

// liveSession reports whether cs holds an unexpired user_session.
func liveSession(cs []Cookie, now time.Time) bool {
	for _, c := range cs {
		if c.Name == "user_session" && c.Value != "" && (c.Expires.IsZero() || c.Expires.After(now)) {
			return true
		}
	}
	return false
}

func readFirefox(file string) ([]Cookie, error) {
	db, err := openSQLite(file)
	if err != nil {
		return nil, err
	}
	rows, err := db.table("moz_cookies")
	if err != nil {
		return nil, err
	}
	var out []Cookie
	for _, r := range rows {
		host, _ := r["host"].(string)
		oa, _ := r["originAttributes"].(string)
		if !isGitHub(host) || oa != "" {
			continue
		}
		name, _ := r["name"].(string)
		value, _ := r["value"].(string)
		c := Cookie{Name: name, Value: value}
		if exp, ok := r["expiry"].(int64); ok && exp > 0 {
			if exp > 1e11 { // newer Firefox stores milliseconds
				c.Expires = time.UnixMilli(exp)
			} else {
				c.Expires = time.Unix(exp, 0)
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// CookieHeader joins the cookies for a request; later duplicates win.
func CookieHeader(cs []Cookie) string {
	seen := map[string]int{}
	var parts []string
	for _, c := range cs {
		if i, ok := seen[c.Name]; ok {
			parts[i] = c.Name + "=" + c.Value
			continue
		}
		seen[c.Name] = len(parts)
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}
