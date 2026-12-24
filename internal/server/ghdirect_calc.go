package server

import (
	"encoding/json"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GitHub 直连 (#109) 的纯计算: 从 HX-AIOA server/src/github 的 TypeScript 照搬
// (map.ts, trend-fetch.ts, trend.ts, trend-store.ts, activity.ts, daily.ts,
// heatmap.ts, store.ts), 回应形状与 Hub 的 /api/v1/github/* 相同
// (protocol/src/v1/github.ts)。这里不碰网络, 不碰文件, 单测直接喂样例。

const (
	ghWeb          = "https://github.com"
	ghDayMS        = int64(24 * 3600_000)
	ghMinMS        = int64(60_000)
	ghWeek         = 7
	ghKeep         = 30 // runs 每个仓库留最近几条 (GITHUB_KEEP)
	ghPageSize     = 100
	ghSyncRuns     = 10
	ghTrendDays    = 14
	ghTrendWeeks   = 12
	ghTrendPage    = 100
	ghFootprintMax = 20
	ghTrendRecent  = 50
	// 往前补多久: 12 周 + 本周 + 余量; 行按最后一次动静留 HORIZON + 7 天
	ghTrendHorizonMS = 98 * ghDayMS
	ghTrendKeepMS    = ghTrendHorizonMS + ghWeek*ghDayMS
	ghActivityKeepMS = 30 * ghDayMS
	ghActivityLimit  = 500
	ghDailyDefault   = 14
	ghDailyMax       = 30
	ghMetaTouchMS    = 6 * 3_600_000
)

var ghRepoRE = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)

// ---- 协议类型 (protocol/src/v1/github.ts) ----

type ghPush struct {
	At      int64  `json:"at"`
	By      string `json:"by"`
	Branch  string `json:"branch"`
	Commits int    `json:"commits"`
	Sha     string `json:"sha,omitempty"`
}

type ghCi struct {
	Status   string `json:"status"`
	Workflow string `json:"workflow"`
	Branch   string `json:"branch"`
	URL      string `json:"url"`
	At       int64  `json:"at"`
}

type ghRepoSummary struct {
	Repo          string  `json:"repo"`
	URL           string  `json:"url"`
	Description   string  `json:"description,omitempty"`
	Stars         int     `json:"stars"`
	OpenPrs       int     `json:"openPrs"`
	OpenIssues    int     `json:"openIssues"`
	DefaultBranch string  `json:"defaultBranch,omitempty"`
	LastPush      *ghPush `json:"lastPush,omitempty"`
	CI            *ghCi   `json:"ci,omitempty"`
	Fork          bool    `json:"fork,omitempty"`
	Parent        string  `json:"parent,omitempty"`
	UpdatedAt     int64   `json:"updatedAt"`
}

type ghPr struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	Author    string `json:"author"`
	URL       string `json:"url"`
	Draft     bool   `json:"draft"`
	UpdatedAt int64  `json:"updatedAt"`
}

type ghIssue struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	Author    string   `json:"author"`
	URL       string   `json:"url"`
	UpdatedAt int64    `json:"updatedAt"`
	Labels    []string `json:"labels"`
}

type ghRun struct {
	Workflow string `json:"workflow"`
	Branch   string `json:"branch"`
	Status   string `json:"status"`
	URL      string `json:"url"`
	At       int64  `json:"at"`
}

type ghTimelineItem struct {
	Ts    int64  `json:"ts"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// ghRepoDetail: 直连没有 webhook, timeline 总是 [], 不带 branches。
type ghRepoDetail struct {
	Repo     ghRepoSummary    `json:"repo"`
	Prs      []ghPr           `json:"prs"`
	Issues   []ghIssue        `json:"issues"`
	Runs     []ghRun          `json:"runs"`
	Timeline []ghTimelineItem `json:"timeline"`
}

type ghReposResult struct {
	Repos  []ghRepoSummary `json:"repos"`
	Synced bool            `json:"synced"`
}

type ghActivityItem struct {
	ID      string `json:"id"`
	Ts      int64  `json:"ts"`
	Kind    string `json:"kind"`
	Repo    string `json:"repo"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Commits int    `json:"commits,omitempty"`
	Action  string `json:"action,omitempty"`
}

type ghActivityStats struct {
	Pushes   int `json:"pushes"`
	Commits  int `json:"commits"`
	Prs      int `json:"prs"`
	Issues   int `json:"issues"`
	Comments int `json:"comments"`
	Repos    int `json:"repos"`
}

type ghDay struct {
	Day         string `json:"day"`
	Start       int64  `json:"start"`
	Commits     int    `json:"commits"`
	Pushes      int    `json:"pushes"`
	PrOpened    int    `json:"prOpened"`
	PrMerged    int    `json:"prMerged"`
	PrClosed    int    `json:"prClosed"`
	IssueOpened int    `json:"issueOpened"`
	IssueClosed int    `json:"issueClosed"`
	Reviews     int    `json:"reviews"`
	Comments    int    `json:"comments"`
}

type ghDailyResult struct {
	Login      string  `json:"login"`
	Days       []ghDay `json:"days"`
	OpenPrs    int     `json:"openPrs"`
	OpenIssues int     `json:"openIssues"`
	Streak     int     `json:"streak"`
	SyncedAt   int64   `json:"syncedAt,omitempty"`
}

type ghActivityResult struct {
	Login    string           `json:"login"`
	Since    int64            `json:"since"`
	Until    int64            `json:"until"`
	Items    []ghActivityItem `json:"items"`
	Stats    ghActivityStats  `json:"stats"`
	SyncedAt int64            `json:"syncedAt,omitempty"`
}

type ghTrendPoint struct {
	Label         string `json:"label"`
	Commits       int    `json:"commits"`
	PrOpened      int    `json:"prOpened"`
	PrMerged      int    `json:"prMerged"`
	PrClosed      int    `json:"prClosed"`
	IssueOpened   int    `json:"issueOpened"`
	IssueClosed   int    `json:"issueClosed"`
	IssueDropped  int    `json:"issueDropped"`
	PrComments    int    `json:"prComments"`
	IssueComments int    `json:"issueComments"`
	Reviews       int    `json:"reviews"`
}

type ghTrendSeries struct {
	Points   []ghTrendPoint `json:"points"`
	Received int            `json:"received"`
}

type ghFootprint struct {
	Repo        string `json:"repo"`
	URL         string `json:"url"`
	At          int64  `json:"at"`
	Description string `json:"description,omitempty"`
	Private     bool   `json:"private,omitempty"`
	Stars       *int   `json:"stars,omitempty"`
	Fork        bool   `json:"fork,omitempty"`
	Parent      string `json:"parent,omitempty"`
}

type ghTrendResult struct {
	Login    string        `json:"login"`
	Days     ghTrendSeries `json:"days"`
	Weeks    ghTrendSeries `json:"weeks"`
	Created  []ghFootprint `json:"created"`
	Starred  []ghFootprint `json:"starred"`
	Backfill struct {
		Done bool `json:"done"`
	} `json:"backfill"`
	SyncedAt int64 `json:"syncedAt,omitempty"`
}

// ---- 宽松读 JSON (map.ts 的 obj / s / num) ----

type jobj = map[string]any

func jo(v any) jobj {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return jobj{}
}

func jl(v any) []jobj {
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]jobj, 0, len(a))
	for _, x := range a {
		out = append(out, jo(x))
	}
	return out
}

func js(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	}
	return ""
}

func jn(v any) (float64, bool) {
	x, ok := v.(float64)
	if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
		return 0, false
	}
	return x, true
}

func jint(v any, def int) int {
	if x, ok := jn(v); ok {
		return int(x)
	}
	return def
}

// jms: Date.parse(s(v)) || 0
func jms(v any) int64 { return msOf(v, 0) }

func msOf(v any, fallback int64) int64 {
	t, err := time.Parse(time.RFC3339Nano, js(v))
	if err != nil {
		return fallback
	}
	return t.UnixMilli()
}

func joinNonEmpty(parts ...string) string {
	out := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}

func numStr(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func repoKey(repo string) string { return strings.ToLower(repo) }

// ---- map.ts ----

type ghForkInfo struct {
	Fork   bool
	Parent string
}

func forkOf(r jobj) ghForkInfo {
	if r["fork"] != true && r["isFork"] != true {
		return ghForkInfo{}
	}
	p := jo(r["parent"])
	parent := js(p["full_name"])
	if parent == "" {
		parent = js(p["nameWithOwner"])
	}
	return ghForkInfo{Fork: true, Parent: parent}
}

func ciStatus(status, conclusion string) string {
	switch status {
	case "queued", "in_progress", "requested", "waiting", "pending":
		return "running"
	}
	switch conclusion {
	case "success", "skipped", "neutral":
		return "success"
	case "failure", "timed_out", "startup_failure", "action_required":
		return "failure"
	case "cancelled":
		return "cancelled"
	}
	return "unknown"
}

func prOf(pr jobj, now int64) ghPr {
	return ghPr{Number: jint(pr["number"], 0), Title: js(pr["title"]), Author: js(jo(pr["user"])["login"]),
		URL: js(pr["html_url"]), Draft: pr["draft"] == true, UpdatedAt: msOf(pr["updated_at"], now)}
}

func issueOf(issue jobj, now int64) ghIssue {
	labels := []string{}
	if a, ok := issue["labels"].([]any); ok {
		for _, l := range a {
			name, ok := l.(string)
			if !ok {
				name = js(jo(l)["name"])
			}
			if name != "" {
				labels = append(labels, name)
			}
		}
	}
	return ghIssue{Number: jint(issue["number"], 0), Title: js(issue["title"]), Author: js(jo(issue["user"])["login"]),
		URL: js(issue["html_url"]), UpdatedAt: msOf(issue["updated_at"], now), Labels: labels}
}

func runOf(run jobj, now int64) ghRun {
	return ghRun{Workflow: js(run["name"]), Branch: js(run["head_branch"]), Status: ciStatus(js(run["status"]), js(run["conclusion"])),
		URL: js(run["html_url"]), At: msOf(run["updated_at"], now)}
}

// ---- store.ts: 仓库元信息与摘要 ----

// ghRepoMeta 是 RepoMeta 去掉 webhook 才有的 lastPush / branches。
type ghRepoMeta struct {
	Repo          string `json:"repo"`
	URL           string `json:"url"`
	Description   string `json:"description,omitempty"`
	Stars         int    `json:"stars"`
	OpenIssues    int    `json:"openIssues"`
	DefaultBranch string `json:"defaultBranch,omitempty"`
	Fork          bool   `json:"fork,omitempty"`
	Parent        string `json:"parent,omitempty"`
	UpdatedAt     int64  `json:"updatedAt"`
}

func emptyMeta(repo string, now int64) ghRepoMeta {
	return ghRepoMeta{Repo: repo, URL: ghWeb + "/" + repo, UpdatedAt: now}
}

// ghRepoData 是一个关注仓库存下来的全部: 元信息, 开着的 PR / Issue, 最近的 CI。
type ghRepoData struct {
	Meta   ghRepoMeta       `json:"meta"`
	Prs    []ghPr           `json:"prs"`
	Issues []ghIssue        `json:"issues"`
	Runs   map[string]ghRun `json:"runs"` // run id -> run, 留按 at 最新的 ghKeep 条
}

// putRuns: 按 run id 覆盖, 超过 ghKeep 条删最旧的。
func (d *ghRepoData) putRuns(runs map[string]ghRun) {
	if d.Runs == nil {
		d.Runs = map[string]ghRun{}
	}
	for id, r := range runs {
		d.Runs[id] = r
	}
	if len(d.Runs) <= ghKeep {
		return
	}
	ids := make([]string, 0, len(d.Runs))
	for id := range d.Runs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := d.Runs[ids[i]], d.Runs[ids[j]]
		if a.At != b.At {
			return a.At > b.At
		}
		return ids[i] > ids[j]
	})
	for _, id := range ids[ghKeep:] {
		delete(d.Runs, id)
	}
}

// runs: 最新的在前, 最多 ghKeep 条。
func (d *ghRepoData) runs() []ghRun {
	out := make([]ghRun, 0, len(d.Runs))
	ids := make([]string, 0, len(d.Runs))
	for id := range d.Runs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := d.Runs[ids[i]], d.Runs[ids[j]]
		if a.At != b.At {
			return a.At > b.At
		}
		return ids[i] > ids[j]
	})
	for _, id := range ids {
		out = append(out, d.Runs[id])
	}
	if len(out) > ghKeep {
		out = out[:ghKeep]
	}
	return out
}

func summaryOf(meta ghRepoMeta, d *ghRepoData) ghRepoSummary {
	out := ghRepoSummary{Repo: meta.Repo, URL: meta.URL, Stars: meta.Stars, OpenIssues: meta.OpenIssues, UpdatedAt: meta.UpdatedAt,
		Description: meta.Description, DefaultBranch: meta.DefaultBranch}
	if meta.Fork {
		out.Fork = true
		out.Parent = meta.Parent
	}
	if d != nil {
		out.OpenPrs = len(d.Prs)
		if runs := d.runs(); len(runs) > 0 {
			r := runs[0]
			out.CI = &ghCi{Status: r.Status, Workflow: r.Workflow, Branch: r.Branch, URL: r.URL, At: r.At}
		}
	}
	return out
}

func detailOf(meta ghRepoMeta, d *ghRepoData) ghRepoDetail {
	out := ghRepoDetail{Repo: summaryOf(meta, d), Prs: []ghPr{}, Issues: []ghIssue{}, Runs: []ghRun{}, Timeline: []ghTimelineItem{}}
	if d == nil {
		return out
	}
	out.Prs = append(out.Prs, d.Prs...)
	sort.SliceStable(out.Prs, func(i, j int) bool { return out.Prs[i].Number > out.Prs[j].Number })
	out.Issues = append(out.Issues, d.Issues...)
	sort.SliceStable(out.Issues, func(i, j int) bool { return out.Issues[i].Number > out.Issues[j].Number })
	out.Runs = d.runs()
	return out
}

// repoFromREST: sync.ts syncRepo 的映射部分; old 为已存的元信息 (没有为 nil)。
func repoFromREST(repo string, info any, pulls, issues, runs any, old *ghRepoMeta, now int64) ghRepoData {
	r := jo(info)
	full := js(r["full_name"])
	if full == "" {
		full = repo
	}
	meta := emptyMeta(full, now)
	if old != nil {
		meta = *old
	}
	meta.Repo = full
	if u := js(r["html_url"]); u != "" {
		meta.URL = u
	}
	if n, ok := jn(r["stargazers_count"]); ok {
		meta.Stars = int(n)
	}
	meta.Description = js(r["description"])
	if b := js(r["default_branch"]); b != "" {
		meta.DefaultBranch = b
	}
	f := forkOf(r)
	meta.Fork, meta.Parent = f.Fork, f.Parent
	d := ghRepoData{Prs: []ghPr{}, Issues: []ghIssue{}, Runs: map[string]ghRun{}}
	for _, p := range jl(pulls) {
		d.Prs = append(d.Prs, prOf(p, now))
	}
	// /issues 接口会混入 PR, 带 pull_request 字段的要排除
	for _, i := range jl(issues) {
		if _, isPR := i["pull_request"]; isPR {
			continue
		}
		d.Issues = append(d.Issues, issueOf(i, now))
	}
	rs := map[string]ghRun{}
	for _, run := range jl(jo(runs)["workflow_runs"]) {
		if id := js(run["id"]); id != "" {
			rs[id] = runOf(run, now)
		}
	}
	d.putRuns(rs)
	meta.OpenIssues = len(d.Issues)
	// 只有同步时间变了就不改 updatedAt (sync.ts #169), 6 小时内保持原值
	same := false
	if old != nil {
		a, b := meta, *old
		a.UpdatedAt, b.UpdatedAt = 0, 0
		same = a == b
	}
	if !(same && now-old.UpdatedAt < ghMetaTouchMS) {
		meta.UpdatedAt = now
	}
	d.Meta = meta
	return d
}

// ---- trend-fetch.ts ----

const ghTrendItem = `id number url createdAt updatedAt closedAt repository { nameWithOwner } comments { totalCount }`

// Issue 多要关闭原因 (#145): 不计划做 / 重复算 "未完成就关"
const ghTrendIssue = ghTrendItem + ` stateReason`

var ghTrendMine = `issueContributions(first: ` + itoa(ghTrendPage) + `, after: $ia, orderBy: { direction: DESC }) @include(if: $bi) { ...Ic }
      pullRequestContributions(first: ` + itoa(ghTrendPage) + `, after: $pa, orderBy: { direction: DESC }) @include(if: $bp) { ...Pc }`

// ghTrendQuery 与 trend-fetch.ts 的 TREND_QUERY 逐字相同 (插值后)。
var ghTrendQuery = `query($from: DateTime!, $to: DateTime!, $full: Boolean!, $older: Boolean!, $before: String, $back: Boolean!, $bi: Boolean!, $bp: Boolean!, $ia: String, $pa: String) {
  viewer {
    contributionsCollection(from: $from, to: $to) @include(if: $full) {
      commitContributionsByRepository(maxRepositories: 100) { repository { nameWithOwner } contributions(first: 100, orderBy: { field: OCCURRED_AT, direction: DESC }) { nodes { occurredAt commitCount } } }
      pullRequestReviewContributions(first: 100, orderBy: { direction: DESC }) { nodes { occurredAt pullRequestReview { url } pullRequest { number repository { nameWithOwner } } } }
    }
    back: contributionsCollection(from: $from, to: $to) @include(if: $back) {
      ` + ghTrendMine + `
    }
    created: repositories(first: ` + itoa(ghFootprintMax) + `, ownerAffiliations: [OWNER], orderBy: { field: CREATED_AT, direction: DESC }) @include(if: $full) { nodes { nameWithOwner url description isPrivate isFork createdAt parent { nameWithOwner } } }
    starredRepositories(first: 50, orderBy: { field: STARRED_AT, direction: DESC }) @include(if: $full) { edges { starredAt node { nameWithOwner url description stargazerCount } } }
    myIssues: issues(first: ` + itoa(ghTrendRecent) + `, orderBy: { field: UPDATED_AT, direction: DESC }) @include(if: $full) { nodes { ` + ghTrendIssue + ` } }
    myPrs: pullRequests(first: ` + itoa(ghTrendRecent) + `, orderBy: { field: UPDATED_AT, direction: DESC }) @include(if: $full) { nodes { ` + ghTrendItem + ` mergedAt } }
    recent: issueComments(last: 100) @include(if: $full) { ...Cmt }
    older: issueComments(last: 100, before: $before) @include(if: $older) { ...Cmt }
  }
}
fragment Cmt on IssueCommentConnection { pageInfo { startCursor hasPreviousPage } nodes { id createdAt url pullRequest { number } repository { nameWithOwner } } }
fragment Ic on CreatedIssueContributionConnection { pageInfo { endCursor hasNextPage } nodes { occurredAt issue { ` + ghTrendIssue + ` } } }
fragment Pc on CreatedPullRequestContributionConnection { pageInfo { endCursor hasNextPage } nodes { occurredAt pullRequest { ` + ghTrendItem + ` mergedAt } } }`

// trendBody 是 TrendRow.body: 各种行只用到其中几个字段。
//
//	issue / pr: repo n url c(开) cm(评论数) x(关) no(未完成就关) m(合入)
//	cmt: repo pr url; commit: repo day n; review: repo n url
//	repo: repo url d p(私有) f(fork) up(上游); star: repo url d s(星数)
type trendBody struct {
	Repo string `json:"repo,omitempty"`
	N    int    `json:"n,omitempty"`
	URL  string `json:"url,omitempty"`
	C    int64  `json:"c,omitempty"`
	CM   int    `json:"cm,omitempty"`
	X    int64  `json:"x,omitempty"`
	No   bool   `json:"no,omitempty"`
	M    int64  `json:"m,omitempty"`
	PR   bool   `json:"pr,omitempty"`
	Day  string `json:"day,omitempty"`
	D    string `json:"d,omitempty"`
	P    bool   `json:"p,omitempty"`
	F    bool   `json:"f,omitempty"`
	Up   string `json:"up,omitempty"`
	S    *int   `json:"s,omitempty"`
}

// trendRow: 一行一件事, k 唯一。
type trendRow struct {
	K    string    `json:"k"`
	Kind string    `json:"kind"` // issue | pr | cmt | commit | review | repo | star
	Ts   int64     `json:"ts"`
	Body trendBody `json:"body"`
}

type trendBack struct {
	After  string
	More   bool
	Oldest int64 // 0 为没有
}

type trendCmt struct {
	Before string
	More   bool
	Oldest int64
}

type trendPage struct {
	Rows []trendRow
	Full bool
	Cmt  *trendCmt
	IC   *trendBack
	PC   *trendBack
}

func trendRepoOf(v any) string { return js(jo(v)["nameWithOwner"]) }

func trendItemRow(n jobj) *trendRow {
	id := js(n["id"])
	repo := trendRepoOf(n["repository"])
	c := jms(n["createdAt"])
	if id == "" || repo == "" || c == 0 {
		return nil
	}
	_, hasMerged := n["mergedAt"]
	pr := strings.HasPrefix(id, "PR_") || hasMerged
	x := jms(n["closedAt"])
	m := jms(n["mergedAt"])
	b := trendBody{Repo: repo, N: jint(n["number"], 0), URL: js(n["url"]), C: c, CM: jint(jo(n["comments"])["totalCount"], 0)}
	if x != 0 {
		b.X = x
		if r := js(n["stateReason"]); r == "NOT_PLANNED" || r == "DUPLICATE" {
			b.No = true
		}
	}
	if m != 0 {
		b.M = m
	}
	kind := "issue"
	if pr {
		kind = "pr"
	}
	// ts 取最后一次动静: 很早开的 Issue 最近才关, 也要留在窗口里
	return &trendRow{K: id, Kind: kind, Ts: max(c, x, m), Body: b}
}

func trendCmtRows(conn jobj) []trendRow {
	var out []trendRow
	for _, n := range jl(conn["nodes"]) {
		id := js(n["id"])
		ts := jms(n["createdAt"])
		if id != "" && ts != 0 {
			out = append(out, trendRow{K: id, Kind: "cmt", Ts: ts, Body: trendBody{Repo: trendRepoOf(n["repository"]), PR: n["pullRequest"] != nil, URL: js(n["url"])}})
		}
	}
	return out
}

func trendMineOf(conn any, field string, rows *[]trendRow) *trendBack {
	if conn == nil {
		return nil
	}
	c := jo(conn)
	var oldest int64
	for _, n := range jl(c["nodes"]) {
		if r := trendItemRow(jo(n[field])); r != nil {
			*rows = append(*rows, *r)
		}
		if t := jms(n["occurredAt"]); t != 0 && (oldest == 0 || t < oldest) {
			oldest = t
		}
	}
	pi := jo(c["pageInfo"])
	return &trendBack{More: pi["hasNextPage"] == true, After: js(pi["endCursor"]), Oldest: oldest}
}

// parseTrend: GraphQL 的 data → 行与翻页游标。
func parseTrend(data jobj, full bool) trendPage {
	v := jo(data["viewer"])
	var rows []trendRow
	cc := jo(v["contributionsCollection"])
	for _, r := range jl(cc["commitContributionsByRepository"]) {
		repo := trendRepoOf(r["repository"])
		for _, n := range jl(jo(r["contributions"])["nodes"]) {
			// occurredAt 是那天 (提交者本地日期) 的零点换算, 取 UTC 日期就是 GitHub 日历上的那天
			day := js(n["occurredAt"])
			if len(day) > 10 {
				day = day[:10]
			}
			count := jint(n["commitCount"], 0)
			if repo != "" && day != "" && count > 0 {
				rows = append(rows, trendRow{K: "c:" + repo + ":" + day, Kind: "commit", Ts: jms(n["occurredAt"]), Body: trendBody{Repo: repo, Day: day, N: count}})
			}
		}
	}
	for _, n := range jl(jo(cc["pullRequestReviewContributions"])["nodes"]) {
		url := js(jo(n["pullRequestReview"])["url"])
		pr := jo(n["pullRequest"])
		if url != "" {
			rows = append(rows, trendRow{K: "r:" + url, Kind: "review", Ts: jms(n["occurredAt"]), Body: trendBody{Repo: trendRepoOf(pr["repository"]), N: jint(pr["number"], 0), URL: url}})
		}
	}
	for _, r := range jl(jo(v["created"])["nodes"]) {
		repo := trendRepoOf(r)
		f := forkOf(r)
		b := trendBody{Repo: repo, URL: js(r["url"]), D: js(r["description"]), P: r["isPrivate"] == true, F: f.Fork, Up: f.Parent}
		if repo != "" {
			rows = append(rows, trendRow{K: "new:" + repo, Kind: "repo", Ts: jms(r["createdAt"]), Body: b})
		}
	}
	for _, e := range jl(jo(v["starredRepositories"])["edges"]) {
		r := jo(e["node"])
		repo := trendRepoOf(r)
		if repo != "" {
			s := jint(r["stargazerCount"], 0)
			rows = append(rows, trendRow{K: "star:" + repo, Kind: "star", Ts: jms(e["starredAt"]), Body: trendBody{Repo: repo, URL: js(r["url"]), D: js(r["description"]), S: &s}})
		}
	}
	rows = append(rows, trendCmtRows(jo(v["recent"]))...)
	older := jo(v["older"])
	rows = append(rows, trendCmtRows(older)...)
	for _, n := range append(jl(jo(v["myIssues"])["nodes"]), jl(jo(v["myPrs"])["nodes"])...) {
		if r := trendItemRow(n); r != nil {
			rows = append(rows, *r)
		}
	}
	page := trendPage{Full: full}
	back := jo(v["back"])
	page.IC = trendMineOf(back["issueContributions"], "issue", &rows)
	page.PC = trendMineOf(back["pullRequestContributions"], "pullRequest", &rows)
	// 同一个 Issue / PR 可能同时在贡献集合与最近更新列表里, 按 k 去重 (后来的覆盖, 位置取第一次)
	idx := map[string]int{}
	for _, r := range rows {
		if i, ok := idx[r.K]; ok {
			page.Rows[i] = r
			continue
		}
		idx[r.K] = len(page.Rows)
		page.Rows = append(page.Rows, r)
	}
	// 往前翻评论: 完整页从最近一页的开头起, 之后从上一页的开头起
	_, hasOlder := v["older"]
	_, hasRecent := v["recent"]
	if hasOlder || hasRecent {
		conn := older
		if !hasOlder {
			conn = jo(v["recent"])
		}
		pi := jo(conn["pageInfo"])
		var oldest int64
		for _, r := range trendCmtRows(conn) {
			if oldest == 0 || r.Ts < oldest {
				oldest = r.Ts
			}
		}
		page.Cmt = &trendCmt{More: pi["hasPreviousPage"] == true, Before: js(pi["startCursor"]), Oldest: oldest}
	}
	return page
}

// ---- trend.ts: 翻页状态 ----

// ghTrendState: ia / pa 是贡献集合里我开的 Issue / PR 往前翻的游标。
type ghTrendState struct {
	At      int64  `json:"at,omitempty"`
	Before  string `json:"before,omitempty"`
	CmtDone bool   `json:"cmtDone"`
	IA      string `json:"ia,omitempty"`
	PA      string `json:"pa,omitempty"`
	IDone   bool   `json:"iDone,omitempty"`
	PDone   bool   `json:"pDone,omitempty"`
}

func ghISO(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05Z") }

// trendVars: 第 full 页带全部, 之后只往前翻; 什么都不用翻时返回 nil。
func trendVars(st *ghTrendState, now int64, full bool) map[string]any {
	older := !st.CmtDone && st.Before != ""
	bi, bp := !st.IDone, !st.PDone
	if !full && !older && !bi && !bp {
		return nil
	}
	// to 放到明天: 今天的提交在 GitHub 那边记在 "今天 (提交者本地日期) 太平洋零点", 可能晚于现在
	v := map[string]any{"from": ghISO(now - ghTrendKeepMS), "to": ghISO(now + ghDayMS), "full": full, "older": older, "back": bi || bp, "bi": bi, "bp": bp}
	if older {
		v["before"] = st.Before
	}
	if bi && st.IA != "" {
		v["ia"] = st.IA
	}
	if bp && st.PA != "" {
		v["pa"] = st.PA
	}
	return v
}

func trendAdvance(st *ghTrendState, page trendPage, now int64) {
	step := func(b *trendBack, done bool, set func(after string, done bool)) {
		if b == nil || done {
			return
		}
		set(b.After, !b.More || b.After == "" || (b.Oldest != 0 && b.Oldest < now-ghTrendHorizonMS))
	}
	step(page.IC, st.IDone, func(a string, d bool) {
		if a != "" {
			st.IA = a
		}
		st.IDone = d
	})
	step(page.PC, st.PDone, func(a string, d bool) {
		if a != "" {
			st.PA = a
		}
		st.PDone = d
	})
	c := page.Cmt
	if c == nil || st.CmtDone {
		return
	}
	if c.Before != "" {
		st.Before = c.Before
	}
	if !c.More || (c.Oldest != 0 && c.Oldest < now-ghTrendHorizonMS) {
		st.CmtDone = true
	}
}

// trendDone: 评论与我开的 Issue / PR 都翻到底。
func trendDone(st ghTrendState) bool { return st.CmtDone && st.IDone && st.PDone }

// ---- trend-store.ts: put 语义, 存储换成一个 map ----

func trendKept(kind string) bool { return kind == "repo" || kind == "star" }

// 周一起的周号 (1970-01-01 是周四); weekEnd 是下一周的第一毫秒
func trendWeekOf(ts int64) int64 { return floorDiv(floorDiv(ts, ghDayMS)+3, ghWeek) }
func trendWeekEnd(w int64) int64 { return ((w+1)*ghWeek - 3) * ghDayMS }

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// trendPut: 按 k 去重, 内容没变不算; full 时删掉这次没出现的新建仓库 / star;
// 超出保留期的行 (新建仓库 / star 除外) 不收; 过期整周一起删。返回变了的行数。
func trendPut(all map[string]trendRow, rows []trendRow, full bool, now int64) int {
	cut := now - ghTrendKeepMS
	n := 0
	for _, r := range rows {
		if r.Ts < cut && !trendKept(r.Kind) {
			continue
		}
		o, ok := all[r.K]
		if ok && o.Ts == r.Ts && reflect.DeepEqual(o.Body, r.Body) {
			continue
		}
		if ok {
			r.Kind = o.Kind
		}
		all[r.K] = r
		n++
	}
	if full {
		keep := map[string]bool{}
		for _, r := range rows {
			if trendKept(r.Kind) {
				keep[r.Kind+"\x01"+r.K] = true
			}
		}
		for k, r := range all {
			if trendKept(r.Kind) && !keep[r.Kind+"\x01"+r.K] {
				delete(all, k)
				n++
			}
		}
	}
	for k, r := range all {
		if !trendKept(r.Kind) && trendWeekEnd(trendWeekOf(r.Ts)) <= cut {
			delete(all, k)
			n++
		}
	}
	return n
}

func trendSinceRows(all map[string]trendRow, ts int64) []trendRow {
	out := []trendRow{}
	for _, r := range all {
		if r.Ts >= ts {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].K < out[j].K })
	return out
}

func trendFootprints(all map[string]trendRow, kind string) []trendRow {
	var list []trendRow
	for _, r := range all {
		if r.Kind == kind {
			list = append(list, r)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Ts != list[j].Ts {
			return list[i].Ts > list[j].Ts
		}
		return list[i].K < list[j].K
	})
	if len(list) > ghFootprintMax {
		list = list[:ghFootprintMax]
	}
	return list
}

// ---- trend.ts: 折线 ----

type trendEvent struct {
	date  string
	field string
	n     int
}

// eventsOf: 一行拆成 (日期, 字段, 数): 提交直接用 GitHub 给的日期, 其余按 labelOf 换成本地日期。
func eventsOf(r trendRow, labelOf func(int64) string) []trendEvent {
	b := r.Body
	t := func(v int64) string {
		if v > 0 {
			return labelOf(v)
		}
		return ""
	}
	var out []trendEvent
	add := func(d, f string, n int) {
		if d != "" {
			out = append(out, trendEvent{d, f, n})
		}
	}
	switch r.Kind {
	case "commit":
		add(b.Day, "commits", b.N)
	case "issue":
		add(t(b.C), "issueOpened", 1)
		if b.No {
			add(t(b.X), "issueDropped", 1)
		} else {
			add(t(b.X), "issueClosed", 1)
		}
	case "pr":
		add(t(b.C), "prOpened", 1)
		if b.M != 0 {
			add(t(b.M), "prMerged", 1)
		} else {
			add(t(b.X), "prClosed", 1)
		}
	case "cmt":
		if b.PR {
			add(labelOf(r.Ts), "prComments", 1)
		} else {
			add(labelOf(r.Ts), "issueComments", 1)
		}
	case "review":
		add(labelOf(r.Ts), "reviews", 1)
	}
	return out
}

func (p *ghTrendPoint) add(field string, n int) {
	switch field {
	case "commits":
		p.Commits += n
	case "prOpened":
		p.PrOpened += n
	case "prMerged":
		p.PrMerged += n
	case "prClosed":
		p.PrClosed += n
	case "issueOpened":
		p.IssueOpened += n
	case "issueClosed":
		p.IssueClosed += n
	case "issueDropped":
		p.IssueDropped += n
	case "prComments":
		p.PrComments += n
	case "issueComments":
		p.IssueComments += n
	case "reviews":
		p.Reviews += n
	}
}

// seriesOf: 按 slot (日期 → 第几格, 不在范围内为 -1) 累加; received 是范围内新开的 Issue / PR 收到的评论总数。
func seriesOf(rows []trendRow, labels []string, slot func(string) int, labelOf func(int64) string) ghTrendSeries {
	points := make([]ghTrendPoint, len(labels))
	for i, l := range labels {
		points[i].Label = l
	}
	received := 0
	for _, r := range rows {
		for _, e := range eventsOf(r, labelOf) {
			if i := slot(e.date); i >= 0 && i < len(points) {
				points[i].add(e.field, e.n)
			}
		}
		if (r.Kind == "issue" || r.Kind == "pr") && slot(labelOf(r.Body.C)) >= 0 {
			received += r.Body.CM
		}
	}
	return ghTrendSeries{Points: points, Received: received}
}

func ghDayNo(date string) int64 {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return 0
	}
	return floorDiv(t.UnixMilli(), ghDayMS)
}

func ghDateOfDayNo(n int64) string { return time.UnixMilli(n * ghDayMS).UTC().Format("2006-01-02") }

// lastDates: 从 today 往前 n 天的日期, 从早到晚。
func lastDates(today string, n int) []string {
	base := ghDayNo(today)
	out := make([]string, n)
	for k := 0; k < n; k++ {
		out[k] = ghDateOfDayNo(base - int64(n-1-k))
	}
	return out
}

// dateIn: ts 在 loc 下的日期 YYYY-MM-DD。
func dateIn(ts int64, loc *time.Location) string {
	return time.UnixMilli(ts).In(loc).Format("2006-01-02")
}

// trendOf: 最近 14 天 (按天) 与最近 12 周 (周一起, 按周), today 为本地日期。
func trendOf(rows []trendRow, today string, labelOf func(int64) string) (ghTrendSeries, ghTrendSeries) {
	days := lastDates(today, ghTrendDays)
	first := ghDayNo(days[0])
	daySeries := seriesOf(rows, days, func(d string) int {
		i := ghDayNo(d) - first
		if i >= 0 && i < ghTrendDays {
			return int(i)
		}
		return -1
	}, labelOf)
	tn := ghDayNo(today)
	wd := int64(time.UnixMilli(tn * ghDayMS).UTC().Weekday())
	monday := tn - (wd+6)%ghWeek
	w0 := monday - (ghTrendWeeks-1)*ghWeek
	weeks := make([]string, ghTrendWeeks)
	for k := range weeks {
		weeks[k] = ghDateOfDayNo(w0 + int64(k)*ghWeek)
	}
	weekSeries := seriesOf(rows, weeks, func(d string) int {
		n := ghDayNo(d) - w0
		if n >= 0 && n <= tn-w0 {
			return int(n / ghWeek)
		}
		return -1
	}, labelOf)
	return daySeries, weekSeries
}

// trendSince: 窗口内最早要读的行: 12 周的第一天往前一天, 防时区差。
func trendSince(now int64) int64 { return now - (ghTrendWeeks*ghWeek+1)*ghDayMS }

func footprintOf(r trendRow) ghFootprint {
	b := r.Body
	f := ghFootprint{Repo: b.Repo, URL: b.URL, At: r.Ts, Description: b.D, Private: b.P, Stars: b.S}
	if b.F {
		f.Fork = true
		f.Parent = b.Up
	}
	return f
}

// ---- activity.ts ----

var ghActions = map[string]string{"opened": "打开", "closed": "关闭", "merged": "合并", "reopened": "重新打开", "created": "创建", "published": "发布", "edited": "编辑"}

func ghVerb(a string) string {
	if v, ok := ghActions[a]; ok {
		return v
	}
	return a
}

// activityOf: GitHub 用户事件 → 一行动态; 2025 年起事件载荷精简 (推送不带提交, PR 不带标题), 缺的字段用分支与编号补。
func activityOf(e jobj) *ghActivityItem {
	id := js(e["id"])
	repo := js(jo(e["repo"])["name"])
	if id == "" || repo == "" {
		return nil
	}
	p := jo(e["payload"])
	repoURL := ghWeb + "/" + repo
	item := func(kind, title, url string) *ghActivityItem {
		return &ghActivityItem{ID: id, Ts: jms(e["created_at"]), Repo: repo, Kind: kind, Title: title, URL: url}
	}
	pr := jo(p["pull_request"])
	issue := jo(p["issue"])
	prNo, hasPrNo := jn(p["number"])
	if !hasPrNo {
		prNo, hasPrNo = jn(pr["number"])
	}
	prNoStr := ""
	if hasPrNo {
		prNoStr = numStr(prNo)
	}
	prURL := js(pr["html_url"])
	if prURL == "" {
		prURL = repoURL
		if hasPrNo && prNo != 0 {
			prURL = repoURL + "/pull/" + prNoStr
		}
	}
	prRefs := ""
	if h, b := js(jo(pr["head"])["ref"]), js(jo(pr["base"])["ref"]); h != "" && b != "" {
		prRefs = "(" + h + " → " + b + ")"
	}
	or := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	switch js(e["type"]) {
	case "PushEvent":
		branch := strings.TrimPrefix(js(p["ref"]), "refs/heads/")
		commits := 0
		if n, ok := jn(p["size"]); ok {
			commits = int(n)
		} else if a, ok := p["commits"].([]any); ok {
			commits = len(a)
		}
		head, before := js(p["head"]), js(p["before"])
		msg := ""
		if a, ok := p["commits"].([]any); ok && len(a) > 0 {
			msg = strings.SplitN(js(jo(a[len(a)-1])["message"]), "\n", 2)[0]
		}
		title := "推送到 " + branch
		if commits != 0 {
			title += " (" + itoa(commits) + " 个提交)"
		}
		if msg != "" {
			title += ": " + msg
		}
		url := repoURL
		if before != "" && head != "" {
			url = repoURL + "/compare/" + clip12(before) + "..." + clip12(head)
		} else if head != "" {
			url = repoURL + "/commit/" + head
		}
		it := item("push", title, url)
		it.Commits = commits
		return it
	case "PullRequestEvent":
		action := js(p["action"])
		if action == "closed" && pr["merged"] == true {
			action = "merged"
		}
		it := item("pr", joinNonEmpty(ghVerb(action), "PR #"+prNoStr, or(js(pr["title"]), prRefs)), prURL)
		it.Action = action
		return it
	case "PullRequestReviewEvent":
		return item("review", joinNonEmpty("评审", "PR #"+prNoStr, js(pr["title"])), or(js(jo(p["review"])["html_url"]), prURL))
	case "PullRequestReviewCommentEvent", "IssueCommentEvent", "CommitCommentEvent":
		c := jo(p["comment"])
		target := ""
		if n, ok := jn(issue["number"]); ok {
			if n != 0 {
				target = "#" + numStr(n)
			}
		} else if hasPrNo && prNo != 0 {
			target = "#" + prNoStr
		}
		return item("comment", joinNonEmpty("评论", target, or(js(issue["title"]), js(pr["title"]))), or(js(c["html_url"]), repoURL))
	case "IssuesEvent":
		n, ok := jn(issue["number"])
		if !ok {
			n, ok = jn(p["number"])
		}
		nStr := ""
		if ok {
			nStr = numStr(n)
		}
		url := js(issue["html_url"])
		if url == "" {
			url = repoURL
			if ok && n != 0 {
				url = repoURL + "/issues/" + nStr
			}
		}
		action := js(p["action"])
		it := item("issue", joinNonEmpty(ghVerb(action), "Issue #"+nStr, js(issue["title"])), url)
		it.Action = action
		return it
	case "CreateEvent":
		return item("create", joinNonEmpty("创建", js(p["ref_type"]), js(p["ref"])), repoURL)
	case "DeleteEvent":
		return item("delete", joinNonEmpty("删除", js(p["ref_type"]), js(p["ref"])), repoURL)
	case "ReleaseEvent":
		r := jo(p["release"])
		return item("release", "发布 "+or(js(r["tag_name"]), js(r["name"])), or(js(r["html_url"]), repoURL))
	case "WatchEvent":
		return item("star", "加星", repoURL)
	case "ForkEvent":
		return item("fork", "Fork", or(js(jo(p["forkee"])["html_url"]), repoURL))
	}
	return item("other", strings.TrimSuffix(js(e["type"]), "Event"), repoURL)
}

func clip12(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func statsOf(items []ghActivityItem) ghActivityStats {
	repos := map[string]bool{}
	var st ghActivityStats
	for _, i := range items {
		repos[i.Repo] = true
		switch i.Kind {
		case "push":
			st.Pushes++
			st.Commits += i.Commits
		case "pr", "review":
			st.Prs++
		case "issue":
			st.Issues++
		case "comment":
			st.Comments++
		}
	}
	st.Repos = len(repos)
	return st
}

// activityRange: ts 在 [since, until) 的动态, 新的在前, 最多 500 条。
func activityRange(all map[string]ghActivityItem, since, until int64) []ghActivityItem {
	out := []ghActivityItem{}
	for _, i := range all {
		if i.Ts >= since && i.Ts < until {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Ts != out[b].Ts {
			return out[a].Ts > out[b].Ts
		}
		return out[a].ID > out[b].ID
	})
	if len(out) > ghActivityLimit {
		out = out[:ghActivityLimit]
	}
	return out
}

// activityAdd: 按 id 覆盖, 删掉 30 天前的。
func activityAdd(all map[string]ghActivityItem, items []ghActivityItem, now int64) {
	for _, i := range items {
		all[i.ID] = i
	}
	for id, i := range all {
		if i.Ts < now-ghActivityKeepMS {
			delete(all, id)
		}
	}
}

// ---- daily.ts (tz 为东区分钟数, 与 Hub 一样) ----

var ghVerbs = [][2]string{{"合并", "merged"}, {"关闭", "closed"}, {"重新打开", "reopened"}, {"打开", "opened"}}

func actionOf(i ghActivityItem) string {
	if i.Action != "" {
		return i.Action
	}
	for _, v := range ghVerbs {
		if strings.HasPrefix(i.Title, v[0]) {
			return v[1]
		}
	}
	return ""
}

// ghDayStart: 当天零点 (按客户端时区, tz 为东区分钟数)。
func ghDayStart(ts int64, tz float64) int64 {
	off := int64(tz * float64(ghMinMS))
	return floorDiv(ts+off, ghDayMS)*ghDayMS - off
}

func ghDayLabel(start int64, tz float64) string {
	return time.UnixMilli(start + int64(tz*float64(ghMinMS))).UTC().Format("2006-01-02")
}

// dailyOf: 把动态按天累加; 推送没带提交数时按 1 个算。返回从早到晚 days 天。
func dailyOf(items []ghActivityItem, now int64, days int, tz float64) []ghDay {
	today := ghDayStart(now, tz)
	out := make([]ghDay, days)
	for k := range out {
		st := today - int64(days-1-k)*ghDayMS
		out[k] = ghDay{Day: ghDayLabel(st, tz), Start: st}
	}
	first := today
	if days > 0 {
		first = out[0].Start
	}
	for _, i := range items {
		idx := floorDiv(ghDayStart(i.Ts, tz)-first, ghDayMS)
		if idx < 0 || idx >= int64(days) {
			continue
		}
		d := &out[idx]
		a := actionOf(i)
		switch i.Kind {
		case "push":
			d.Pushes++
			if i.Commits != 0 {
				d.Commits += i.Commits
			} else {
				d.Commits++
			}
		case "pr":
			switch a {
			case "merged":
				d.PrMerged++
			case "closed":
				d.PrClosed++
			case "opened", "reopened":
				d.PrOpened++
			}
		case "issue":
			switch a {
			case "closed":
				d.IssueClosed++
			case "opened", "reopened":
				d.IssueOpened++
			}
		case "review":
			d.Reviews++
		case "comment":
			d.Comments++
		}
	}
	return out
}

func dayBusy(d ghDay) bool {
	return d.Pushes+d.PrOpened+d.PrMerged+d.PrClosed+d.IssueOpened+d.IssueClosed+d.Reviews+d.Comments > 0
}

// streakOf: 连续活跃天数: 今天还没动静时从昨天往回数, 不算断。
func streakOf(days []ghDay) int {
	n := 0
	for k := len(days) - 1; k >= 0; k-- {
		if dayBusy(days[k]) {
			n++
		} else if k != len(days)-1 {
			break
		}
	}
	return n
}

// dailyFromTrend: 走势同步过后, 提交 / PR / Issue / 评审 / 评论改用走势表的数, 推送次数仍来自动态 (acct.ts)。
func dailyFromTrend(list []ghDay, rows []trendRow, tz float64) {
	labelOf := func(ts int64) string { return ghDayLabel(ts, tz) }
	idx := map[string]int{}
	labels := make([]string, len(list))
	for i, d := range list {
		idx[d.Day] = i
		labels[i] = d.Day
	}
	s := seriesOf(rows, labels, func(d string) int {
		if i, ok := idx[d]; ok {
			return i
		}
		return -1
	}, labelOf)
	for i, p := range s.Points {
		d := &list[i]
		d.Commits, d.PrOpened, d.PrMerged, d.PrClosed = p.Commits, p.PrOpened, p.PrMerged, p.PrClosed
		d.IssueOpened, d.IssueClosed, d.Reviews, d.Comments = p.IssueOpened, p.IssueClosed+p.IssueDropped, p.Reviews, p.PrComments+p.IssueComments
	}
}
