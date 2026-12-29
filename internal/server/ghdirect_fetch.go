package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// 拉取: 全部经本机 `gh api` 子进程, gh 自己带登录; hxoad 不读 GH_TOKEN,
// 也不读 gh 的 hosts.yml。关注清单问 Hub 时用推送登记的密钥签名。

const (
	ghRunTimeout   = 60 * time.Second
	ghHubTimeout   = 20 * time.Second
	ghHubMaxBody   = 1 << 20
	ghTrackedPath  = "/api/v1/github/tracked"
	ghTsHeader     = "X-Hxoa-Timestamp"
	ghSigHeader    = "X-Hxoa-Signature"
	ghStderrSample = 400
)

// ghRunner 跑一次 gh: args 不含 "gh" 本身, stdin 可为 nil; 返回标准输出。
type ghRunner func(ctx context.Context, args []string, stdin []byte) ([]byte, error)

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func (g *ghDirect) runner() ghRunner {
	if g.run != nil {
		return g.run
	}
	return ghExec
}

func (g *ghDirect) hubClient() httpDoer {
	if g.hub != nil {
		return g.hub
	}
	return &http.Client{Timeout: ghHubTimeout}
}

// ghExec 是默认的 gh: 60 秒超时, 不弹交互。
func ghExec(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	path, err := exec.LookPath("gh")
	if err != nil {
		return nil, errors.New("本机没有 gh")
	}
	ctx, cancel := context.WithTimeout(ctx, ghRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	cmd.Env = append(cmd.Env, bgReadEnv(args)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > ghStderrSample {
			msg = msg[:ghStderrSample]
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return out.Bytes(), fmt.Errorf("gh %s: %v: %s", ghArgsBrief(args), err, redactSecrets(msg))
	}
	return out.Bytes(), nil
}

func ghArgsBrief(args []string) string {
	if len(args) > 2 {
		args = args[:2]
	}
	return strings.Join(args, " ")
}

// ghREST: gh api <path>, 解成宽松 JSON。
func ghREST(ctx context.Context, run ghRunner, path string) (any, error) {
	out, err := run(ctx, []string{"api", path}, nil)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("gh api %s: 回应不是 JSON", path)
	}
	return v, nil
}

// ghGraphQL: gh api graphql --input -, body 为 {"query", "variables"}; 有 errors 就报错。
func ghGraphQL(ctx context.Context, run ghRunner, query string, vars map[string]any) (jobj, error) {
	body, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	out, rerr := run(ctx, []string{"api", "graphql", "--input", "-"}, body)
	var v any
	if err := json.Unmarshal(out, &v); err != nil {
		if rerr != nil {
			return nil, rerr
		}
		return nil, errors.New("GitHub GraphQL 回应不是 JSON")
	}
	b := jo(v)
	if errs := jl(b["errors"]); len(errs) > 0 {
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, js(e["message"]))
		}
		return nil, errors.New(strings.Join(msgs, "; "))
	}
	if rerr != nil {
		return nil, rerr
	}
	return jo(b["data"]), nil
}

func ghFetchLogin(ctx context.Context, run ghRunner) (string, error) {
	v, err := ghREST(ctx, run, "/user")
	if err != nil {
		return "", err
	}
	login := js(jo(v)["login"])
	if login == "" {
		return "", errors.New("GitHub /user 没有返回 login")
	}
	return login, nil
}

// ghFetchRepo: 一个仓库的 4 个 REST (sync.ts syncRepo); 任一失败整个仓库这轮不动。
func ghFetchRepo(ctx context.Context, run ghRunner, repo string, old *ghRepoMeta, now int64) (*ghRepoData, error) {
	base := "/repos/" + repo
	paths := []string{base, base + "/pulls?state=open&per_page=" + itoa(ghPageSize),
		base + "/issues?state=open&per_page=" + itoa(ghPageSize), base + "/actions/runs?per_page=" + itoa(ghSyncRuns)}
	var got [4]any
	for i, p := range paths {
		v, err := ghREST(ctx, run, p)
		if err != nil {
			return nil, err
		}
		got[i] = v
	}
	d := repoFromREST(repo, got[0], got[1], got[2], got[3], old, now)
	return &d, nil
}

// ghFetchActivity: 用户事件流最近一页 (不用 ETag)。
func ghFetchActivity(ctx context.Context, run ghRunner, login string) ([]ghActivityItem, error) {
	v, err := ghREST(ctx, run, "/users/"+url.PathEscape(login)+"/events?per_page="+itoa(ghPageSize))
	if err != nil {
		return nil, err
	}
	items := []ghActivityItem{}
	for _, e := range jl(v) {
		if it := activityOf(e); it != nil {
			items = append(items, *it)
		}
	}
	return items, nil
}

// ghTrendStep (trend.ts trendStep): 第一页带全部, 之后只往前翻更早的评论与我开的
// Issue / PR, 直到翻完或用完 pages。rows 与 st 原地更新; 返回拉到的页数, 中途失败时已拉到的页照样留下。
func ghTrendStep(ctx context.Context, run ghRunner, rows map[string]trendRow, st *ghTrendState, now int64, pages int) (int, error) {
	done := 0
	for i := 0; i < max(1, pages); i++ {
		full := i == 0
		vars := trendVars(st, now, full)
		if vars == nil {
			break
		}
		data, err := ghGraphQL(ctx, run, ghTrendQuery, vars)
		if err != nil {
			return done, err
		}
		page := parseTrend(data, full)
		trendPut(rows, page.Rows, full, now)
		trendAdvance(st, page, now)
		st.At = now
		done++
	}
	return done, nil
}

// ghHubTracked: GET <Hub>/api/v1/github/tracked, 用推送密钥签
// HMAC-SHA256("GET\n/api/v1/github/tracked\n"+ts)。
func (s *Server) ghHubTracked(ctx context.Context) ([]string, error) {
	cfg := s.Store.Push()
	if cfg.URL == "" || cfg.Secret == "" {
		return nil, errors.New("没有登记 Hub 推送, 也没设 HXOA_GITHUB_TRACKED")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("Hub 推送地址不对")
	}
	ts := strconv.FormatInt(s.ghd.clock().Unix(), 10)
	ctx, cancel := context.WithTimeout(ctx, ghHubTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.Scheme+"://"+u.Host+ghTrackedPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(ghTsHeader, ts)
	req.Header.Set(ghSigHeader, PushSign(cfg.Secret, []byte("GET\n"+ghTrackedPath+"\n"+ts)))
	req.Header.Set("User-Agent", ServerVersion)
	req.Header.Set("Accept", "application/json")
	res, err := s.ghd.hubClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("问 Hub 关注清单: %v", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, ghHubMaxBody))
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Hub 关注清单 HTTP %d", res.StatusCode)
	}
	return parseTrackedBody(raw)
}

// parseTrackedBody 认 {"repos":["o/n"]} 与 {"repos":[{"repo":"o/n"}]}。
func parseTrackedBody(raw []byte) ([]string, error) {
	var body struct {
		Repos []any `json:"repos"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Repos == nil {
		return nil, errors.New("Hub 关注清单格式不对")
	}
	out := []string{}
	for _, r := range body.Repos {
		name, ok := r.(string)
		if !ok {
			name = js(jo(r)["repo"])
		}
		out = ghAddRepo(out, name)
	}
	return out, nil
}
