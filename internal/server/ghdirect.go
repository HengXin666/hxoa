package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// GitHub 直连 (HengXin666/hxoa#109, HX-AIOA #1354): hxoad 每 30 分钟用本机 gh
// 的登录拉一次主人的 GitHub 走势与关注仓库的 PR / Issue / CI, 存在数据目录的
// github-direct.json, 浏览器拿总览令牌直接读 /v1/github/* (ghdirect_http.go),
// 不再等 Hub 的低频快照。hxoad 从不读也不持有 GitHub 令牌: 全部经 `gh api`。

const (
	ghStateFile  = "github-direct.json"
	ghPeriod     = 30 * time.Minute // 成功后隔多久再拉
	ghBackoff0   = 5 * time.Minute  // 失败后第一次重试
	ghBackoffMax = 30 * time.Minute
	ghFirstDelay = 15 * time.Second // 启动后多久第一次拉
	ghTrendExtra = 10               // 每轮在完整页之外最多再往前翻几页
	ghMaxTracked = 100
)

var errGhBusy = errors.New("GitHub 同步正在进行")

// ghState 是存盘的全部; 只在 ghDirect.mu 下读写。
type ghState struct {
	Login            string                    `json:"login,omitempty"`
	TrackedRepos     []string                  `json:"trackedRepos,omitempty"`
	TrackedAt        int64                     `json:"trackedAt,omitempty"` // 0: 还没拿到关注清单
	Repos            map[string]*ghRepoData    `json:"repos"`               // 小写 owner/name
	Activity         map[string]ghActivityItem `json:"activity"`
	ActivitySyncedAt int64                     `json:"activitySyncedAt,omitempty"`
	Trend            map[string]trendRow       `json:"trend"`
	TrendState       ghTrendState              `json:"trendState"`
	LastOK           bool                      `json:"lastOK"`
	LastErr          string                    `json:"lastErr,omitempty"` // 已隐去令牌
	SyncedAt         int64                     `json:"syncedAt,omitempty"`
}

func newGhState() *ghState {
	return &ghState{Repos: map[string]*ghRepoData{}, Activity: map[string]ghActivityItem{}, Trend: map[string]trendRow{}}
}

// ghPhase / ghSched: 计划是个小状态机。idle --start--> running --done(ok|fail)--> idle,
// done 时按连续失败次数定下一次的时间; running 时再 start 得到 errGhBusy。
type ghPhase int

const (
	ghIdle ghPhase = iota
	ghRunning
)

type ghSched struct {
	phase ghPhase
	fails int       // 连续失败次数, 成功清零
	next  time.Time // 下一次该拉的时间; 零值为马上
}

// ghNextDelay: 成功后 30 分钟; 连续失败 5m, 10m, 20m, 之后封顶 30m。
func ghNextDelay(fails int) time.Duration {
	if fails <= 0 {
		return ghPeriod
	}
	d := ghBackoff0
	for i := 1; i < fails && d < ghBackoffMax; i++ {
		d *= 2
	}
	return min(d, ghBackoffMax)
}

func (m *ghSched) start() error {
	if m.phase == ghRunning {
		return errGhBusy
	}
	m.phase = ghRunning
	return nil
}

func (m *ghSched) done(failed bool, now time.Time) {
	m.phase = ghIdle
	if failed {
		m.fails++
	} else {
		m.fails = 0
	}
	m.next = now.Add(ghNextDelay(m.fails))
}

// ghDirect 挂在 Server 上, 零值可用; 测试换 run / hub / now / getenv。
type ghDirect struct {
	mu     sync.Mutex
	st     *ghState // nil: 还没从文件读
	sched  ghSched
	loop   sync.Once
	saveMu sync.Mutex

	run    ghRunner
	hub    httpDoer
	now    func() time.Time
	getenv func(string) string
	noLoop bool // 测试: 不起后台循环
}

// ghDirectAutostart: 包内单测置 false, AgentHandler 就不会在测试里去跑真的 gh。
var ghDirectAutostart = true

func (g *ghDirect) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *ghDirect) env(k string) string {
	if g.getenv != nil {
		return g.getenv(k)
	}
	return os.Getenv(k)
}

func (s *Server) ghPath() string { return filepath.Join(s.Store.DataDir(), ghStateFile) }

// ghLoad 读一次存盘 (调用方持 g.mu); 文件坏了就当没有, 下次同步重写。
func (s *Server) ghLoad() *ghState {
	g := &s.ghd
	if g.st != nil {
		return g.st
	}
	st := newGhState()
	if raw, err := os.ReadFile(s.ghPath()); err == nil {
		if err := json.Unmarshal(raw, st); err != nil {
			log.Printf("GitHub 直连: %s 读不懂, 重新拉: %s", ghStateFile, redactSecrets(err.Error()))
			st = newGhState()
		}
	}
	if st.Repos == nil {
		st.Repos = map[string]*ghRepoData{}
	}
	if st.Activity == nil {
		st.Activity = map[string]ghActivityItem{}
	}
	if st.Trend == nil {
		st.Trend = map[string]trendRow{}
	}
	g.st = st
	return st
}

// ghSave 原子写 (tmp + rename, 0600)。
func (s *Server) ghSave() error {
	g := &s.ghd
	g.mu.Lock()
	raw, err := json.Marshal(s.ghLoad())
	g.mu.Unlock()
	if err != nil {
		return err
	}
	g.saveMu.Lock()
	defer g.saveMu.Unlock()
	path := s.ghPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ghView 在锁内读状态。
func (s *Server) ghView(fn func(st *ghState)) {
	s.ghd.mu.Lock()
	defer s.ghd.mu.Unlock()
	fn(s.ghLoad())
}

// startGhDirect 起后台循环一次 (AgentHandler 里调, 跟 startPush 一样)。
func (s *Server) startGhDirect() {
	g := &s.ghd
	if g.noLoop || !ghDirectAutostart {
		return
	}
	bgReads.CompareAndSwap(nil, s) // hxoad's own gh reads go through the token pool (ghpool_env.go)
	g.loop.Do(func() {
		g.mu.Lock()
		st := s.ghLoad()
		now := g.clock()
		g.sched.next = now.Add(ghFirstDelay)
		// 重启时上次成功还不到 30 分钟就等到点, 不为重启多拉一轮
		if st.LastOK && st.SyncedAt > 0 {
			if at := time.UnixMilli(st.SyncedAt).Add(ghPeriod); at.After(g.sched.next) {
				g.sched.next = at
			}
		}
		g.mu.Unlock()
		go s.ghLoop()
	})
}

func (s *Server) ghLoop() {
	g := &s.ghd
	for {
		g.mu.Lock()
		wait := g.sched.next.Sub(g.clock())
		g.mu.Unlock()
		if wait > 0 {
			time.Sleep(min(wait, time.Minute)) // 分段睡, 墙钟跳变后也能及时醒
			continue
		}
		_ = s.ghSync(context.Background()) // 结果已记进 lastErr 与日志
	}
}

// ghSync 拉一轮。同一时间只跑一轮: 在跑时再调返回 errGhBusy, 不起第二轮。
// 返回的错误只说明这轮有没有失败 (决定退避), 细节已写进 lastErr 与日志。
func (s *Server) ghSync(ctx context.Context) error {
	g := &s.ghd
	g.mu.Lock()
	if err := g.sched.start(); err != nil {
		g.mu.Unlock()
		return err
	}
	g.mu.Unlock()
	failed, errText := s.ghPull(ctx)
	g.mu.Lock()
	g.sched.done(failed, g.clock())
	st := s.ghLoad()
	prev := st.LastErr
	st.LastErr = redactSecrets(errText)
	st.LastOK = errText == ""
	g.mu.Unlock()
	if err := s.ghSave(); err != nil {
		log.Printf("GitHub 直连: 写 %s 失败: %s", ghStateFile, redactSecrets(err.Error()))
	}
	if errText != "" && redactSecrets(errText) != prev {
		log.Printf("GitHub 直连: %s", redactSecrets(errText))
	}
	if failed {
		return errors.New(redactSecrets(errText))
	}
	return nil
}

// ghPull: 关注仓库, 动态, 走势各拉各的, 一处失败不拦别处。
// failed 为 GitHub 这边有没有失败 (决定退避); 取 Hub 关注清单失败只记进错误文字:
// 那是 Hub 缺接口这种长期状况, 退避只会多拉 GitHub。
func (s *Server) ghPull(ctx context.Context) (failed bool, errText string) {
	g := &s.ghd
	run := g.runner()
	var errs []string
	fail := func(what string, err error) {
		failed = true
		errs = append(errs, what+": "+err.Error())
	}
	now := g.clock().UnixMilli()
	got := false

	var login string
	s.ghView(func(st *ghState) { login = st.Login })
	if login == "" {
		if l, err := ghFetchLogin(ctx, run); err != nil {
			fail("登录名", err)
		} else {
			login = l
			s.ghView(func(st *ghState) { st.Login = l })
		}
	}

	repos, known, terr := s.ghTracked(ctx)
	if terr != nil {
		errs = append(errs, "关注清单: "+terr.Error())
	}
	if known {
		for _, repo := range repos {
			var old *ghRepoMeta
			s.ghView(func(st *ghState) {
				if d := st.Repos[repoKey(repo)]; d != nil {
					m := d.Meta
					old = &m
				}
			})
			d, err := ghFetchRepo(ctx, run, repo, old, g.clock().UnixMilli())
			if err != nil {
				fail(repo, err)
				continue
			}
			got = true
			s.ghView(func(st *ghState) {
				if d.Meta.Repo != repo && repoKey(d.Meta.Repo) != repoKey(repo) {
					delete(st.Repos, repoKey(repo)) // 改名或转移: 存在新名下
				}
				st.Repos[repoKey(d.Meta.Repo)] = d
			})
		}
	}

	if login != "" {
		if items, err := ghFetchActivity(ctx, run, login); err != nil {
			fail("动态", err)
		} else {
			got = true
			s.ghView(func(st *ghState) {
				activityAdd(st.Activity, items, now)
				st.ActivitySyncedAt = g.clock().UnixMilli()
			})
		}
	}

	var rows map[string]trendRow
	var ts ghTrendState
	s.ghView(func(st *ghState) {
		rows = make(map[string]trendRow, len(st.Trend))
		for k, v := range st.Trend {
			rows[k] = v
		}
		ts = st.TrendState
	})
	n, err := ghTrendStep(ctx, run, rows, &ts, now, 1+ghTrendExtra)
	if err != nil {
		fail("走势", err)
	}
	if n > 0 { // 至少第一页拿到了: 已翻的页留下
		got = true
		s.ghView(func(st *ghState) { st.Trend, st.TrendState = rows, ts })
	}

	if got {
		s.ghView(func(st *ghState) { st.SyncedAt = g.clock().UnixMilli() })
	}
	return failed, strings.Join(errs, "; ")
}

// ghTracked: 环境变量 HXOA_GITHUB_TRACKED 优先; 再用缓存; 都没有才问 Hub 一次。
// known 为 false 表示还不知道关注哪些仓库 (仓库列表这时答 503)。
func (s *Server) ghTracked(ctx context.Context) (repos []string, known bool, err error) {
	if list, ok := s.ghEnvTracked(); ok {
		return list, true, nil
	}
	s.ghView(func(st *ghState) {
		if st.TrackedAt > 0 {
			repos, known = append([]string(nil), st.TrackedRepos...), true
		}
	})
	if known {
		return repos, true, nil
	}
	list, err := s.ghHubTracked(ctx)
	if err != nil {
		return nil, false, err
	}
	s.ghView(func(st *ghState) {
		st.TrackedRepos = list
		st.TrackedAt = s.ghd.clock().UnixMilli()
	})
	return list, true, nil
}

// ghEnvTracked: HXOA_GITHUB_TRACKED=o/a,o/b (Hub 还没有 GET /api/v1/github/tracked 时用)。
func (s *Server) ghEnvTracked() ([]string, bool) {
	raw := strings.TrimSpace(s.ghd.env("HXOA_GITHUB_TRACKED"))
	if raw == "" {
		return nil, false
	}
	var out []string
	for _, r := range strings.FieldsFunc(raw, func(c rune) bool { return c == ',' || c == ' ' || c == '\n' }) {
		out = ghAddRepo(out, r)
	}
	return out, true
}

// ghAddRepo 校验 owner/name, 忽略大小写去重, 最多 ghMaxTracked 个。
func ghAddRepo(list []string, r string) []string {
	r = strings.TrimSpace(r)
	if !ghRepoRE.MatchString(r) || len(list) >= ghMaxTracked {
		return list
	}
	for _, x := range list {
		if repoKey(x) == repoKey(r) {
			return list
		}
	}
	return append(list, r)
}

// ghTrackedNow: 读接口用的关注清单 (环境变量优先, 其次缓存)。
func (s *Server) ghTrackedNow(st *ghState) ([]string, bool) {
	if list, ok := s.ghEnvTracked(); ok {
		return list, true
	}
	return st.TrackedRepos, st.TrackedAt > 0
}

var ghSecretRE = regexp.MustCompile(`gh[opusr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|Bearer \S+`)

// redactSecrets 把看起来像 GitHub 令牌的字样换掉; 存盘, 日志, 回应里的错误都先过它。
func redactSecrets(s string) string {
	return ghSecretRE.ReplaceAllString(s, "[已隐去]")
}
