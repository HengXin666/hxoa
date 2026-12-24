package server

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // 走势按浏览器给的 IANA 时区算日期, 不依赖系统时区库
)

// 五个只读端点, 回应与 Hub 的 /api/v1/github/* 同形:
//
//	GET /v1/github/repos                    关注仓库摘要
//	GET /v1/github/repos/{owner}/{name}     仓库详情 (timeline 为空, 无 branches)
//	GET /v1/github/daily?days=&tz=          每日柱状 (tz 为东区分钟数, 与 Hub 一样)
//	GET /v1/github/trend?tz=&repo=          走势 (tz 为 IANA 时区名)
//	GET /v1/github/activity?since=&until=   动态 (毫秒)
//
// 鉴权与 CORS 跟总览同一套 (overviewAuth); ctx: 账号的令牌不给看。没数据从不答 404:
// 浏览器把 404 当成 "这台 hxoad 没有这组接口", 会停用直连几个小时。

const (
	ghCodeNotReady    = "github_not_ready"
	ghCodeRepoUnknown = "github_repo_unknown"
	ghCodeNotDirect   = "github_not_direct"
	ghCodeForbidden   = "github_forbidden"
	ghMaxRangeMS      = 31 * ghDayMS
	ghTZMaxMin        = 14 * 60
)

func (s *Server) ghDirectRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/github", s.ghDirectHTTP)
	mux.HandleFunc("/v1/github/", s.ghDirectHTTP)
}

func ghFail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg, "code": code})
}

func (s *Server) ghDirectHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodOptions {
		w.Header().Set("Allow", "GET, OPTIONS")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	c, ok := s.overviewAuth(w, r)
	if !ok {
		return
	}
	if strings.HasPrefix(c.Acct, "ctx:") {
		ghFail(w, 403, ghCodeForbidden, "这把令牌不能读 GitHub 数据")
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/v1/github")
	switch {
	case sub == "/repos":
		s.ghReposHTTP(w)
	case strings.HasPrefix(sub, "/repos/"):
		parts := strings.Split(strings.TrimPrefix(sub, "/repos/"), "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			ghFail(w, 400, ghCodeNotDirect, "这个 GitHub 接口不直连, 请读 Hub")
			return
		}
		s.ghRepoHTTP(w, parts[0]+"/"+parts[1])
	case sub == "/daily":
		s.ghDailyHTTP(w, r)
	case sub == "/trend":
		s.ghTrendHTTP(w, r)
	case sub == "/activity":
		s.ghActivityHTTP(w, r)
	default:
		ghFail(w, 400, ghCodeNotDirect, "这个 GitHub 接口不直连, 请读 Hub")
	}
}

func ghNotReady(w http.ResponseWriter) {
	ghFail(w, 503, ghCodeNotReady, "这台 hxoad 还没拉到 GitHub 数据, 请先读 Hub")
}

func (s *Server) ghNowMS() int64 { return s.ghd.clock().UnixMilli() }

// ghRepos (acct.ts repos): 关注清单 → 摘要, 没同步过的给空摘要; updatedAt 新的在前。
func (s *Server) ghRepos(st *ghState, now int64) (ghReposResult, bool) {
	list, known := s.ghTrackedNow(st)
	if !known {
		return ghReposResult{}, false
	}
	out := ghReposResult{Repos: make([]ghRepoSummary, 0, len(list)), Synced: len(st.Repos) > 0}
	for _, r := range list {
		d := st.Repos[repoKey(r)]
		meta := emptyMeta(r, now)
		if d != nil {
			meta = d.Meta
		}
		out.Repos = append(out.Repos, summaryOf(meta, d))
	}
	sort.SliceStable(out.Repos, func(i, j int) bool { return out.Repos[i].UpdatedAt > out.Repos[j].UpdatedAt })
	return out, true
}

func (s *Server) ghReposHTTP(w http.ResponseWriter) {
	var (
		out   ghReposResult
		ready bool
	)
	s.ghView(func(st *ghState) {
		if st.SyncedAt == 0 {
			return
		}
		out, ready = s.ghRepos(st, s.ghNowMS())
	})
	if !ready {
		ghNotReady(w)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) ghRepoHTTP(w http.ResponseWriter, repo string) {
	var (
		out     ghRepoDetail
		ready   bool
		unknown bool
	)
	s.ghView(func(st *ghState) {
		if st.SyncedAt == 0 {
			return
		}
		ready = true
		if d := st.Repos[repoKey(repo)]; d != nil {
			out = detailOf(d.Meta, d)
			return
		}
		list, _ := s.ghTrackedNow(st)
		for _, r := range list {
			if repoKey(r) == repoKey(repo) {
				out = detailOf(emptyMeta(r, s.ghNowMS()), nil)
				return
			}
		}
		unknown = true
	})
	switch {
	case !ready:
		ghNotReady(w)
	case unknown:
		ghFail(w, 503, ghCodeRepoUnknown, "这台 hxoad 没有这个仓库的数据, 请读 Hub")
	default:
		writeJSON(w, 200, out)
	}
}

// jsNumber 近似 JS 的 Number(x) || 0: 空, 不是数, 无穷都当 0。
func jsNumber(v string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// 柱状图: days 天 (默认 14, 最多 30), tz 为客户端时区东区分钟数 (北京时间 480)。
func (s *Server) ghDailyHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n := jsNumber(q.Get("days"))
	if n == 0 {
		n = ghDailyDefault
	}
	days := int(math.Min(ghDailyMax, math.Max(1, math.Floor(n))))
	tz := math.Max(-ghTZMaxMin, math.Min(ghTZMaxMin, jsNumber(q.Get("tz"))))
	var (
		out   ghDailyResult
		ready bool
	)
	s.ghView(func(st *ghState) {
		if st.SyncedAt == 0 {
			return
		}
		ready = true
		now := s.ghNowMS()
		since := ghDayStart(now, tz) - int64(days-1)*ghDayMS
		list := dailyOf(activityRange(st.Activity, since, now+ghMinMS), now, days, tz)
		if st.TrendState.At != 0 {
			dailyFromTrend(list, trendSinceRows(st.Trend, since-ghDayMS), tz)
		}
		out = ghDailyResult{Login: st.Login, Days: list, Streak: streakOf(list), SyncedAt: st.ActivitySyncedAt}
		if repos, ok := s.ghRepos(st, now); ok {
			for _, x := range repos.Repos {
				out.OpenPrs += x.OpenPrs
				out.OpenIssues += x.OpenIssues
			}
		}
	})
	if !ready {
		ghNotReady(w)
		return
	}
	writeJSON(w, 200, out)
}

// ghZone: 认识的 IANA 时区名; 空串与乱填都用总览的北京时间。
func ghZone(name string) *time.Location {
	if name == "" || len(name) > 64 || name == "Local" {
		return overviewTZ
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return overviewTZ
	}
	return loc
}

// 走势: 按天 14 格 + 按周 12 格 + 足迹; repo=owner/name 只算这个仓库, 不带足迹。
func (s *Server) ghTrendHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	loc := ghZone(q.Get("tz"))
	repo := q.Get("repo")
	if repo != "" && !ghRepoRE.MatchString(repo) {
		ghFail(w, 400, "bad_request", "repo 要写成 owner/name")
		return
	}
	var (
		out   ghTrendResult
		ready bool
	)
	s.ghView(func(st *ghState) {
		if st.SyncedAt == 0 {
			return
		}
		ready = true
		now := s.ghNowMS()
		rows := trendSinceRows(st.Trend, trendSince(now))
		if repo != "" {
			mine := rows[:0:0]
			for _, x := range rows {
				if repoKey(x.Body.Repo) == repoKey(repo) {
					mine = append(mine, x)
				}
			}
			rows = mine
		}
		labelOf := func(ts int64) string { return dateIn(ts, loc) }
		out.Days, out.Weeks = trendOf(rows, dateIn(now, loc), labelOf)
		out.Login = st.Login
		out.Created, out.Starred = []ghFootprint{}, []ghFootprint{}
		if repo == "" {
			for _, x := range trendFootprints(st.Trend, "repo") {
				out.Created = append(out.Created, footprintOf(x))
			}
			for _, x := range trendFootprints(st.Trend, "star") {
				out.Starred = append(out.Starred, footprintOf(x))
			}
		}
		out.Backfill.Done = trendDone(st.TrendState)
		out.SyncedAt = st.TrendState.At
	})
	if !ready {
		ghNotReady(w)
		return
	}
	writeJSON(w, 200, out)
}

// 动态: 默认最近 24 小时, 最长 31 天; since / until 为毫秒。
func (s *Server) ghActivityHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	now := s.ghNowMS()
	until := int64(jsNumber(q.Get("until")))
	if until == 0 {
		until = now + ghMinMS
	}
	since := int64(jsNumber(q.Get("since")))
	if since == 0 {
		since = until - ghDayMS
	}
	if since >= until || until-since > ghMaxRangeMS {
		ghFail(w, 400, "bad_request", "since / until 范围错误, 最长 31 天")
		return
	}
	var (
		out   ghActivityResult
		ready bool
	)
	s.ghView(func(st *ghState) {
		if st.SyncedAt == 0 {
			return
		}
		ready = true
		items := activityRange(st.Activity, since, until)
		out = ghActivityResult{Login: st.Login, Since: since, Until: until, Items: items, Stats: statsOf(items), SyncedAt: st.ActivitySyncedAt}
	})
	if !ready {
		ghNotReady(w)
		return
	}
	writeJSON(w, 200, out)
}
