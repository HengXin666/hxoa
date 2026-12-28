// Package ghattach puts images into GitHub issues and PRs. By default it
// commits them into an image repository with the gh token (ModeRepo); with
// Browser set it uploads them as attachments through a browser's web
// session on this machine instead, since gh tokens cannot make attachments.
package ghattach

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Options is one attach run.
type Options struct {
	Repo        string // owner/name
	Issue       int    // issue or PR number; 0 uses the repository page
	Files       []File
	Body        string // when set, post (or edit) a comment with {{name}} filled
	EditComment int64
	Browser     string // "" or ModeRepo: the image repository; auto or one of Browsers: a browser session
	Profile     string
	Assets      string // image repository owner/name; default AssetsRepo(Repo)

	// Base, API and Raw default to github.com; tests point them at a fake.
	Base, API, Raw string
	HTTP           *http.Client
	Token          func() string            // REST token for the comment; default DefaultToken
	TokenFor       func(repo string) string // a token for this owner/name that wins over Token, "" when none
	Sessions       []Session                // default: profiles found on this machine, tried lazily
}

// Upload is one attached file.
type Upload struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Markdown is the image line to paste into an issue or PR.
func (u Upload) Markdown() string { return "![" + u.Name + "](" + u.URL + ")" }

// Result says what was uploaded, with which session, and the comment.
type Result struct {
	Uploads    []Upload
	Browser    string
	Profile    string
	Login      string
	CommentURL string
	Missing    []string // uploaded names the body has no {{name}} for
}

// Attach uploads every file with the first session github.com still
// accepts, then posts or edits the comment when Body is set.
func Attach(ctx context.Context, o Options) (*Result, error) {
	if !repoRe.MatchString(o.Repo) {
		return nil, errors.New("--repo 要写成 owner/name")
	}
	if len(o.Files) == 0 {
		return nil, errors.New("没有要上传的文件")
	}
	if o.Body != "" && o.Issue == 0 && o.EditComment == 0 {
		return nil, errors.New("发评论要 --issue N (改评论用 --edit-comment ID)")
	}
	if o.Base == "" {
		o.Base = "https://github.com"
	}
	if o.API == "" {
		o.API = "https://api.github.com"
	}
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: 90 * time.Second}
	}
	if o.Browser == "" || o.Browser == ModeRepo {
		return o.viaRepo(ctx)
	}
	page := o.Base + "/" + o.Repo
	if o.Issue > 0 {
		page += fmt.Sprintf("/issues/%d", o.Issue)
	}
	var (
		res   *Result
		err   error
		stale []string
	)
	try := func(s Session) bool {
		w := &web{base: o.Base, http: o.HTTP, cookies: CookieHeader(s.Cookies), referer: page}
		login, repoID, perr := w.page(ctx)
		if perr == nil && login == "" {
			stale = append(stale, s.Store.Browser+" "+s.Store.Profile)
			return false
		}
		res, err = &Result{Browser: s.Store.Browser, Profile: s.Store.Profile, Login: login}, perr
		if perr == nil {
			err = o.run(ctx, w, repoID, res)
		}
		return true
	}
	var serr error
	if o.Sessions != nil {
		for _, s := range o.Sessions {
			if try(s) {
				break
			}
		}
	} else {
		serr = eachSession(o.Browser, o.Profile, time.Now(), try)
	}
	switch {
	case res != nil:
		return res, err
	case len(stale) > 0:
		return nil, fmt.Errorf("%w: 这些配置里的 github.com 登录已失效: %s. 请机主在本机浏览器重新登录 https://github.com",
			ErrNoSession, strings.Join(stale, ", "))
	case serr != nil:
		return nil, serr
	}
	return nil, ErrNoSession
}

// run uploads every file with an accepted session, then comments if asked.
func (o Options) run(ctx context.Context, w *web, repoID string, res *Result) error {
	for _, f := range o.Files {
		u, err := w.upload(ctx, repoID, f)
		if err != nil {
			return err
		}
		res.Uploads = append(res.Uploads, Upload{f.Name, u})
	}
	return o.finish(ctx, res)
}

// finish posts or edits the comment when Body is set.
func (o Options) finish(ctx context.Context, res *Result) error {
	if o.Body == "" {
		return nil
	}
	body, missing := Render(o.Body, res.Uploads)
	res.Missing = missing
	var err error
	res.CommentURL, err = comment(ctx, o, body)
	return err
}

// Render replaces each {{name}} with that upload's image line and lists the
// uploads the body never mentions.
func Render(body string, ups []Upload) (string, []string) {
	var missing []string
	for _, u := range ups {
		ph := "{{" + u.Name + "}}"
		if !strings.Contains(body, ph) {
			missing = append(missing, u.Name)
			continue
		}
		body = strings.ReplaceAll(body, ph, u.Markdown())
	}
	return body, missing
}

// comment posts or edits through the REST API, which needs a token: the
// web session cannot post (the comment box goes through GraphQL whose query
// ids change with every github.com deploy).
func comment(ctx context.Context, o Options, body string) (string, error) {
	tok := o.tokenFor(o.Repo)
	if tok == "" {
		return "", errors.New("图已上传, 但发评论要 GitHub API 令牌: 在 hxoad 所在机器跑 gh auth login, 或给 hxoad 设 GH_TOKEN; 也可以不带 --body-file, 把上面的图片行自己贴进评论")
	}
	method, u := "POST", fmt.Sprintf("%s/repos/%s/issues/%d/comments", o.API, o.Repo, o.Issue)
	if o.EditComment > 0 {
		method, u = "PATCH", fmt.Sprintf("%s/repos/%s/issues/comments/%d", o.API, o.Repo, o.EditComment)
	}
	payload, _ := json.Marshal(map[string]string{"body": body})
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		HTMLURL string `json:"html_url"`
		Message string `json:"message"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("图已上传, 但评论失败 (HTTP %d): %s", resp.StatusCode, out.Message)
	}
	return out.HTMLURL, nil
}

// tokenFor is TokenFor's token for repo, else Token's
func (o Options) tokenFor(repo string) string {
	if o.TokenFor != nil {
		if t := o.TokenFor(repo); t != "" {
			return t
		}
	}
	if o.Token != nil {
		return o.Token()
	}
	return DefaultToken()
}

// DefaultToken is GH_TOKEN, GITHUB_TOKEN, or what `gh auth token` prints.
func DefaultToken() string {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if t := os.Getenv(k); t != "" {
			return t
		}
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
