// Package ghapp turns one GitHub App's private key into installation tokens for the commands hxoad runs
package ghapp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FileName is the config file in hxoad's data directory; no file means no App.
// It is the author role's App; another role's App lives in RoleFile(role)
const FileName = "github-app.json"

// RoleAuthor is the role of the App in FileName: it commits, pushes and opens PRs and issues
const RoleAuthor = "author"

var roleRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// RoleFile is the config file of the App that acts in role
func RoleFile(role string) (string, error) {
	if role == "" || role == RoleAuthor {
		return FileName, nil
	}
	if !roleRe.MatchString(role) {
		return "", fmt.Errorf("角色名只能用小写字母, 数字和 -, 收到 %q", role)
	}
	return "github-app." + role + ".json", nil
}

// Roles lists the roles that have an App config in dir, author first, then by name
func Roles(dir string) []string {
	var out []string
	if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
		out = append(out, RoleAuthor)
	}
	m, _ := filepath.Glob(filepath.Join(dir, "github-app.*.json"))
	sort.Strings(m)
	for _, p := range m {
		r := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "github-app."), ".json")
		if roleRe.MatchString(r) && r != RoleAuthor {
			out = append(out, r)
		}
	}
	return out
}

// Config is what hxoad gh-app set writes. The key stays a path on this machine
type Config struct {
	AppID          int64  `json:"app_id"`
	InstallationID int64  `json:"installation_id"`
	KeyPath        string `json:"key_path"`
	Account        string `json:"account"`
	Slug           string `json:"slug"`
	BotID          int64  `json:"bot_id"`
	// Coauthors are credited with Co-authored-by on the bot's commits and squash merges, each "name <email>".
	// nil is the default (the owner's own GitHub login), an empty list credits nobody
	Coauthors *[]string `json:"coauthors,omitempty"`
}

func (c *Config) BotName() string { return c.Slug + "[bot]" }

func (c *Config) BotEmail() string {
	return strconv.FormatInt(c.BotID, 10) + "+" + c.Slug + "[bot]@users.noreply.github.com"
}

var coauthorRe = regexp.MustCompile(`^[^<>\x00-\x1f]*[^<>\s\x00-\x1f] <[^<>\s@]+@[^<>\s@]+>$`)

// ParseCoauthor checks one "name <email>" for a Co-authored-by trailer
func ParseCoauthor(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !coauthorRe.MatchString(s) {
		return "", fmt.Errorf("合作者要写成 \"名字 <邮箱>\", 收到 %q", s)
	}
	return s, nil
}

func (c *Config) check() error {
	if c.AppID <= 0 || c.InstallationID <= 0 || c.KeyPath == "" || c.Slug == "" || c.BotID <= 0 {
		return errors.New("github-app.json 缺字段, 重跑 hxoad gh-app set")
	}
	for _, a := range c.coauthors() {
		if _, err := ParseCoauthor(a); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) coauthors() []string {
	if c.Coauthors == nil {
		return nil
	}
	return *c.Coauthors
}

// Load reads the config; a missing file comes back as an os.ErrNotExist error
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.check(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Save writes the config readable by its owner only
func Save(path string, c *Config) error {
	if err := c.check(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SetCoauthors changes who the bot's commits credit, keeping the rest of the config:
// nil is the owner (the default), an empty list nobody
func SetCoauthors(path string, list *[]string) error {
	c, err := Load(path)
	if err != nil {
		return err
	}
	if list != nil {
		clean := []string{}
		for _, a := range *list {
			a, err := ParseCoauthor(a)
			if err != nil {
				return err
			}
			clean = append(clean, a)
		}
		list = &clean
	}
	c.Coauthors = list
	return Save(path, c)
}

// ReadKey parses the PEM private key GitHub hands out (PKCS#1, or PKCS#8 after conversion)
func ReadKey(path string) (*rsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, errors.New(path + " 不是 PEM 私钥")
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, errors.New(path + " 不是 RSA 私钥")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New(path + " 不是 RSA 私钥")
	}
	return rk, nil
}

// Token is one installation token and the repositories it reaches
type Token struct {
	Value   string
	Expires time.Time
	All     bool            // every repository of the installation's account
	Account string          // the installation's account, lower case
	Repos   map[string]bool // lower-case owner/name, when not All
}

// Covers reports whether the token can act on owner/name
func (t *Token) Covers(owner, name string) bool {
	owner, name = strings.ToLower(owner), strings.ToLower(name)
	if t.All {
		return owner == t.Account
	}
	return t.Repos[owner+"/"+name]
}

// Client talks to the GitHub REST API as the App
type Client struct {
	API  string // https://api.github.com when empty
	HTTP *http.Client
	Now  func() time.Time
}

func (cl *Client) now() time.Time {
	if cl.Now != nil {
		return cl.Now()
	}
	return time.Now()
}

// JWT signs the short App token GitHub trades for installation tokens
func (cl *Client) JWT(appID int64, key *rsa.PrivateKey) (string, error) {
	enc := base64.RawURLEncoding
	now := cl.now().Unix()
	head := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	body, _ := json.Marshal(map[string]any{"iat": now - 60, "exp": now + 540, "iss": strconv.FormatInt(appID, 10)})
	msg := head + "." + enc.EncodeToString(body)
	sum := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return msg + "." + enc.EncodeToString(sig), nil
}

// call does one request; auth is "Bearer <jwt>" or "token <installation token>"
func (cl *Client) call(ctx context.Context, method, path, auth string, out any) error {
	api := cl.API
	if api == "" {
		api = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(api, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "hxoad")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	hc := cl.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		var e struct{ Message string }
		json.Unmarshal(b, &e)
		return fmt.Errorf("%s %s: HTTP %d %s", method, path, resp.StatusCode, e.Message)
	}
	return json.NewDecoder(bytes.NewReader(b)).Decode(out)
}

// Installation is one account the App is installed on
type Installation struct {
	ID      int64 `json:"id"`
	Account struct {
		Login string `json:"login"`
	} `json:"account"`
	Selection string `json:"repository_selection"`
}

// App returns the App's slug, checking the key belongs to appID
func (cl *Client) App(ctx context.Context, appID int64, key *rsa.PrivateKey) (string, error) {
	jwt, err := cl.JWT(appID, key)
	if err != nil {
		return "", err
	}
	var a struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	}
	if err := cl.call(ctx, "GET", "/app", "Bearer "+jwt, &a); err != nil {
		return "", err
	}
	if a.ID != appID || a.Slug == "" {
		return "", fmt.Errorf("私钥属于 App %d, 不是 %d", a.ID, appID)
	}
	return a.Slug, nil
}

// Installations lists where the App is installed
func (cl *Client) Installations(ctx context.Context, appID int64, key *rsa.PrivateKey) ([]Installation, error) {
	jwt, err := cl.JWT(appID, key)
	if err != nil {
		return nil, err
	}
	var out []Installation
	err = cl.call(ctx, "GET", "/app/installations?per_page=100", "Bearer "+jwt, &out)
	return out, err
}

// BotID is the user id GitHub gives the App's bot account
func (cl *Client) BotID(ctx context.Context, slug, token string) (int64, error) {
	var u struct {
		ID int64 `json:"id"`
	}
	if err := cl.call(ctx, "GET", "/users/"+url.PathEscape(slug+"[bot]"), "token "+token, &u); err != nil {
		return 0, err
	}
	return u.ID, nil
}

// NewToken trades a JWT for an installation token and learns which repositories it reaches
func (cl *Client) NewToken(ctx context.Context, c *Config, key *rsa.PrivateKey) (*Token, error) {
	jwt, err := cl.JWT(c.AppID, key)
	if err != nil {
		return nil, err
	}
	var r struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
		Selection string    `json:"repository_selection"`
	}
	if err := cl.call(ctx, "POST", "/app/installations/"+strconv.FormatInt(c.InstallationID, 10)+"/access_tokens", "Bearer "+jwt, &r); err != nil {
		return nil, err
	}
	if r.Token == "" {
		return nil, errors.New("GitHub 没回令牌")
	}
	t := &Token{Value: r.Token, Expires: r.ExpiresAt, All: r.Selection == "all", Account: strings.ToLower(c.Account)}
	if t.All {
		return t, nil
	}
	t.Repos = map[string]bool{}
	for page := 1; ; page++ {
		var l struct {
			Repos []struct {
				FullName string `json:"full_name"`
			} `json:"repositories"`
		}
		if err := cl.call(ctx, "GET", "/installation/repositories?per_page=100&page="+strconv.Itoa(page), "token "+t.Value, &l); err != nil {
			return nil, err
		}
		for _, x := range l.Repos {
			t.Repos[strings.ToLower(x.FullName)] = true
		}
		if len(l.Repos) < 100 {
			return t, nil
		}
	}
}
