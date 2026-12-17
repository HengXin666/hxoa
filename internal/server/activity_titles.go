package server

import (
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// titleGate checks what the overview will show as a session's headline: the
// plan item titles and the done notes. A bad title refuses the plan for a
// client that can show the reason (2.18+) under pstack 强制; everything else
// comes back as warnings.
func titleGate(c *reqCtx, req *proto.CkptReq) ([]string, error) {
	var bad []string
	switch strings.TrimSpace(req.Phase) {
	case "plan":
		if req.Plan != nil {
			bad = req.Plan.TitleProblems()
		}
		if len(bad) > 0 && c.pstack == PstackEnforce && c.client != "" {
			return nil, errf(proto.CodeBadRequest, strings.Join(bad, "\n")+"\n"+proto.TitleExample)
		}
	case "step":
		if req.Status == "done" {
			if why := proto.NoteProblem(req.Decision); why != "" && req.Decision != "done" {
				bad = append(bad, "step done 的说明 "+why+", 用一句简短中文写做成了什么")
			}
		}
	}
	if len(bad) > 0 {
		bad = append(bad, proto.TitleExample)
	}
	return bad, nil
}
