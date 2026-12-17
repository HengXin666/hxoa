package proto

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A plan item title is what the activity overview shows as the session's
// headline, so it has to say in a few Chinese words what the step achieves.
const MaxTitleRunes = 20

// MaxNoteRunes bounds the one-line summary of `hxoa step done`.
const MaxNoteRunes = 40

var (
	genericTitles = map[string]bool{}
	pathLike      = regexp.MustCompile(`[\w.-]+/[\w./-]*\.\w+|^[\w./-]+\.\w{1,5}$`)
	cmdLike       = regexp.MustCompile("&&|\\|\\||`|\\$\\(|^\\s*(cd|git|go|npm|make|hxoa|gh)\\s")
	idLike        = regexp.MustCompile(`^#?[A-Za-z]*\d+[\w.-]*$`)
)

func init() {
	for _, w := range strings.Fields("修改 处理 修复 编码 开发 实现 优化 更新 调整 完成 测试 改代码 写代码 改一下 弄一下 其他 杂项 收尾 todo fix wip misc update change tmp test") {
		genericTitles[w] = true
	}
}

// TitleExample is the good / bad pair every title and note complaint ends with.
const TitleExample = `写成"动词+对象"的简短中文, 说这一步要达成什么. 好: "观测页支持部分移除" "校验计划项标题" "换上新版 hxoad". 差: "修改" "fix bug" "internal/server/x.go" "cd web && npm run build" "#e001"`

func cjkCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			n++
		}
	}
	return n
}

// TitleProblem says what is wrong with a plan item title, "" when it is fine.
func TitleProblem(t string) string {
	t = strings.TrimSpace(t)
	bare := strings.ToLower(strings.Trim(t, " .。!！:：-#"))
	switch {
	case t == "":
		return "是空的"
	case utf8.RuneCountInString(t) > MaxTitleRunes:
		return fmt.Sprintf("超过 %d 个字, 细节放进 how", MaxTitleRunes)
	case cmdLike.MatchString(t):
		return "是命令, 命令放进 how 或 check"
	case pathLike.MatchString(t):
		return "带文件路径, 路径放进 files"
	case idLike.MatchString(bare):
		return "只是编号"
	case genericTitles[bare]:
		return "太笼统, 看不出做什么"
	case cjkCount(t) < 2:
		return "没有中文"
	case utf8.RuneCountInString(t) < 4:
		return "太短, 写清对象"
	}
	return ""
}

// NoteProblem checks the summary of `hxoa step done`; it only ever warns.
func NoteProblem(n string) string {
	n = strings.TrimSpace(n)
	switch {
	case n == "":
		return ""
	case utf8.RuneCountInString(n) > MaxNoteRunes:
		return fmt.Sprintf("超过 %d 个字", MaxNoteRunes)
	case cmdLike.MatchString(n):
		return "是命令"
	case cjkCount(n) < 2:
		return "没有中文"
	}
	return ""
}

// TitleProblems lists the bad titles of a plan, one line each.
func (p *PlanSpec) TitleProblems() []string {
	var out []string
	for _, it := range p.Items {
		if why := TitleProblem(it.Title); why != "" {
			out = append(out, fmt.Sprintf("计划项 %s 的标题 %q %s", it.ID, it.Title, why))
		}
	}
	return out
}
