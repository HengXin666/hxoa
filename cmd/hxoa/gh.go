package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/HengXin666/hxoa/internal/proto"
)

const ghAttachUsage = "gh attach <文件...> --repo owner/name [--issue N] [--body-file f] [--edit-comment ID] [--browser repo|auto|firefox|chrome|chromium|edge|brave] [--profile 路径]"

// maxInline caps the local bytes sent in one request (base64 grows it by a
// third; hxoad takes 64 MiB).
const maxInline = 40 << 20

func cmdGH(c *config, args []string) error {
	if len(args) == 0 || args[0] != "attach" {
		return usage(ghAttachUsage)
	}
	return cmdGHAttach(c, args[1:])
}

// cmdGHAttach: a path that exists here is sent inline, any other path is
// read from the workspace (the home repo with -H) by hxoad.
func cmdGHAttach(c *config, args []string) error {
	f := parse(args, "repo", "issue", "body-file", "edit-comment", "browser", "profile", "from-plan")
	if (len(f.pos) == 0 && f.str("from-plan") == "") || f.str("repo") == "" {
		return usage(ghAttachUsage)
	}
	req := &proto.GHAttachReq{Repo: f.str("repo"), Browser: f.str("browser"), Profile: f.str("profile")}
	var err error
	if v := f.str("issue"); v != "" {
		if req.Issue, err = strconv.Atoi(v); err != nil || req.Issue < 1 {
			return usage("--issue 接 issue 或 PR 编号")
		}
	}
	if v := f.str("edit-comment"); v != "" {
		if req.EditComment, err = strconv.ParseInt(v, 10, 64); err != nil || req.EditComment < 1 {
			return usage("--edit-comment 接评论 id (数字)")
		}
	}
	total := 0
	if pf := f.str("from-plan"); pf != "" {
		raw, err := os.ReadFile(pf)
		if err != nil {
			return err
		}
		p, err := parseDraftPlan(string(raw), !issueLine.MatchString(string(raw)))
		if err != nil {
			return usage(err.Error())
		}
		req.Files = append(req.Files, proto.AttachFile{Name: "plan-flow.svg", Data: planSVG(p)})
	}
	for _, p := range f.pos {
		if b, err := os.ReadFile(p); err == nil {
			total += len(b)
			req.Files = append(req.Files, proto.AttachFile{Name: filepath.Base(p), Data: b})
			continue
		}
		req.Files = append(req.Files, proto.AttachFile{Path: p})
	}
	if total > maxInline {
		return usage(fmt.Sprintf("本地文件一共 %s, 超过 40M; 分几次传", human(int64(total))))
	}
	if bf := f.str("body-file"); bf != "" {
		if b, err := os.ReadFile(bf); err == nil {
			req.Body = string(b)
		} else {
			r, err := read(c, bf, 0, 0)
			if err != nil {
				return err
			}
			req.Body = r.Content
		}
		if req.Issue == 0 && req.EditComment == 0 {
			return usage("--body-file 要配 --issue N 或 --edit-comment ID")
		}
	} else if req.EditComment > 0 {
		return usage("--edit-comment 要配 --body-file")
	}
	var r proto.GHAttachReply
	if err := call(c, "POST", "/v1/gh/attach", nil, req, &r); err != nil {
		return err
	}
	if r.Browser == "repo" {
		meta("传进图床仓库 %s, 链接固定到提交", r.Profile)
	} else {
		meta("用 %s 配置 %s 的 github.com 登录 (%s)", r.Browser, r.Profile, r.Login)
	}
	if r.Comment != "" {
		fmt.Println(r.Comment)
	} else {
		for _, u := range r.Uploads {
			fmt.Println(u.Markdown)
		}
	}
	for _, m := range r.Missing {
		meta("正文里没有 {{%s}}, 这张图没进评论", m)
	}
	if r.Error != "" {
		if r.Comment == "" && req.Body != "" {
			meta("上面是已上传的附件")
		}
		return fmt.Errorf("%s", r.Error)
	}
	return nil
}
