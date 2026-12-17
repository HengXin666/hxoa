package main

import (
	"encoding/xml"
	"strings"
	"testing"
)

const draft = `arch: 一行架构
s1 | 校验计划项标题 | 按规则检查 & 拒绝 <坏> 标题 | internal/proto | 测试通过
s2 | 换上新版 hxoad | hxoad upgrade | - | 7070 通`

func TestPlanSVGIsValidAndShowsItems(t *testing.T) {
	p, err := parseDraftPlan(draft, true)
	if err != nil {
		t.Fatal(err)
	}
	svg := string(planSVG(p))
	if err := xml.Unmarshal([]byte(svg), new(struct{})); err != nil {
		t.Fatalf("not well-formed: %v", err)
	}
	for _, want := range []string{"校验计划项标题", "换上新版 hxoad", "&lt;坏&gt;"} {
		if !strings.Contains(svg, want) {
			t.Fatalf("svg lacks %q", want)
		}
	}
}

func TestSetIssue(t *testing.T) {
	if got := setIssue(draft, "#9"); !strings.HasPrefix(got, "issue: #9\n") {
		t.Fatal(got)
	}
	if got := setIssue("issue: #1\n"+draft, "https://github.com/a/b/issues/3"); strings.Count(got, "issue:") != 1 || !strings.Contains(got, "issues/3") {
		t.Fatal(got)
	}
}
