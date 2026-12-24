package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// 测试里 AgentHandler 不起 GitHub 直连的后台循环, 免得去跑真的 gh。
func init() { ghDirectAutostart = false }

var ghTestNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

const ghOrigin = "https://aioa.woa.qzz.io"

var ghPaths = []string{
	"/v1/github/repos",
	"/v1/github/repos/o/a",
	"/v1/github/daily?days=14&tz=480",
	"/v1/github/trend?tz=Asia%2FShanghai",
	"/v1/github/activity",
}

const ghFixRepo = `{"full_name":"o/a","html_url":"https://github.com/o/a","stargazers_count":5,"description":"A repo","default_branch":"main","fork":true,"parent":{"full_name":"up/a"}}`
const ghFixPulls = `[{"number":3,"title":"Add x","user":{"login":"bob"},"html_url":"https://github.com/o/a/pull/3","draft":false,"updated_at":"2026-12-23T10:00:00Z"}]`
const ghFixIssues = `[{"number":4,"title":"Bug","user":{"login":"amy"},"html_url":"https://github.com/o/a/issues/4","updated_at":"2026-12-23T09:00:00Z","labels":[{"name":"bug"},"p1"]},
 {"number":3,"title":"Add x","pull_request":{"url":"x"}}]`
const ghFixRuns = `{"workflow_runs":[{"id":11,"name":"ci","head_branch":"main","status":"completed","conclusion":"success","html_url":"https://github.com/o/a/actions/runs/11","updated_at":"2026-12-23T11:00:00Z"},
 {"id":12,"name":"ci","head_branch":"feat","status":"in_progress","conclusion":null,"html_url":"https://github.com/o/a/actions/runs/12","updated_at":"2026-12-24T11:00:00Z"}]}`
const ghFixEvents = `[
 {"id":"e1","type":"PushEvent","repo":{"name":"o/a"},"created_at":"2026-12-23T03:00:00Z","payload":{"ref":"refs/heads/main","size":2,"head":"abcdef1234567890","before":"0123456789abcdef","commits":[{"message":"first"},{"message":"fix: bug\n\nbody"}]}},
 {"id":"e2","type":"PullRequestEvent","repo":{"name":"o/a"},"created_at":"2026-12-22T03:00:00Z","payload":{"action":"closed","number":7,"pull_request":{"merged":true,"title":"Add x","html_url":"https://github.com/o/a/pull/7"}}},
 {"id":"e3","type":"PullRequestEvent","repo":{"name":"o/a"},"created_at":"2026-12-22T04:00:00Z","payload":{"action":"opened","number":8,"pull_request":{"head":{"ref":"feat"},"base":{"ref":"main"}}}}
]`
const ghFixTrend = `{"data":{"viewer":{
 "contributionsCollection":{
  "commitContributionsByRepository":[{"repository":{"nameWithOwner":"o/a"},"contributions":{"nodes":[{"occurredAt":"2026-12-23T07:00:00Z","commitCount":3}]}}],
  "pullRequestReviewContributions":{"nodes":[{"occurredAt":"2026-12-22T10:00:00Z","pullRequestReview":{"url":"https://github.com/o/a/pull/9#r1"},"pullRequest":{"number":9,"repository":{"nameWithOwner":"o/a"}}}]}},
 "back":{"issueContributions":{"pageInfo":{"endCursor":"c1","hasNextPage":false},"nodes":[]},"pullRequestContributions":{"pageInfo":{"endCursor":null,"hasNextPage":false},"nodes":[]}},
 "created":{"nodes":[{"nameWithOwner":"o/new","url":"https://github.com/o/new","description":"new one","isPrivate":false,"isFork":true,"createdAt":"2026-12-20T01:00:00Z","parent":{"nameWithOwner":"up/new"}}]},
 "starredRepositories":{"edges":[{"starredAt":"2026-12-21T01:00:00Z","node":{"nameWithOwner":"x/y","url":"https://github.com/x/y","description":"","stargazerCount":0}}]},
 "myIssues":{"nodes":[
  {"id":"I_1","number":4,"url":"https://github.com/o/a/issues/4","createdAt":"2026-12-22T01:00:00Z","updatedAt":"2026-12-23T01:00:00Z","closedAt":"2026-12-23T01:00:00Z","repository":{"nameWithOwner":"o/a"},"comments":{"totalCount":2},"stateReason":"NOT_PLANNED"},
  {"id":"I_2","number":6,"url":"https://github.com/o/a/issues/6","createdAt":"2026-12-22T02:00:00Z","updatedAt":"2026-12-23T02:00:00Z","closedAt":"2026-12-23T02:00:00Z","repository":{"nameWithOwner":"o/a"},"comments":{"totalCount":0},"stateReason":"COMPLETED"}]},
 "myPrs":{"nodes":[
  {"id":"PR_1","number":5,"url":"https://github.com/o/a/pull/5","createdAt":"2026-12-21T03:00:00Z","updatedAt":"2026-12-22T03:00:00Z","closedAt":"2026-12-22T03:00:00Z","mergedAt":"2026-12-22T03:00:00Z","repository":{"nameWithOwner":"o/a"},"comments":{"totalCount":1}},
  {"id":"PR_2","number":7,"url":"https://github.com/b/c/pull/7","createdAt":"2026-12-21T04:00:00Z","updatedAt":"2026-12-23T04:00:00Z","closedAt":"2026-12-23T04:00:00Z","mergedAt":null,"repository":{"nameWithOwner":"b/c"},"comments":{"totalCount":0}}]},
 "recent":{"pageInfo":{"startCursor":"s1","hasPreviousPage":false},"nodes":[
  {"id":"C_1","createdAt":"2026-12-23T05:00:00Z","url":"https://github.com/o/a/pull/5#c1","pullRequest":{"number":5},"repository":{"nameWithOwner":"o/a"}},
  {"id":"C_2","createdAt":"2026-12-23T06:00:00Z","url":"https://github.com/o/a/issues/4#c2","pullRequest":null,"repository":{"nameWithOwner":"o/a"}}]}
}}}`

// fakeGH 按参数回放 gh api 的回应。
type fakeGH struct {
	t       *testing.T
	mu      sync.Mutex
	rest    map[string]string
	errs    map[string]error
	calls   map[string]int
	forbid  bool
	block   chan struct{} // 非 nil: 第一次 /user 卡住直到关闭
	entered chan struct{}
}

func newFakeGH(t *testing.T, repos ...string) *fakeGH {
	f := &fakeGH{t: t, calls: map[string]int{}, errs: map[string]error{}, rest: map[string]string{
		"/user":                                 `{"login":"HengXin666"}`,
		"/users/HengXin666/events?per_page=100": ghFixEvents,
	}}
	for _, r := range repos {
		fix := strings.ReplaceAll(ghFixRepo, "o/a", r)
		f.rest["/repos/"+r] = fix
		f.rest["/repos/"+r+"/pulls?state=open&per_page=100"] = ghFixPulls
		f.rest["/repos/"+r+"/issues?state=open&per_page=100"] = ghFixIssues
		f.rest["/repos/"+r+"/actions/runs?per_page=10"] = ghFixRuns
	}
	return f
}

func (f *fakeGH) n(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[key]
}

func (f *fakeGH) run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	key := strings.Join(args, " ")
	f.mu.Lock()
	f.calls[key]++
	first := f.calls[key] == 1
	f.mu.Unlock()
	if f.forbid {
		f.t.Errorf("不该调 gh: %s", key)
		return nil, errors.New("forbidden")
	}
	if len(args) < 2 || args[0] != "api" {
		return nil, errors.New("bad args " + key)
	}
	if args[1] == "/user" && f.block != nil && first { // 只卡第一轮
		f.entered <- struct{}{}
		<-f.block
	}
	if err := f.errs[args[1]]; err != nil {
		return nil, err
	}
	if args[1] == "graphql" {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if key != "api graphql --input -" || json.Unmarshal(stdin, &body) != nil || body.Query != ghTrendQuery {
			f.t.Errorf("graphql 调用不对: %s %s", key, stdin)
		}
		if body.Variables["full"] != true {
			f.t.Errorf("翻完了还在翻页: %v", body.Variables)
		}
		return []byte(ghFixTrend), nil
	}
	if b, ok := f.rest[args[1]]; ok {
		return []byte(b), nil
	}
	return nil, errors.New("gh: Not Found (HTTP 404)")
}

// ghKit: 总览令牌 + 假 gh + 固定时钟; tracked 为环境变量 HXOA_GITHUB_TRACKED。
func ghKit(t *testing.T, f *fakeGH, tracked string) ovKit {
	t.Helper()
	k := newOvKit(t)
	ghInject(k.s, f, tracked)
	return k
}

func ghInject(s *Server, f *fakeGH, tracked string) {
	s.ghd.run = f.run
	s.ghd.now = func() time.Time { return ghTestNow }
	s.ghd.getenv = func(key string) string {
		if key == "HXOA_GITHUB_TRACKED" {
			return tracked
		}
		return ""
	}
}

func ghBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("不是 JSON: %s", w.Body.String())
	}
	return m
}

func ghHasKeys(t *testing.T, what string, v any, keys ...string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s 不是对象: %v", what, v)
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			t.Errorf("%s 缺 %s: %v", what, k, m)
		}
	}
	return m
}

func ghArr(t *testing.T, what string, v any) []any {
	t.Helper()
	a, ok := v.([]any)
	if !ok {
		t.Fatalf("%s 不是数组 (null?): %v", what, v)
	}
	return a
}

var ghDayKeys = []string{"day", "start", "commits", "pushes", "prOpened", "prMerged", "prClosed", "issueOpened", "issueClosed", "reviews", "comments"}
var ghPointKeys = []string{"label", "commits", "prOpened", "prMerged", "prClosed", "issueOpened", "issueClosed", "issueDropped", "prComments", "issueComments", "reviews"}

func TestGhDirectEndpointsAfterSync(t *testing.T) {
	f := newFakeGH(t, "o/a")
	k := ghKit(t, f, "o/a")
	if err := k.s.ghSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	tok := k.tok(nil)
	since := ghTestNow.Add(-7 * 24 * time.Hour).UnixMilli()
	paths := append([]string{}, ghPaths...)
	paths[4] = "/v1/github/activity?since=" + itoa(int(since))
	got := map[string]map[string]any{}
	for _, p := range paths {
		w := ovGet(k.s, p, tok, ghOrigin)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body.String())
		}
		if w.Header().Get("Access-Control-Allow-Origin") != ghOrigin || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s 头: %v", p, w.Header())
		}
		got[p] = ghBody(t, w)
	}

	repos := ghHasKeys(t, "repos", got[paths[0]], "repos", "synced")
	list := ghArr(t, "repos.repos", repos["repos"])
	if len(list) != 1 || repos["synced"] != true {
		t.Fatalf("repos %v", repos)
	}
	r0 := ghHasKeys(t, "repos[0]", list[0], "repo", "url", "stars", "openPrs", "openIssues", "updatedAt", "ci", "fork", "parent", "description", "defaultBranch")
	if r0["openPrs"] != 1.0 || r0["openIssues"] != 1.0 || r0["stars"] != 5.0 || r0["parent"] != "up/a" {
		t.Fatalf("summary %v", r0)
	}
	if ci := r0["ci"].(map[string]any); ci["status"] != "running" || ci["branch"] != "feat" {
		t.Fatalf("ci 应为最新一次: %v", ci)
	}

	det := ghHasKeys(t, "detail", got[paths[1]], "repo", "prs", "issues", "runs", "timeline")
	if len(ghArr(t, "timeline", det["timeline"])) != 0 || len(ghArr(t, "runs", det["runs"])) != 2 || len(ghArr(t, "issues", det["issues"])) != 1 {
		t.Fatalf("detail %v", det)
	}
	if _, ok := det["branches"]; ok {
		t.Fatal("直连不该带 branches")
	}
	iss := ghArr(t, "issues", det["issues"])[0].(map[string]any)
	if labels := ghArr(t, "labels", iss["labels"]); len(labels) != 2 {
		t.Fatalf("labels %v", iss)
	}

	daily := ghHasKeys(t, "daily", got[paths[2]], "login", "days", "openPrs", "openIssues", "streak", "syncedAt")
	days := ghArr(t, "daily.days", daily["days"])
	if len(days) != 14 || daily["login"] != "HengXin666" || daily["openPrs"] != 1.0 {
		t.Fatalf("daily %v", daily)
	}
	for i, d := range days {
		ghHasKeys(t, "daily.days["+itoa(i)+"]", d, ghDayKeys...)
	}

	tr := ghHasKeys(t, "trend", got[paths[3]], "login", "days", "weeks", "created", "starred", "backfill", "syncedAt")
	for name, n := range map[string]int{"days": 14, "weeks": 12} {
		s := ghHasKeys(t, "trend."+name, tr[name], "points", "received")
		pts := ghArr(t, name+".points", s["points"])
		if len(pts) != n {
			t.Fatalf("%s 有 %d 格", name, len(pts))
		}
		for _, p := range pts {
			ghHasKeys(t, name+" point", p, ghPointKeys...)
		}
	}
	if b := ghHasKeys(t, "backfill", tr["backfill"], "done"); b["done"] != true {
		t.Fatalf("backfill %v", b)
	}
	created := ghArr(t, "created", tr["created"])
	starred := ghArr(t, "starred", tr["starred"])
	if len(created) != 1 || len(starred) != 1 {
		t.Fatalf("足迹 %v %v", created, starred)
	}
	if c := created[0].(map[string]any); c["fork"] != true || c["parent"] != "up/new" {
		t.Fatalf("created %v", c)
	}
	if s := ghHasKeys(t, "starred[0]", starred[0], "repo", "url", "at", "stars"); s["stars"] != 0.0 {
		t.Fatalf("starred %v", s)
	}

	act := ghHasKeys(t, "activity", got[paths[4]], "login", "since", "until", "items", "stats")
	items := ghArr(t, "items", act["items"])
	if len(items) != 3 {
		t.Fatalf("activity %v", act)
	}
	ghHasKeys(t, "stats", act["stats"], "pushes", "commits", "prs", "issues", "comments", "repos")
	ghHasKeys(t, "items[0]", items[0], "id", "ts", "kind", "repo", "title", "url")

	// 单仓库走势: 只算这个仓库, 不带足迹
	w := ovGet(k.s, "/v1/github/trend?tz=UTC&repo=b/c", tok, "")
	one := ghBody(t, w)
	if w.Code != 200 || len(ghArr(t, "created", one["created"])) != 0 {
		t.Fatalf("repo trend %d %v", w.Code, one)
	}
	pts := one["days"].(map[string]any)["points"].([]any)
	var prOpened, closed float64
	for _, p := range pts {
		prOpened += p.(map[string]any)["prOpened"].(float64)
		closed += p.(map[string]any)["prClosed"].(float64)
	}
	if prOpened != 1 || closed != 1 {
		t.Fatalf("b/c 走势 %v", pts)
	}
	// 坏参数与非直连路径: 400, 从不 404
	for p, code := range map[string]string{
		"/v1/github/trend?repo=bad":           "bad_request",
		"/v1/github/activity?since=5&until=4": "bad_request",
		"/v1/github/repos/o/a/history":        ghCodeNotDirect,
		"/v1/github/quota":                    ghCodeNotDirect,
		"/v1/github":                          ghCodeNotDirect,
	} {
		w := ovGet(k.s, p, tok, "")
		if w.Code != 400 || ghBody(t, w)["code"] != code {
			t.Errorf("%s: %d %s", p, w.Code, w.Body.String())
		}
	}
	if w := ovGet(k.s, "/v1/github/repos/o/zzz", tok, ""); w.Code != 503 || ghBody(t, w)["code"] != ghCodeRepoUnknown {
		t.Errorf("没关注的仓库: %d %s", w.Code, w.Body.String())
	}
	r := httptest.NewRequest("POST", "/v1/github/repos", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	pw := httptest.NewRecorder()
	k.s.AgentHandler().ServeHTTP(pw, r)
	if pw.Code != 405 {
		t.Errorf("POST: %d", pw.Code)
	}
	// 预检
	r = httptest.NewRequest("OPTIONS", "/v1/github/trend", nil)
	r.Header.Set("Origin", ghOrigin)
	pw = httptest.NewRecorder()
	k.s.AgentHandler().ServeHTTP(pw, r)
	if pw.Code != 204 || pw.Header().Get("Access-Control-Allow-Origin") != ghOrigin {
		t.Errorf("OPTIONS: %d %v", pw.Code, pw.Header())
	}
}

func TestGhDirectAuth(t *testing.T) {
	f := newFakeGH(t, "o/a")
	k := ghKit(t, f, "o/a")
	if err := k.s.ghSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctxTok := k.tok(func(c *OverviewClaims) { c.Acct = "ctx:agent1" })
	for _, p := range ghPaths {
		if w := ovGet(k.s, p, "", ghOrigin); w.Code != 401 {
			t.Errorf("%s 无令牌: %d", p, w.Code)
		}
		if w := ovGet(k.s, p, "hxov1.garbage.sig", ghOrigin); w.Code != 401 {
			t.Errorf("%s 乱令牌: %d", p, w.Code)
		}
		w := ovGet(k.s, p, ctxTok, ghOrigin)
		if w.Code != 403 || ghBody(t, w)["code"] != ghCodeForbidden || ghBody(t, w)["ok"] != false {
			t.Errorf("%s ctx 令牌: %d %s", p, w.Code, w.Body.String())
		}
	}
}

func TestGhDirectNotReadyBeforeSync(t *testing.T) {
	f := newFakeGH(t, "o/a")
	k := ghKit(t, f, "o/a")
	tok := k.tok(nil)
	for _, p := range ghPaths {
		w := ovGet(k.s, p, tok, ghOrigin)
		if w.Code != 503 || ghBody(t, w)["code"] != ghCodeNotReady {
			t.Errorf("%s: %d %s", p, w.Code, w.Body.String())
		}
	}
	if n := len(f.calls); n != 0 {
		t.Fatalf("读接口不该调 gh: %v", f.calls)
	}
}

func TestGhDirectSchedule(t *testing.T) {
	if d := ghNextDelay(0); d != 30*time.Minute {
		t.Fatalf("成功后 %v", d)
	}
	var m ghSched
	at := ghTestNow
	want := []time.Duration{5, 10, 20, 30, 30}
	for i, w := range want {
		if err := m.start(); err != nil {
			t.Fatal(err)
		}
		m.done(true, at)
		if got := m.next.Sub(at); got != w*time.Minute {
			t.Fatalf("第 %d 次失败后 %v, 要 %vm", i+1, got, w)
		}
	}
	m.start()
	m.done(false, at)
	if m.fails != 0 || m.next.Sub(at) != 30*time.Minute {
		t.Fatalf("成功后没复位: %+v", m)
	}

	// 通过 ghSync: 失败后 5 分钟再试, 成功后 30 分钟
	f := newFakeGH(t, "o/a")
	k := ghKit(t, f, "o/a")
	f.errs["/user"] = errors.New("gh: 401")
	if err := k.s.ghSync(context.Background()); err == nil {
		t.Fatal("要失败")
	}
	if got := k.s.ghd.sched.next.Sub(ghTestNow); got != 5*time.Minute {
		t.Fatalf("失败后 %v", got)
	}
	delete(f.errs, "/user")
	if err := k.s.ghSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := k.s.ghd.sched.next.Sub(ghTestNow); got != 30*time.Minute || k.s.ghd.sched.fails != 0 {
		t.Fatalf("成功后 %v", got)
	}

	// 单飞: 第一轮卡在 /user 时再同步得到 errGhBusy, 不起第二轮
	f2 := newFakeGH(t, "o/a")
	f2.block, f2.entered = make(chan struct{}), make(chan struct{}, 1)
	k2 := ghKit(t, f2, "o/a")
	done := make(chan error, 1)
	go func() { done <- k2.s.ghSync(context.Background()) }()
	<-f2.entered
	if err := k2.s.ghSync(context.Background()); !errors.Is(err, errGhBusy) {
		t.Fatalf("第二轮: %v", err)
	}
	close(f2.block)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f2.n("api /user") != 1 || f2.n("api graphql --input -") != 1 || f2.n("api /repos/o/a") != 1 {
		t.Fatalf("拉了不止一轮: %v", f2.calls)
	}
}

func TestGhDirectSurvivesRestart(t *testing.T) {
	f := newFakeGH(t, "o/a")
	k := ghKit(t, f, "o/a")
	if err := k.s.ghSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(k.s.Store.DataDir(), ghStateFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("状态文件: %v %v", fi, err)
	}
	store, err := OpenStore(k.s.Store.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &Server{Store: store, Tunnel: NewTunnelManager(store, "127.0.0.1:7070", "https://hx.example", "")}
	fb := newFakeGH(t)
	fb.forbid = true
	ghInject(b, fb, "o/a")
	tok := k.tok(nil)
	for _, p := range []string{"/v1/github/repos", "/v1/github/trend?tz=Asia%2FShanghai"} {
		wa, wb := ovGet(k.s, p, tok, ""), ovGet(b, p, tok, "")
		if wb.Code != 200 || wa.Body.String() != wb.Body.String() {
			t.Fatalf("%s 重启后不同:\nA %d %s\nB %d %s", p, wa.Code, wa.Body.String(), wb.Code, wb.Body.String())
		}
	}
}

func TestGhDirectNeverLeaksToken(t *testing.T) {
	secret := "ghp_" + strings.Repeat("A1b2C3d4E5f6", 3)
	pat := "github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz"
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	f := newFakeGH(t, "o/a", "o/b")
	f.errs["/repos/o/b"] = errors.New("gh: HTTP 401: Bad credentials token=" + secret + " " + pat + " Authorization: Bearer sekrit-bearer")
	k := ghKit(t, f, "o/a,o/b")
	if err := k.s.ghSync(context.Background()); err == nil {
		t.Fatal("o/b 要失败")
	}
	// 一个仓库失败不拦别处
	if w := ovGet(k.s, "/v1/github/repos/o/a", k.tok(nil), ""); w.Code != 200 {
		t.Fatalf("o/a %d", w.Code)
	}
	raw, err := os.ReadFile(filepath.Join(k.s.Store.DataDir(), ghStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("o/b")) || !bytes.Contains(raw, []byte("[已隐去]")) {
		t.Fatalf("lastErr 没记下 o/b 的失败: %s", raw)
	}
	var bodies []string
	tok := k.tok(nil)
	for _, p := range append(ghPaths, "/v1/github/repos/o/b") {
		bodies = append(bodies, ovGet(k.s, p, tok, "").Body.String())
	}
	for _, s := range []string{secret, pat, "sekrit-bearer"} {
		for name, hay := range map[string]string{"日志": buf.String(), "状态文件": string(raw), "回应": strings.Join(bodies, "\n")} {
			if strings.Contains(hay, s) {
				t.Errorf("%s 里有令牌 %q", name, s)
			}
		}
	}
	if !strings.Contains(buf.String(), "[已隐去]") {
		t.Errorf("日志没记失败: %q", buf.String())
	}
}

func TestGhDirectPurePorts(t *testing.T) {
	var data jobj
	if err := json.Unmarshal([]byte(ghFixTrend), &data); err != nil {
		t.Fatal(err)
	}
	page := parseTrend(jo(data["data"]), true)
	byK := map[string]trendRow{}
	for _, r := range page.Rows {
		byK[r.K] = r
	}
	utc := func(ts int64) string { return dateIn(ts, time.UTC) }
	la, _ := time.LoadLocation("America/Los_Angeles")
	cases := []struct {
		k     string
		label func(int64) string
		want  []trendEvent
	}{
		{"I_1", utc, []trendEvent{{"2026-12-22", "issueOpened", 1}, {"2026-12-23", "issueDropped", 1}}},
		{"I_2", utc, []trendEvent{{"2026-12-22", "issueOpened", 1}, {"2026-12-23", "issueClosed", 1}}},
		{"PR_1", utc, []trendEvent{{"2026-12-21", "prOpened", 1}, {"2026-12-22", "prMerged", 1}}},
		{"PR_2", utc, []trendEvent{{"2026-12-21", "prOpened", 1}, {"2026-12-23", "prClosed", 1}}},
		{"C_1", utc, []trendEvent{{"2026-12-23", "prComments", 1}}},
		{"C_2", utc, []trendEvent{{"2026-12-23", "issueComments", 1}}},
		// 提交按 GitHub 日历的日期, 不按本地时区换算 (洛杉矶那时还是 22 日)
		{"c:o/a:2026-12-23", func(ts int64) string { return dateIn(ts, la) }, []trendEvent{{"2026-12-23", "commits", 3}}},
		{"r:https://github.com/o/a/pull/9#r1", utc, []trendEvent{{"2026-12-22", "reviews", 1}}},
		{"star:x/y", utc, nil},
	}
	for _, c := range cases {
		r, ok := byK[c.k]
		if !ok {
			t.Fatalf("没有行 %s: %v", c.k, byK)
		}
		got := eventsOf(r, c.label)
		if len(got) != len(c.want) {
			t.Fatalf("%s: %v want %v", c.k, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: %v want %v", c.k, got, c.want)
			}
		}
	}
	if byK["I_1"].Ts != jms("2026-12-23T01:00:00Z") || byK["PR_2"].Kind != "pr" || byK["I_2"].Kind != "issue" {
		t.Fatalf("行: %+v", byK)
	}
	if page.Cmt == nil || page.Cmt.More || page.IC == nil || page.IC.More || page.PC == nil {
		t.Fatalf("翻页: %+v %+v %+v", page.Cmt, page.IC, page.PC)
	}
	st := ghTrendState{}
	trendAdvance(&st, page, ghTestNow.UnixMilli())
	if !trendDone(st) || st.IA != "c1" {
		t.Fatalf("翻完: %+v", st)
	}
	days, weeks := trendOf(page.Rows, "2026-12-24", utc)
	last := days.Points[13]
	if last.Label != "2026-12-24" || days.Points[12].Commits != 3 || days.Points[12].IssueDropped != 1 || days.Points[12].IssueClosed != 1 ||
		days.Points[11].IssueOpened != 2 || days.Points[10].PrOpened != 2 || days.Points[11].PrMerged != 1 || days.Points[12].PrClosed != 1 {
		t.Fatalf("按天: %+v", days.Points[10:])
	}
	if days.Received != 3 {
		t.Fatalf("received %d", days.Received)
	}
	w := weeks.Points[11]
	if weeks.Points[11].Label != "2026-12-21" || w.Commits != 3 || w.PrOpened != 2 || w.PrComments != 1 || w.IssueComments != 1 || w.Reviews != 1 {
		t.Fatalf("按周: %+v", w)
	}
	// put: 全量页删掉取消的 star; 太旧的行不收
	all := map[string]trendRow{}
	now := ghTestNow.UnixMilli()
	trendPut(all, page.Rows, true, now)
	trendPut(all, []trendRow{{K: "old", Kind: "cmt", Ts: now - ghTrendKeepMS - ghDayMS}}, false, now)
	if _, ok := all["old"]; ok {
		t.Fatal("太旧的行收了")
	}
	trendPut(all, nil, true, now)
	if _, ok := all["star:x/y"]; ok {
		t.Fatal("全量页里没有的 star 没删")
	}

	// 动态
	var evs []any
	json.Unmarshal([]byte(ghFixEvents), &evs)
	var items []ghActivityItem
	for _, e := range evs {
		items = append(items, *activityOf(jo(e)))
	}
	push, merged, opened := items[0], items[1], items[2]
	if push.Kind != "push" || push.Title != "推送到 main (2 个提交): fix: bug" || push.Commits != 2 ||
		push.URL != "https://github.com/o/a/compare/0123456789ab...abcdef123456" {
		t.Fatalf("push %+v", push)
	}
	if merged.Kind != "pr" || merged.Title != "合并 PR #7 Add x" || merged.Action != "merged" || merged.URL != "https://github.com/o/a/pull/7" {
		t.Fatalf("merged %+v", merged)
	}
	if opened.Title != "打开 PR #8 (feat → main)" || opened.URL != "https://github.com/o/a/pull/8" {
		t.Fatalf("opened %+v", opened)
	}
	st2 := statsOf(items)
	if st2 != (ghActivityStats{Pushes: 1, Commits: 2, Prs: 2, Repos: 1}) {
		t.Fatalf("stats %+v", st2)
	}

	// 每日与连续天数: 北京时间, 今天 (24 日) 还没动静不算断
	merged.Action = "" // 旧数据: 按标题推断
	noCount := ghActivityItem{ID: "e4", Ts: jms("2026-12-23T04:00:00Z"), Kind: "push", Repo: "o/a"}
	d := dailyOf([]ghActivityItem{push, merged, noCount}, now, 5, 480)
	if d[0].Day != "2026-12-20" || d[4].Day != "2026-12-24" || d[4].Start != jms("2026-12-23T16:00:00Z") {
		t.Fatalf("days %+v", d)
	}
	if d[3].Pushes != 2 || d[3].Commits != 3 || d[2].PrMerged != 1 {
		t.Fatalf("daily %+v", d)
	}
	if n := streakOf(d); n != 2 {
		t.Fatalf("streak %d", n)
	}
	d[4].Comments = 1
	d[2] = ghDay{}
	if n := streakOf(d); n != 2 {
		t.Fatalf("streak 断在 22 日: %d", n)
	}
}

func TestGhDirectTrackedFromHub(t *testing.T) {
	var mu sync.Mutex
	hubCalls := 0
	var secret string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hubCalls++
		mu.Unlock()
		ts := r.Header.Get("X-Hxoa-Timestamp")
		want := PushSign(secret, []byte("GET\n/api/v1/github/tracked\n"+ts))
		if r.Method != "GET" || r.URL.Path != "/api/v1/github/tracked" || ts == "" ||
			!hmac.Equal([]byte(r.Header.Get("X-Hxoa-Signature")), []byte(want)) {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"repos":[{"repo":"o/a"},"bad repo","o/b","O/A"]}`))
	}))
	defer hub.Close()

	f := newFakeGH(t, "o/a", "o/b", "o/c")
	k := ghKit(t, f, "")
	cfg := k.s.Store.Push()
	cfg.URL = hub.URL + "/api/v1/hxoa/c1/push"
	cfg.OverviewOrigins = nil
	if _, err := k.s.Store.SetPush(cfg); err != nil {
		t.Fatal(err)
	}
	secret = k.s.Store.Push().Secret
	k.s.ghd.hub = hub.Client()
	for i := 0; i < 2; i++ {
		if err := k.s.ghSync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if hubCalls != 1 {
		t.Fatalf("Hub 问了 %d 次", hubCalls)
	}
	tok := k.tok(nil)
	var repos ghReposResult
	json.Unmarshal(ovGet(k.s, "/v1/github/repos", tok, "").Body.Bytes(), &repos)
	if len(repos.Repos) != 2 || f.n("api /repos/o/b") != 2 {
		t.Fatalf("Hub 清单: %+v %v", repos, f.calls)
	}
	// 环境变量优先, 也不再问 Hub
	k.s.ghd.getenv = func(key string) string {
		if key == "HXOA_GITHUB_TRACKED" {
			return "o/c"
		}
		return ""
	}
	if err := k.s.ghSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(ovGet(k.s, "/v1/github/repos", tok, "").Body.Bytes(), &repos)
	if hubCalls != 1 || len(repos.Repos) != 1 || repos.Repos[0].Repo != "o/c" || f.n("api /repos/o/c") != 1 {
		t.Fatalf("环境变量: hub %d %+v", hubCalls, repos)
	}
	// 签名不对的 Hub 回 401: 记错但不退避, 清单仍未知 → repos 503
	f2 := newFakeGH(t)
	k2 := ghKit(t, f2, "")
	cfg2 := k2.s.Store.Push()
	cfg2.URL = hub.URL + "/api/v1/hxoa/c1/push"
	cfg2.Secret = "another-secret-0123456789"
	cfg2.OverviewOrigins = nil
	k2.s.Store.SetPush(cfg2)
	k2.s.ghd.hub = hub.Client()
	if err := k2.s.ghSync(context.Background()); err != nil {
		t.Fatalf("Hub 失败不该退避: %v", err)
	}
	if w := ovGet(k2.s, "/v1/github/repos", k2.tok(nil), ""); w.Code != 503 || ghBody(t, w)["code"] != ghCodeNotReady {
		t.Fatalf("清单未知: %d %s", w.Code, w.Body.String())
	}
	if w := ovGet(k2.s, "/v1/github/trend", k2.tok(nil), ""); w.Code != 200 {
		t.Fatalf("没清单也有走势: %d", w.Code)
	}
}
