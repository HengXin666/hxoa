package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/wsync"
)

const syncUsage = `hxoad sync: 本机工作区与 VPS 工作区双向同步 (按工作区名配对)

  hxoad sync status                     各工作区的同步状态
  hxoad sync on <工作区名>...            开同步 (名字是面板里的工作区名)
  hxoad sync off <工作区名>...           关同步
  hxoad sync peer <VPS 地址> <管理令牌>   这台当客户端, 连 VPS 的 hxoad (令牌在 VPS 面板「远程管理」里建)
  hxoad sync peer off                   不连别人, 这台当 hub (VPS 上就是这样)
  hxoad sync set interval 3s            扫描与同步间隔
  hxoad sync set max-size 4MiB          超过的文件不同步
  hxoad sync set exclude dist,build     未跟踪文件里跳过的目录名 (default 恢复默认)
  hxoad sync set mirror-root <目录>      hub 从占位新建工作区放在哪 (default 放在多数工作区所在的目录)

  占位与懒同步: 客户端每 30 秒把工作区清单报给 hub (面板里关了「映射到远端」的不报),
  hub 面板列成占位, 新建后第一次用到才克隆和同步; 见 docs/SYNC.md

  -data <目录>  hxoad 的数据目录, 和运行中的 hxoad 一致 (默认同 hxoad)
运行中的 hxoad 一秒内读到改动; status 读它写的状态文件`

func syncCLI(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(out)
	data := fs.String("data", env("HXOA_DATA", defaultData()), "state directory")
	fs.Usage = func() { fmt.Fprintln(out, syncUsage) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	a := fs.Args()
	if len(a) == 0 {
		fs.Usage()
		return 2
	}
	set, err := wsync.LoadSettings(*data)
	if err != nil {
		fmt.Fprintln(out, "读同步设置失败:", err)
		return 1
	}
	switch {
	case a[0] == "status":
		return syncStatus(*data, set, out)
	case (a[0] == "on" || a[0] == "off") && len(a) > 1:
		for _, name := range a[1:] {
			set.On = toggle(set.On, name, a[0] == "on")
		}
	case a[0] == "peer" && len(a) == 2 && a[1] == "off":
		set.Peer, set.Token = "", ""
	case a[0] == "peer" && len(a) == 3:
		if !strings.HasPrefix(a[1], "http://") && !strings.HasPrefix(a[1], "https://") {
			fmt.Fprintln(out, "VPS 地址要是 http(s) 网址")
			return 2
		}
		set.Peer, set.Token = strings.TrimRight(a[1], "/"), a[2]
	case a[0] == "set" && len(a) == 3:
		if err := applySet(&set, a[1], a[2]); err != nil {
			fmt.Fprintln(out, err)
			return 2
		}
	default:
		fs.Usage()
		return 2
	}
	if err := wsync.SaveSettings(*data, set); err != nil {
		fmt.Fprintln(out, "保存失败:", err)
		return 1
	}
	fmt.Fprintln(out, "已保存; 运行中的 hxoad 一秒内生效, hxoad sync status 看结果")
	return 0
}

func toggle(list []string, name string, on bool) []string {
	var res []string
	for _, n := range list {
		if n != name {
			res = append(res, n)
		}
	}
	if on {
		res = append(res, name)
	}
	return res
}

func applySet(set *wsync.Settings, key, val string) error {
	switch key {
	case "interval":
		d, err := time.ParseDuration(val)
		if err != nil || d < 500*time.Millisecond {
			return fmt.Errorf("interval 要是不小于 500ms 的时长, 如 3s")
		}
		set.Interval = val
	case "max-size":
		n, err := parseSize(val)
		if err != nil {
			return err
		}
		if n > wsync.LimitMaxBytes {
			return fmt.Errorf("max-size 最大 16MiB (一个文件要装进一次推送)")
		}
		set.MaxBytes = n
	case "exclude":
		set.Exclude = []string{}
		if val == "default" {
			set.Exclude = nil
		} else if val != "" && val != "none" {
			for _, x := range strings.Split(val, ",") {
				if x = strings.TrimSpace(x); x != "" {
					set.Exclude = append(set.Exclude, x)
				}
			}
		}
	case "mirror-root":
		set.MirrorRoot = ""
		if val != "default" {
			set.MirrorRoot = val
		}
	default:
		return fmt.Errorf("不认识的设置 %s (interval, max-size, exclude, mirror-root)", key)
	}
	return nil
}

func parseSize(s string) (int64, error) {
	mult := int64(1)
	for _, u := range []struct {
		suf string
		n   int64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}} {
		if strings.HasSuffix(s, u.suf) {
			s, mult = strings.TrimSuffix(s, u.suf), u.n
			break
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("大小写成 4MiB, 512KiB 或字节数")
	}
	return n * mult, nil
}

func syncStatus(data string, set wsync.Settings, out io.Writer) int {
	role := "hub (不连别人, 客户端以它为准)"
	if set.Peer != "" {
		role = "客户端, 连 " + set.Peer
	}
	fmt.Fprintf(out, "本机 %s, 角色 %s, 间隔 %s\n", set.Node, role, set.Every())
	rep, err := wsync.ReadReport(data)
	stale := err != nil || rep.At.IsZero() || time.Since(rep.At) > 10*time.Second
	names := append([]string{}, set.On...)
	for _, n := range rep.Want {
		if !set.IsOn(n) && !stale {
			names = append(names, n)
		}
	}
	if len(names) == 0 && (stale || len(rep.Placeholders) == 0 && rep.OfferError == "") {
		fmt.Fprintln(out, "没有工作区开同步; hxoad sync on <工作区名>")
		return 0
	}
	if stale {
		fmt.Fprintln(out, "hxoad 没在运行, 或者还是不支持同步的旧版本 (状态文件不是最新的)")
	}
	byName := map[string]wsync.WSReport{}
	for _, w := range rep.Workspaces {
		byName[w.Name] = w
	}
	for _, name := range names {
		w, ok := byName[name]
		line := name + ": "
		if !set.IsOn(name) {
			line = name + " (hub 在用, 自动同步): "
		}
		switch {
		case !ok:
			line += "等待 hxoad 接手"
		case w.Error != "":
			line += "错误: " + w.Error
		default:
			line += "正常"
		}
		if ok {
			if !w.LastSync.IsZero() {
				line += fmt.Sprintf(", 最后同步 %s", w.LastSync.Format("01-02 15:04:05"))
			}
			line += fmt.Sprintf(", 文件 %d, 待推送 %d, 时钟偏差 %dms", w.Files, w.Pending, w.OffsetMS)
			if w.Branch != "" {
				line += ", 分支 " + w.Branch
			}
		}
		fmt.Fprintln(out, line)
	}
	if !stale && rep.OfferError != "" {
		fmt.Fprintln(out, "上报工作区清单失败: "+rep.OfferError)
	}
	if !stale && len(rep.Placeholders) > 0 {
		fmt.Fprintf(out, "占位 %d 个 (客户端有, 这里没有; 在面板新建, 用到时才同步):\n", len(rep.Placeholders))
		for _, p := range rep.Placeholders {
			line := "  " + p.Name + " 来自 " + p.From
			if p.Branch != "" {
				line += ", 分支 " + p.Branch
			}
			if p.Remote != "" {
				line += ", 远端 " + p.Remote
			}
			fmt.Fprintln(out, line+", 上报于 "+p.Seen.Format("01-02 15:04:05"))
		}
	}
	return 0
}

func runSyncCLI() {
	if len(os.Args) > 1 && os.Args[1] == "sync" {
		os.Exit(syncCLI(os.Args[2:], os.Stdout))
	}
}
