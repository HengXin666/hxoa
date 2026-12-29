package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/ghapp"
)

const ghAppUsage = `hxoad gh-app: 智能体经 hxoa 跑的 gh 和 git 改用你的 GitHub App (走 App 的额度, 以 <slug>[bot] 出现)

  hxoad gh-app set --app-id <ID> --key <私钥.pem> [--installation <安装 ID>] [--role <角色>]
                         查 App 的 slug, 安装和 bot 账号, 写进数据目录的 github-app.json;
                         App 只装在一个账号上时安装 ID 不用给.
                         --role 给另一个角色配 App, 写 github-app.<角色>.json: review 做 gh pr review 与评审评论,
                         其他角色只靠 hxoa exec --gh-role 用; 没配的角色用 author (github-app.json)
  hxoad gh-app status [--check]   看所有角色的配置和令牌池; --check 换一次令牌, 看能用和覆盖哪些仓库 (不打印令牌)
  hxoad gh-app off [--role <角色>] 删掉该角色的配置; author 的删掉后回到用你自己的 gh 登录
  hxoad gh-app pool [--owner-reserve 0.2] [--owner | --no-owner] [--weight app:<slug>=2 | owner=1 ...]
                         只读的 gh 在所有 App 和你的 gh 登录里挑额度用得最少的 (gh-pool.json);
                         你的登录留出 owner-reserve 的额度给你自己, 权重大的身份显得更忙. 不带参数看当前
  hxoad gh-app coauthor [--default | --off | "名字 <邮箱>" ...]
                         bot 的提交和 squash 合入带 Co-authored-by 谁, 计入其贡献图; 不带参数看当前.
                         默认是你 gh 登录的账号 (noreply 邮箱); --off 谁也不带

  -data <目录>  hxoad 的数据目录, 和运行中的 hxoad 一致 (默认同 hxoad)
运行中的 hxoad 在下一条命令读到改动, 不用重启; 私钥只存路径, 只在本机读`

// ghAPI is the GitHub API base; tests point it at a fake
var ghAPI = ""

func runGhAppCLI() {
	if len(os.Args) > 1 && os.Args[1] == "gh-app" {
		os.Exit(ghAppCLI(os.Args[2:], os.Stdout))
	}
}

func ghAppCLI(args []string, out io.Writer) int {
	if len(args) == 0 || (args[0] != "set" && args[0] != "status" && args[0] != "off" && args[0] != "coauthor" && args[0] != "pool") {
		fmt.Fprintln(out, ghAppUsage)
		return 2
	}
	fl := flag.NewFlagSet("gh-app "+args[0], flag.ContinueOnError)
	fl.SetOutput(out)
	fl.Usage = func() { fmt.Fprintln(out, ghAppUsage) }
	data := fl.String("data", env("HXOA_DATA", defaultData()), "state directory")
	appID := fl.Int64("app-id", 0, "App ID")
	keyPath := fl.String("key", "", "private key .pem")
	inst := fl.Int64("installation", 0, "installation ID")
	check := fl.Bool("check", false, "take a token to check")
	dflt := fl.Bool("default", false, "credit the owner")
	off := fl.Bool("off", false, "credit nobody")
	role := fl.String("role", ghapp.RoleAuthor, "the role the App acts in")
	reserve := fl.Float64("owner-reserve", -1, "share of the owner's limit kept out of the pool")
	withOwner := fl.Bool("owner", false, "put the owner's gh login in the pool")
	noOwner := fl.Bool("no-owner", false, "keep the owner's gh login out of the pool")
	var weights []string
	fl.Func("weight", "member=weight", func(v string) error { weights = append(weights, v); return nil })
	if err := fl.Parse(args[1:]); err != nil || (fl.NArg() > 0 && args[0] != "coauthor") {
		return 2
	}
	name, err := ghapp.RoleFile(*role)
	if err != nil {
		fmt.Fprintln(out, "hxoad gh-app:", err)
		return 2
	}
	path := filepath.Join(*data, name)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cl := &ghapp.Client{API: ghAPI}
	switch args[0] {
	case "set":
		if *appID <= 0 || *keyPath == "" {
			fl.Usage()
			return 2
		}
		err = ghAppSet(ctx, cl, path, *appID, *keyPath, *inst, out)
	case "status":
		for i, r := range ghapp.Roles(*data) {
			if i > 0 {
				fmt.Fprintln(out)
			}
			name, _ := ghapp.RoleFile(r)
			fmt.Fprintf(out, "[%s] ", r)
			if err = ghAppStatus(ctx, cl, filepath.Join(*data, name), *check, out); err != nil {
				break
			}
		}
		if len(ghapp.Roles(*data)) == 0 {
			err = ghAppStatus(ctx, cl, path, *check, out)
		}
		if err == nil {
			err = ghPoolCLI(*data, -1, false, false, nil, out)
		}
	case "pool":
		err = ghPoolCLI(*data, *reserve, *withOwner, *noOwner, weights, out)
	case "coauthor":
		err = ghAppCoauthor(path, *dflt, *off, fl.Args(), out)
	case "off":
		if err = os.Remove(path); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err == nil && *role == ghapp.RoleAuthor {
			fmt.Fprintln(out, "已关掉 GitHub App, gh 和 git 用你自己的登录")
		} else if err == nil {
			fmt.Fprintf(out, "已关掉 %s 角色的 App, 它的命令改用 author\n", *role)
		}
	}
	if err != nil {
		fmt.Fprintln(out, "hxoad gh-app:", err)
		return 1
	}
	return 0
}

func ghAppSet(ctx context.Context, cl *ghapp.Client, path string, appID int64, keyPath string, inst int64, out io.Writer) error {
	keyPath, err := filepath.Abs(keyPath)
	if err != nil {
		return err
	}
	key, err := ghapp.ReadKey(keyPath)
	if err != nil {
		return err
	}
	if st, err := os.Stat(keyPath); err == nil && st.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(out, "注意: 别的用户也能读 %s, 建议 chmod 600\n", keyPath)
	}
	slug, err := cl.App(ctx, appID, key)
	if err != nil {
		return fmt.Errorf("App ID 或私钥不对: %w", err)
	}
	all, err := cl.Installations(ctx, appID, key)
	if err != nil {
		return err
	}
	in, err := pickInstallation(all, inst)
	if err != nil {
		return err
	}
	cfg := &ghapp.Config{AppID: appID, InstallationID: in.ID, KeyPath: keyPath, Account: in.Account.Login, Slug: slug}
	if old, err := ghapp.Load(path); err == nil {
		cfg.Coauthors = old.Coauthors
	}
	tok, err := cl.NewToken(ctx, cfg, key)
	if err != nil {
		return err
	}
	if cfg.BotID, err = cl.BotID(ctx, slug, tok.Value); err != nil {
		return err
	}
	if err := ghapp.Save(path, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "已配置 GitHub App %s (ID %d), 写进 %s\n", slug, appID, path)
	printApp(cfg, tok, out)
	fmt.Fprintln(out, "运行中的 hxoad 从下一条命令起生效")
	return nil
}

func pickInstallation(all []ghapp.Installation, want int64) (*ghapp.Installation, error) {
	for i := range all {
		if all[i].ID == want || (want == 0 && len(all) == 1) {
			return &all[i], nil
		}
	}
	if len(all) == 0 {
		return nil, errors.New("App 还没装到任何账号: 在 App 设置页 Install App 装到你的账号")
	}
	var l []string
	for _, x := range all {
		l = append(l, fmt.Sprintf("%d (%s)", x.ID, x.Account.Login))
	}
	if want != 0 {
		return nil, fmt.Errorf("App 没有安装 %d, 有: %s", want, strings.Join(l, ", "))
	}
	return nil, errors.New("App 装在多个账号上, 用 --installation 选一个: " + strings.Join(l, ", "))
}

func ghAppStatus(ctx context.Context, cl *ghapp.Client, path string, check bool, out io.Writer) error {
	cfg, err := ghapp.Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(out, "没配置 GitHub App, gh 和 git 用你自己的登录")
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "GitHub App %s (ID %d), 配置 %s\n", cfg.Slug, cfg.AppID, path)
	if !check {
		printApp(cfg, nil, out)
		return nil
	}
	key, err := ghapp.ReadKey(cfg.KeyPath)
	if err != nil {
		return err
	}
	tok, err := cl.NewToken(ctx, cfg, key)
	if err != nil {
		return err
	}
	printApp(cfg, tok, out)
	fmt.Fprintf(out, "令牌可用, 到 %s 过期\n", tok.Expires.Local().Format("15:04"))
	return nil
}

func ghPoolCLI(data string, reserve float64, withOwner, noOwner bool, weights []string, out io.Writer) error {
	p, err := ghapp.LoadPool(data)
	if err != nil {
		return err
	}
	changed := false
	if reserve >= 0 {
		p.OwnerReserve, changed = &reserve, true
	}
	if withOwner || noOwner {
		if withOwner && noOwner {
			return errors.New("--owner 和 --no-owner 只能选一个")
		}
		p.NoOwner, changed = noOwner, true
	}
	for _, w := range weights {
		k, v, ok := strings.Cut(w, "=")
		f, err := strconv.ParseFloat(v, 64)
		if !ok || err != nil || k == "" {
			return fmt.Errorf("--weight 要写成 app:<slug>=2 或 owner=1, 收到 %q", w)
		}
		if p.Weights == nil {
			p.Weights = map[string]float64{}
		}
		p.Weights[k], changed = f, true
	}
	if changed {
		if err := ghapp.SavePool(data, p); err != nil {
			return err
		}
	}
	owner := fmt.Sprintf("在池里, 保留 %.0f%% 额度给你", p.Reserve()*100)
	if p.NoOwner {
		owner = "不在池里"
	}
	fmt.Fprintf(out, "令牌池: 所有 App + 你的 gh 登录 (%s)\n", owner)
	keys := make([]string, 0, len(p.Weights))
	for k := range p.Weights {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(out, "  权重 %s = %g\n", k, p.Weights[k])
	}
	return nil
}

func ghAppCoauthor(path string, dflt, off bool, list []string, out io.Writer) error {
	n := len(list)
	if dflt {
		n++
	}
	if off {
		n++
	}
	if n > 1 && (dflt || off) {
		return errors.New("--default, --off 和名单只能选一个")
	}
	switch {
	case dflt:
		if err := ghapp.SetCoauthors(path, nil); err != nil {
			return err
		}
	case off:
		if err := ghapp.SetCoauthors(path, &[]string{}); err != nil {
			return err
		}
	case len(list) > 0:
		if err := ghapp.SetCoauthors(path, &list); err != nil {
			return err
		}
	}
	cfg, err := ghapp.Load(path)
	if err != nil {
		return err
	}
	printCoauthors(cfg, out)
	return nil
}

func printCoauthors(cfg *ghapp.Config, out io.Writer) {
	switch {
	case cfg.Coauthors == nil:
		fmt.Fprintln(out, "  合作者: 你 gh 登录的账号 (默认)")
	case len(*cfg.Coauthors) == 0:
		fmt.Fprintln(out, "  合作者: 不带 (--off)")
	default:
		fmt.Fprintln(out, "  合作者: "+strings.Join(*cfg.Coauthors, ", "))
	}
}

func printApp(cfg *ghapp.Config, tok *ghapp.Token, out io.Writer) {
	fmt.Fprintf(out, "  安装: %s (安装 ID %d)\n", cfg.Account, cfg.InstallationID)
	switch {
	case tok == nil:
	case tok.All:
		fmt.Fprintf(out, "  仓库: %s 的全部仓库\n", cfg.Account)
	default:
		var l []string
		for r := range tok.Repos {
			l = append(l, r)
		}
		sort.Strings(l)
		fmt.Fprintf(out, "  仓库: %d 个 %s; 别的仓库照旧用你自己的登录\n", len(l), strings.Join(l, ", "))
	}
	fmt.Fprintf(out, "  身份: %s <%s>\n", cfg.BotName(), cfg.BotEmail())
	fmt.Fprintf(out, "  私钥: %s\n", cfg.KeyPath)
	printCoauthors(cfg, out)
}
