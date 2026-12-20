package ghattach

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

// ModeRepo is the default way in: files go into an image repository with
// the gh token, so nobody's browser login is needed.
const ModeRepo = "repo"

// assetsName is the image repository each owner gets unless
// HXOA_ATTACH_REPO names another one.
const assetsName = "hxoa-assets"

// Each try reads the branch tip again, so a racing attach only costs a retry.
const refTries = 4

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// AssetsRepo is HXOA_ATTACH_REPO, else <owner of target>/hxoa-assets.
func AssetsRepo(target string) string {
	if v := strings.TrimSpace(os.Getenv("HXOA_ATTACH_REPO")); repoRe.MatchString(v) {
		return v
	}
	owner, _, _ := strings.Cut(target, "/")
	return owner + "/" + assetsName
}

// RawURL is the link a file committed at commit gets: pinned to the commit,
// so it never moves and never breaks while the history stays.
func RawURL(raw, repo, commit, p string) string {
	seg := strings.Split(p, "/")
	for i, s := range seg {
		seg[i] = url.PathEscape(s)
	}
	return strings.TrimRight(raw, "/") + "/" + repo + "/" + commit + "/" + strings.Join(seg, "/")
}

// assetPath files an upload under the repository it is for and the month.
func assetPath(target string, now time.Time, name string) string {
	ext := strings.ToLower(path.Ext(name))
	stem := strings.Trim(unsafeName.ReplaceAllString(strings.TrimSuffix(name, path.Ext(name)), "-"), "-.")
	if stem == "" {
		stem = "file"
	}
	var b [4]byte
	rand.Read(b[:])
	return fmt.Sprintf("%s/%s/%s-%s%s", target, now.UTC().Format("2006-01"), hex.EncodeToString(b[:]), stem, ext)
}

type gh struct {
	o   Options
	tok string
}

// call sends one REST request; out may be nil. It returns the status.
func (g gh) call(ctx context.Context, method, p string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.o.API+p, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+g.tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := g.o.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(b, &e)
		return res.StatusCode, fmt.Errorf("%s %s: HTTP %d %s", method, p, res.StatusCode, e.Message)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return res.StatusCode, err
		}
	}
	return res.StatusCode, nil
}

// branch is the image repository's default branch, creating the repository
// (public, with a first commit) when it is not there yet.
func (g gh) branch(ctx context.Context, repo string) (string, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
		Private       bool   `json:"private"`
	}
	st, err := g.call(ctx, "GET", "/repos/"+repo, nil, &r)
	if st == http.StatusNotFound {
		owner, name, _ := strings.Cut(repo, "/")
		var me struct {
			Login string `json:"login"`
		}
		if _, err := g.call(ctx, "GET", "/user", nil, &me); err != nil {
			return "", err
		}
		p := "/orgs/" + owner + "/repos"
		if strings.EqualFold(owner, me.Login) {
			p = "/user/repos"
		}
		in := map[string]any{"name": name, "private": false, "auto_init": true,
			"description": "hxoa gh attach 的图床: issue / PR 里的图片, 链接固定到提交, 不要改写历史"}
		if _, err := g.call(ctx, "POST", p, in, &r); err != nil {
			return "", fmt.Errorf("建图床仓库 %s 失败: %w", repo, err)
		}
	} else if err != nil {
		return "", err
	}
	if r.Private {
		return "", fmt.Errorf("图床仓库 %s 是私有的, 别人看不到图; 改成公开或用 HXOA_ATTACH_REPO 换一个", repo)
	}
	if r.DefaultBranch == "" {
		r.DefaultBranch = "main"
	}
	return r.DefaultBranch, nil
}

// commit adds every file in one commit on top of the branch tip and
// returns the commit and each file's path.
func (g gh) commit(ctx context.Context, repo, br, target string, files []File, now time.Time) (string, []string, error) {
	type entry struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	}
	var entries []entry
	var paths []string
	for _, f := range files {
		var blob struct {
			SHA string `json:"sha"`
		}
		in := map[string]string{"content": base64.StdEncoding.EncodeToString(f.Data), "encoding": "base64"}
		if _, err := g.call(ctx, "POST", "/repos/"+repo+"/git/blobs", in, &blob); err != nil {
			return "", nil, err
		}
		p := assetPath(target, now, f.Name)
		entries = append(entries, entry{p, "100644", "blob", blob.SHA})
		paths = append(paths, p)
	}
	for try := 0; ; try++ {
		var ref struct {
			Object struct {
				SHA string `json:"sha"`
			} `json:"object"`
		}
		if _, err := g.call(ctx, "GET", "/repos/"+repo+"/git/ref/heads/"+br, nil, &ref); err != nil {
			return "", nil, err
		}
		var tip struct {
			Tree struct {
				SHA string `json:"sha"`
			} `json:"tree"`
		}
		if _, err := g.call(ctx, "GET", "/repos/"+repo+"/git/commits/"+ref.Object.SHA, nil, &tip); err != nil {
			return "", nil, err
		}
		var tree, c struct {
			SHA string `json:"sha"`
		}
		if _, err := g.call(ctx, "POST", "/repos/"+repo+"/git/trees", map[string]any{"base_tree": tip.Tree.SHA, "tree": entries}, &tree); err != nil {
			return "", nil, err
		}
		msg := "attach: " + target
		if _, err := g.call(ctx, "POST", "/repos/"+repo+"/git/commits", map[string]any{"message": msg, "tree": tree.SHA, "parents": []string{ref.Object.SHA}}, &c); err != nil {
			return "", nil, err
		}
		st, err := g.call(ctx, "PATCH", "/repos/"+repo+"/git/refs/heads/"+br, map[string]any{"sha": c.SHA}, nil)
		if err == nil {
			return c.SHA, paths, nil
		}
		if st != http.StatusUnprocessableEntity && st != http.StatusConflict || try+1 >= refTries {
			return "", nil, err
		}
	}
}

// viaRepo uploads into the image repository with the API token, then
// comments when Body is set.
func (o Options) viaRepo(ctx context.Context) (*Result, error) {
	tokenOf := o.Token
	if tokenOf == nil {
		tokenOf = DefaultToken
	}
	tok := tokenOf()
	if tok == "" {
		return nil, errors.New("传图要 GitHub API 令牌: 在 hxoad 所在机器跑 gh auth login (要 repo 权限), 或给 hxoad 设 GH_TOKEN")
	}
	if o.Raw == "" {
		o.Raw = "https://raw.githubusercontent.com"
	}
	repo := o.Assets
	if repo == "" {
		repo = AssetsRepo(o.Repo)
	}
	if !repoRe.MatchString(repo) {
		return nil, fmt.Errorf("图床仓库 %q 要写成 owner/name", repo)
	}
	g := gh{o, tok}
	br, err := g.branch(ctx, repo)
	if err != nil {
		return nil, err
	}
	sha, paths, err := g.commit(ctx, repo, br, o.Repo, o.Files, time.Now())
	if err != nil {
		return nil, err
	}
	res := &Result{Browser: ModeRepo, Profile: repo}
	for i, f := range o.Files {
		res.Uploads = append(res.Uploads, Upload{f.Name, RawURL(o.Raw, repo, sha, paths[i])})
	}
	return res, o.finish(ctx, res)
}
