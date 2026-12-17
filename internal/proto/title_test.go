package proto

import "testing"

func TestTitleProblem(t *testing.T) {
	for _, ok := range []string{"观测页支持部分移除", "校验计划项标题", "换上新版 hxoad", "补 PR/CI 截图"} {
		if p := TitleProblem(ok); p != "" {
			t.Errorf("%q rejected: %s", ok, p)
		}
	}
	for _, bad := range []string{"", "修改", "fix", "fix bug", "#e001", "e001", "internal/server/x.go", "改 internal/server/x.go", "cd web && npm run build", "git push 分支", "这是一个非常非常长的标题用来描述太多细节的东西超过二十字", "改代码"} {
		if TitleProblem(bad) == "" {
			t.Errorf("%q accepted", bad)
		}
	}
	if NoteProblem("观测页移除和清理做完, 测试通过") != "" || NoteProblem("done") == "" || NoteProblem("") != "" {
		t.Error("note check")
	}
}
