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

// ghAttach acts as the owner on github.com with their browser login, so it
// takes what exec takes: an exec-enabled workspace and a token that is
// neither read-only nor narrowed to paths (scopeGate).
func (s *Server) ghAttach(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	if r.Method != http.MethodPost {
		return "", errf(proto.CodeBadRequest, "用 POST")
	}
	if !c.ws.Exec {
		return "", errf(proto.CodeDenied, "这个工作区没有开启命令执行, gh attach 也不能用")
	}
	var req proto.GHAttachReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	files, err := attachFiles(c.root, req.Files)
	if err != nil {
		return req.Repo, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	res, err := ghattach.Attach(ctx, ghattach.Options{Repo: req.Repo, Issue: req.Issue, Files: files, Body: req.Body,
		EditComment: req.EditComment, Browser: req.Browser, Profile: req.Profile})
	if res == nil || len(res.Uploads) == 0 {
		if err == nil {
			err = errors.New("没有上传任何文件")
		}
		if errors.Is(err, ghattach.ErrNoSession) {
			return req.Repo, errf(proto.CodeDenied, err.Error())
		}
		return req.Repo, errf(proto.CodeBadRequest, err.Error())
	}
	out := proto.GHAttachReply{OK: err == nil, Browser: res.Browser, Profile: res.Profile, Login: res.Login, Comment: res.CommentURL, Missing: res.Missing}
	for _, u := range res.Uploads {
		out.Uploads = append(out.Uploads, proto.AttachLink{Name: u.Name, URL: u.URL, Markdown: u.Markdown()})
	}
	if err != nil {
		out.Error = err.Error()
	}
	writeJSON(w, 200, out)
	return req.Repo, nil
}

func decodeJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return errf(proto.CodeBadRequest, "请求体不是合法 JSON: "+err.Error())
	}
	return nil
}

// attachFiles loads workspace paths and keeps inline data as sent.
func attachFiles(root string, in []proto.AttachFile) ([]ghattach.File, error) {
	if len(in) == 0 {
		return nil, errf(proto.CodeBadRequest, "没有要上传的文件")
	}
	var out []ghattach.File
	for _, f := range in {
		data := f.Data
		if f.Path != "" {
			abs, err := resolve(root, f.Path, false)
			if err != nil {
				return nil, err
			}
			if data, err = os.ReadFile(abs); err != nil {
				return nil, errf(proto.CodeNotFound, "读不到 "+f.Path)
			}
		}
		name := f.Name
		if name == "" {
			name = path.Base(strings.ReplaceAll(f.Path, "\\", "/"))
		}
		if name == "" || name == "." || name == "/" || len(data) == 0 {
			return nil, errf(proto.CodeBadRequest, "文件缺名字或是空的: "+f.Path)
		}
		out = append(out, ghattach.File{Name: name, Data: data})
	}
	return out, nil
}
