package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/ghattach"
	"github.com/HengXin666/hxoa/internal/proto"
)

// ghAttach uploads images to GitHub as the owner, with their browser login.
// Every connection has it unless the owner turned it off for the workspace;
// a token narrowed to paths may only send workspace files inside them.
func (s *Server) ghAttach(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	if r.Method != http.MethodPost {
		return "", errf(proto.CodeBadRequest, "用 POST")
	}
	if c.ws.NoAttach {
		return "", errf(proto.CodeDenied, "机主在面板里关掉了这个工作区的 gh attach")
	}
	var req proto.GHAttachReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	files, err := attachFiles(c.root, c.scope, req.Files, c.mask)
	if err != nil {
		return req.Repo, err
	}
	// the AI only knows a hidden owner/repo by its alias; GitHub needs the
	// real one. The body stays as the AI wrote it (maskAttachBody)
	repo := req.Repo
	if c.mask != nil {
		if repo, err = c.mask.inbound(req.Repo); err != nil {
			return req.Repo, err
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	res, err := ghAttachRun(ctx, ghattach.Options{Repo: repo, Issue: req.Issue, Files: files, Body: req.Body,
		EditComment: req.EditComment, Browser: req.Browser, Profile: req.Profile, TokenFor: s.ghAppTokenFor})
	if res == nil || len(res.Uploads) == 0 {
		if err == nil {
			err = errors.New("没有上传任何文件")
		}
		if errors.Is(err, ghattach.ErrNoSession) {
			return req.Repo, errf(proto.CodeDenied, err.Error())
		}
		return req.Repo, errf(proto.CodeBadRequest, err.Error())
	}
	// links name the real repo (and the image repo next to it): back to alias
	// form, as the mask writer would map them anyway
	m := c.mask
	out := proto.GHAttachReply{OK: err == nil, Browser: res.Browser, Profile: res.Profile, Login: res.Login, Comment: m.OutS(res.CommentURL), Missing: res.Missing}
	for _, u := range res.Uploads {
		out.Uploads = append(out.Uploads, proto.AttachLink{Name: u.Name, URL: m.OutS(u.URL), Markdown: m.OutS(u.Markdown())})
	}
	if err != nil {
		out.Error = err.Error()
	}
	writeJSON(w, 200, out)
	return req.Repo, nil
}

// ghAppTokenFor is the App's token when its installation covers repo, so the image commit
// and the comment are the bot's; "" leaves them to the owner's gh login
func (s *Server) ghAppTokenFor(repo string) string {
	owner, name, _ := strings.Cut(repo, "/")
	_, tok, _ := s.ghAppSource().Get(context.Background())
	if tok == nil || !tok.Covers(owner, name) {
		return ""
	}
	return tok.Value
}

// ghAttachRun is ghattach.Attach (var for tests)
var ghAttachRun = ghattach.Attach

type (
	ghAttachOptions = ghattach.Options
	ghAttachResult  = ghattach.Result
	ghAttachUpload  = ghattach.Upload
)

func decodeJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return errf(proto.CodeBadRequest, "请求体不是合法 JSON: "+err.Error())
	}
	return nil
}

// attachFiles loads workspace paths and keeps inline data as sent; with a mask
// a workspace file goes up in its alias form, a binary holding a secret is refused,
// and so is inline data holding one. The comment body is posted as the AI wrote
// it, in alias form (maskAttachBody does not reverse-map it)
func attachFiles(root string, scope []string, in []proto.AttachFile, m *maskSet) ([]ghattach.File, error) {
	if len(in) == 0 {
		return nil, errf(proto.CodeBadRequest, "没有要上传的文件")
	}
	var out []ghattach.File
	for _, f := range in {
		data := f.Data
		if f.Path == "" && m.secretIn(data) >= 0 {
			// inline bytes came from the AI, which never saw a secret: one in them is refused
			return nil, maskDenied(m.secretIn(data), "内联 data 里有明文, 不能上传")
		}
		if f.Path != "" {
			abs, err := resolve(root, f.Path, false)
			if err != nil {
				return nil, err
			}
			if len(scope) > 0 && !inScope(scope, cleanRel(relTo(root, abs))) {
				return nil, errf(proto.CodeDenied, "这个连接只开放了 "+strings.Join(scope, ", ")+", 不能上传 "+shownRel(f.Path))
			}
			if data, err = os.ReadFile(abs); err != nil {
				return nil, errf(proto.CodeNotFound, "读不到 "+f.Path)
			}
			if m != nil {
				var ok bool
				if data, ok = m.outData(data); !ok {
					return nil, maskDenied(m.secretIn(data), "这个二进制文件含明文, 不能上传")
				}
			}
		}
		name := f.Name
		if name == "" {
			name = path.Base(strings.ReplaceAll(m.OutS(f.Path), "\\", "/"))
		}
		if name == "" || name == "." || name == "/" || len(data) == 0 {
			return nil, errf(proto.CodeBadRequest, "文件缺名字或是空的: "+f.Path)
		}
		out = append(out, ghattach.File{Name: name, Data: data})
	}
	return out, nil
}
