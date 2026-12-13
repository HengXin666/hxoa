package ghattach

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
)

// The github.com comment-box upload, done over plain HTTP with the browser's
// cookies: read the repository id off the page, ask /upload/policies/assets
// for a storage policy, post the file to storage, then confirm the asset.

const userAgent = "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"

var (
	loginRe  = regexp.MustCompile(`<meta name="user-login" content="([^"]*)"`)
	repoIDRe = regexp.MustCompile(`<meta name="octolytics-dimension-repository_id" content="(\d+)"`)
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// File is one attachment: the name GitHub shows and its bytes.
type File struct {
	Name string
	Data []byte
}

// web talks to github.com as the browser session.
type web struct {
	base    string
	http    *http.Client
	cookies string
	referer string
}

func (w *web) do(ctx context.Context, method, u string, body io.Reader, hdr map[string]string, withCookies bool) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if withCookies {
		req.Header.Set("Cookie", w.cookies)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := w.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, raw, err
}

// xhr are the headers github.com's own fetches carry.
func (w *web) xhr(contentType string) map[string]string {
	return map[string]string{
		"Content-Type": contentType, "Accept": "application/json", "Origin": w.base, "Referer": w.referer,
		"GitHub-Verified-Fetch": "true", "X-Requested-With": "XMLHttpRequest", "X-GitHub-UI-Service": "true",
	}
}

// page loads the issue (or repo) page and returns the signed-in login and
// the repository id; an empty login means the session is no longer valid.
func (w *web) page(ctx context.Context) (login, repoID string, err error) {
	code, raw, err := w.do(ctx, "GET", w.referer, nil, map[string]string{"Accept": "text/html"}, true)
	if err != nil {
		return "", "", err
	}
	if m := loginRe.FindSubmatch(raw); m != nil {
		login = string(m[1])
	}
	if login == "" {
		return "", "", nil
	}
	if code != 200 {
		return login, "", fmt.Errorf("打开 %s 返回 HTTP %d (仓库或 issue 不存在, 或 %s 看不到它)", w.referer, code, login)
	}
	m := repoIDRe.FindSubmatch(raw)
	if m == nil {
		return login, "", errors.New("页面里找不到仓库 id: " + w.referer)
	}
	return login, string(m[1]), nil
}

type policy struct {
	UploadURL        string            `json:"upload_url"`
	Header           map[string]string `json:"header"`
	Form             map[string]string `json:"form"`
	SameOrigin       bool              `json:"same_origin"`
	UploadToken      string            `json:"upload_authenticity_token"`
	AssetUploadURL   string            `json:"asset_upload_url"`
	AssetUploadToken string            `json:"asset_upload_authenticity_token"`
	Asset            struct {
		Href string `json:"href"`
	} `json:"asset"`
}

func form(fields [][2]string, file *File, contentType string) (*bytes.Buffer, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range fields {
		mw.WriteField(f[0], f[1])
	}
	if file != nil {
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name="file"; filename=%q`, file.Name)}
		h["Content-Type"] = []string{contentType}
		pw, _ := mw.CreatePart(h)
		pw.Write(file.Data)
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func contentTypeOf(f File) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(f.Name))); t != "" {
		return strings.SplitN(t, ";", 2)[0]
	}
	return strings.SplitN(http.DetectContentType(f.Data), ";", 2)[0]
}

// upload sends one file and returns its https://github.com/user-attachments URL.
func (w *web) upload(ctx context.Context, repoID string, f File) (string, error) {
	ct := contentTypeOf(f)
	body, mt := form([][2]string{{"repository_id", repoID}, {"name", f.Name}, {"size", fmt.Sprint(len(f.Data))}, {"content_type", ct}}, nil, "")
	code, raw, err := w.do(ctx, "POST", w.base+"/upload/policies/assets", body, w.xhr(mt), true)
	if err != nil {
		return "", err
	}
	if code >= 300 {
		return "", fmt.Errorf("%s: GitHub 拒绝上传 (HTTP %d): %s", f.Name, code, snippet(raw))
	}
	var p policy
	if err := json.Unmarshal(raw, &p); err != nil || p.UploadURL == "" {
		return "", fmt.Errorf("%s: 上传策略看不懂: %s", f.Name, snippet(raw))
	}
	var fields [][2]string
	if p.SameOrigin {
		fields = append(fields, [2]string{"authenticity_token", p.UploadToken})
	}
	for k, v := range p.Form {
		fields = append(fields, [2]string{k, v})
	}
	body, mt = form(fields, &f, ct)
	hdr := map[string]string{"Content-Type": mt}
	for k, v := range p.Header {
		hdr[k] = v
	}
	code, raw, err = w.do(ctx, "POST", absURL(w.base, p.UploadURL), body, hdr, p.SameOrigin)
	if err != nil {
		return "", err
	}
	if code >= 300 {
		return "", fmt.Errorf("%s: 存储拒绝 (HTTP %d): %s", f.Name, code, snippet(raw))
	}
	href := p.Asset.Href
	if p.AssetUploadURL != "" && p.AssetUploadToken != "" {
		body, mt = form([][2]string{{"authenticity_token", p.AssetUploadToken}}, nil, "")
		code, raw, err = w.do(ctx, "PUT", absURL(w.base, p.AssetUploadURL), body, w.xhr(mt), true)
		if err != nil {
			return "", err
		}
		if code >= 300 {
			return "", fmt.Errorf("%s: 确认上传失败 (HTTP %d): %s", f.Name, code, snippet(raw))
		}
		var done struct {
			Href string `json:"href"`
		}
		if json.Unmarshal(raw, &done) == nil && done.Href != "" {
			href = done.Href
		}
	}
	if href == "" {
		return "", errors.New(f.Name + ": GitHub 没返回附件地址")
	}
	return href, nil
}

func absURL(base, u string) string {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	return base + u
}

// snippet shows the start of a GitHub answer in an error.
func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}
