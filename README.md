# hxoa

把你本机的工作区安全地交给远端 AI (比如 Hark) 读写和执行命令, 就像它坐在你电脑前一样。

```
 远端 AI ── hxoa (客户端) ──HTTPS──> Cloudflare 隧道 ──> hxoad (你本机) ──> 你的目录
                                                          └─ 面板 http://127.0.0.1:7071 (只在本机)
```

三个部分, 一个仓库:

| 部分 | 位置 | 作用 |
|---|---|---|
| `hxoad` 后端 | `cmd/hxoad`, `internal/server` | 跑在你本机; 管工作区, 令牌, 版本校验, 命令执行, workers |
| 面板 前端 | `web/ui` (React + Tailwind + Radix, 构建到 `web/static` 编译进 hxoad) | 选目录, 开关 workers / 命令执行, 发令牌, 看谁在线, 合并 |
| `hxoa` 客户端 | `cmd/hxoa` | AI 那边用的命令行, 输出尽量省 token |

## 部署

### Docker Compose (推荐)

```bash
git clone https://github.com/HengXin666/hxoa.git && cd hxoa
./scripts/setup.sh            # 生成 .env: 你的 uid/gid 和可分享的根目录 (默认 $HOME)
docker compose up -d --build
```

打开 http://127.0.0.1:7071 :

1. 添加工作区: 选一个目录, 决定要不要开 **workers** 和 **允许执行命令**。
2. 新建连接: 填一个身份名 (如 `hark`), 复制弹出的连接提示, 原样发给 AI。
3. 面板上能看到每个连接是否在线, 最后访问时间, 操作数, 最近操作。删除连接后它立刻失去访问权, 在线数同步减少。

默认用免账号的 quick tunnel, 重启后地址会变 (面板和连接提示会自动用新地址)。要固定域名见 `docker-compose.named.yml`。

穿透方式在面板「公网访问」里选, 选择会保存, 重启后不变: Cloudflare 快速隧道, Cloudflare 固定域名, Tailscale Funnel, ngrok, 或任意自定义命令 (frp, `ssh -R` 到 localhost.run 等)。Cloudflare 走 7844 端口, 校园网和公司网常被挡, 这时换走 443 的 Tailscale Funnel 或 ngrok。

- 网络体检: 实测 DNS 是否被 TUN 代理改写, 443 与 7844 能否完成 TLS 握手 (分走系统路由和绕过代理从网卡直连两条), ngrok 和 Tailscale 是否可用, 给出结论和一键改法。隧道连续三次不通时自动体检, 只自动切换 Cloudflare 线路 (地址不变), 换提供商要你点。
- 稳定性: 每分钟从公网地址回连自己一次 (和 AI 同一条路), 按方式统计 1 小时到 30 天的可用率, 延迟和断线次数, 配趋势图, 存在数据目录的 `reach.json`。
- 各连接的体验: 按连接令牌统计 7 天内的请求数, 成功率, 往返延迟和失败。客户端在下一次请求时补报上一次的往返时间和没收到回应的请求 (超时, 断开, 隧道 5xx), 所以 hxoad 看不到的失败也算进去; 旧客户端只有服务端那一半。存在 `conn.json`。
- 复制连接提示时会当场验证公网能连进来, 不通就红字提示, 免得粘给 AI 白粘。

> Docker 模式下, AI 执行的命令跑在容器里 (镜像自带 git, gcc, python, node 等)。
> 如果需要你本机的完整工具链和环境, 用下面的原生方式。

### 原生运行

```bash
./scripts/run-native.sh       # 需要 Go 1.22+ 和 cloudflared
```

### 升级与重启

面板左下角 **版本与更新** (右上角的版本号也能点进去) 一直都在: 显示正在运行的版本和提交, **检查更新**, **更新并重启**, 以及单纯的 **重启**。有新版本时版本号变成 "可升级到 vX" / "可更新 (N 个提交)"。按钮在后台跑一个任务, 页面实时显示每一步的输出, 重启完自动刷新。两种安装方式都支持:

- **发布版**: 从 GitHub Releases 下载本机架构的新版。
- **源码安装** (从本地仓库 `go build` 出来的, 包括拷到 `~/.local/bin` 再运行的): `git fetch` 后列出落后 origin 的提交; 点按钮后 `git pull --ff-only`, 依赖有变化 (或没装) 时 `npm ci`, `npm run build` 到 `web/static`, `go build`。源码目录有未提交的改动, 或本地分支和 origin 分叉时拒绝, 并写明原因和文件。已是最新时按钮变成 "重新构建并重启"。

源码目录按这个顺序找: 环境变量 `HXOA_SOURCE_DIR` > 面板里设置的 **源码目录** > 上次面板构建时记下的目录 > 程序所在的仓库 (如 `<仓库>/bin/hxoad`)。都没有时按发布版更新; 工作区里有 hxoa 仓库时面板会列出来, 点一下就设好。

不管哪种, 新版都先放到数据目录 (`<数据目录>/bin/hxoad`), 跑 `-version` 校验通过才原地 exec 成新版 (PID 不变, systemd / Docker / 手动运行都一样); 任何一步失败, 正在运行的版本都不受影响。以后重启时, 装的旧二进制发现数据目录里有更新的版本 (版本号更高, 或同版本但构建得更晚) 会自动交给它。想回退就删掉 `<数据目录>/bin/hxoad`。更新和重启只在本机面板可用, 走不了 agent API, 远程管理令牌也调不到。2.8.0 之前的版本没有这个按钮, 需要手动换一次二进制。

命令行: `hxoad upgrade [vX.Y.Z]` (不写版本就取最新) 下载本机架构的发布包, 按发布里的 `SHA256SUMS` 校验, 然后在后台 (setsid, 日志 `/tmp/hxoad-upgrade.log`) 备份并替换正在用的二进制 (`<文件>.bak-<旧版本>-<时间>`) 并重启: 有 HX-webx (`~/.hxwebx/agent-token`) 时经它的 API 停启服务 (`HXOA_WEBX_SERVICE`, 默认 `hxoa`), 保留它的启动包装; hxoad 跑在会自己重启它的 systemd 系统单元里时 (`/proc/<pid>/cgroup` 在 `/system.slice/<单元>.service`, 且该单元 `Restart=always` 或 `on-success`), 只换文件并停掉旧进程, 由单元拉起新版, 不另起进程, 免得端口被单元外的进程占住、单元起不来反复重启; 否则按原命令行和环境直接重启。之后探 7070/7071, 30 秒内起不来就换回备份。可以从 `hxoa exec` 里跑, 后台那半不随 hxoad 退出。`--wait` 在该版本还没发布时每 3 秒查一次, 等资产传上去再装, 合入后马上跑就能在发布一出时换上; `--also <ssh 主机>|hxoa:<profile>,...` 同时并行升级别的机器 (经 ssh 或 `HXOA_PROFILE=<profile> hxoa exec`, 那边用正在运行的 hxoad 的二进制执行), 例: `hxoad upgrade v2.35.0 --wait --also hxoa:vps` (那边走它自己的代理环境与 HX-PXY)。下载走哪条路: 有 `HTTPS_PROXY` / `https_proxy`, 再是 `ALL_PROXY` / `all_proxy` (http, https, socks5, socks5h; socks5h 按 socks5 用, 主机名照样交给代理解析, Go 1.22 的 Transport 不认 socks5h; `NO_PROXY` 盖住 github.com 时不用) 就经它; 都没有时先试本机 HX-PXY (mihomo): 端口取 `~/.local/share/hx-pxy-client/runtime/active.yaml` 的 `mixed-port`, 否则 `port`, 都没有用 17897, 对它 CONNECT github.com 成功就经它下载, 日志写 `经 HX-PXY http://127.0.0.1:17897`; 否则直连, 日志写明 HX-PXY 为什么没用上 (每个端口的错误); active.yaml 写的端口不通时也试 17897; 直连一次失败在连接上 (60 秒没数据, 被拒, 被重置, TLS 出错, 超时) 就马上再探 HX-PXY (等 5 秒, 不管开头探没探通), 连得上就改走它续传, 日志写 `直连卡住, 改走 HX-PXY 127.0.0.1:17897 续传`, 不通也写明原因; 资产回 404 (发布还在上传) 或 5xx 时按 3 秒起翻倍、最多 30 秒的间隔重试, 最多 10 分钟, 不算下载失败次数 (不先耗完直连的三次), 取最新版本, 下 SHA256SUMS 和 `--wait` 的轮询也一样; `HXOAD_UPGRADE_DIRECT=1` 强制直连。`hxoad doctor` 的「代理环境变量」一项按同一规则说 upgrade 走哪条。会话的 pstack mode 存在 `state.json` 的 `pstack_tasks`, 换版后不用重记; 计划和步骤从事件日志重放。

## 两种模式

**direct (workers 关)**: AI 直接改你的目录, 改动马上能看到。适合只有一个 AI 在改, 或者你不熟悉 git。

**worker (workers 开)**: 每个连接在 `.hxoa/workers/<身份>-<令牌id>` 的独立 git 工作树和分支 `hxoa/<身份>-<令牌id>` 里干活, 你的目录和其他 AI 都不受影响; 要不要合入、推送由你在对话里决定 (没有远端时用 `hxoa merge`); 你也可以在面板点 **合并** 把它的改动合进你当前的分支 (有冲突会自动撤销, 不会弄乱你的目录)。合并后分支会快进到你的分支, 它接着干活; 删除令牌时, 已全部合并的分支和干净的工作树会一起删掉, 没合并的留着。适合你和本地 Agent, 或多个 AI 并行。

**每个任务一条分支** (有 origin 的仓库): Agent 交带 issue 的计划 (`hxoa start` / `hxoa plan`, `issue: #N`) 时, 工作树干净就先 fetch, 从最新的 `origin/<主线>` 切出 `hxoa/<身份>-<令牌id>-i<N>` 并切过去, 共享分支原样留着; 有未提交改动时不切, 只提醒。面板的状态和 **合并** 跟着工作树当前的分支走。`git push` 和 `gh pr create` 前 hxoad 会 fetch: `origin/<主线>` 超出分支基点时在输出开头提示落后几个提交, 哪些文件两边都改了, 建议 `hxoa git rebase origin/<主线>` (只提示, 不自动变基); 推到一条开放 PR 属于别的 issue 的分支, 或在已有开放 PR 的分支上再 `gh pr create`, 会被拒绝并写明换分支的命令, 确属同一任务用 `hxoa git --skip-check push ...` 放行。

两种模式下写入都有版本校验, 见下。

## home 库 (共享上下文)

大项目里, 各会话除了改代码, 还需要一份共同的「现在是什么」: 架构说明, 接口契约, ADR, 各模块注意事项。把它放进一个单独的目录, 在面板左侧 **home 库** 一栏点 **+** 登记 (建议 direct, 所有会话在同一份上读写; 已经加成工作区的目录可以在它的 **设置 → 登记为 home 库** 里转过去), 然后在项目工作区的 **设置 → 关联 home 库** 下拉里选它 (只列登记过的 home 库, 下拉底部也能直接登记新的):

- 项目工作区的每个连接, 在 home 库里自动有一个同名连接 (home 库里已有同名且没被别的项目占用的连接就直接用); 多个项目关联同一个 home 库时, 每个项目的连接各配一个, 面板 home 库的连接页按来源项目分组。
- 一个登录两处可用: 命令前加 `-H` (`hxoa -H cat AGENTS.md`) 读写 home 库, 服务端换成配对的 home 连接; 不加的是项目库。`hxoa login` 先打印 home 库的 AGENTS.md, 再打印项目库的; **连接提示** 也按「先读 home 库契约, 再进项目库, 跨模块决定写回 home 库」排。两边的变更提示都在任一次调用的 stderr 出现。旧客户端的 `HXOA_PROFILE=home` 第二登录照样能用。
- 写入版本校验和变更提示照常生效: 别的会话改了你读过的 home 库文件, 下一次调用会提示。
- 删除项目连接, 取消关联或移除 home 库时, 自动建的 home 连接在没有连接再指向它时一起删掉; 你在 home 库里手动建的连接不受影响。
- home 库不能再关联别的 home 库, 也不能是工作区自己; 关联了 home 库的工作区要先取消关联才能登记成 home 库; 还有项目关联时不能改回普通工作区。
- 2.10.0 之前的 `state.json` 没有登记这一步: 启动时已经被某个项目关联为 home 库的工作区自动登记成 home 库, 关联照旧。

原理图见 [docs/home-repo.svg](docs/home-repo.svg)。

## 并行时的变更提示

A 在自己的分支里改到了 B 正在依赖的文件, B 如果不知道就会按旧内容继续写。hxoa 用服务端本来就看得到的事实解决这件事, 不需要 Agent 互相留言:

- 服务端记得每个连接读过/改过哪些文件。
- **worker 模式**: 每 10 秒看一次你的当前分支和 `origin/<同名分支>`; 有新提交进来时, 改动文件和每个连接读过的文件求交集, 有交集的连接在下一次 hxoa 调用时 stderr 多一行, 写明文件、新版行号和提交号 (自己分支已包含该提交的连接不提示)。
- **direct 模式**: 一个连接写了某文件, 读过它的其他连接下一次调用时收到提示; 每读一次只提示一次。
- **direct 模式, 绕过 hxoa 的改动**: `hxoa exec` 里的命令, 你本机的编辑器, `git pull` 改了某个连接读过的文件, 它下一次调用时也会收到提示 (服务端记着读取时的 mtime 和大小, 每个连接最多每 2 秒对自己的读集 stat 一遍); `hxoa ls` 过的目录里有文件新增、删除或改名时提示目录。适合把一个共享的 home 库 (架构说明, 接口契约, ADR) 设成 direct 工作区, 各项目库设成 worker 工作区, 每个 AI 用一个登录, home 库加 `-H`, 原理图见 [docs/home-repo-collab.svg](docs/home-repo-collab.svg)。
- 提示里只有路径、行号、提交号、写入者身份名, 连接之间没有任何文字通道。

提交门禁 (可选): 在工作区目录放 `.hxoa/checks.yml` (Agent 写不了 `.hxoa/`, 只有你能改), `git commit` / `git push` 前先跑覆盖到改动文件的检查, 不过就拒:

```yaml
checks:
  - name: typecheck
    run: npm run typecheck
    paths: [protocol, server, client/web]   # 可选: 改到这些目录才跑
    timeout: 600
```

## 观测日志 (Agent 读没读规则)

hxoad 把每个连接读过的 AGENTS.md, `.agents/rules.md`, skill 文件 (`.agents/skills/<名>/` 和 `.codex/skills/<名>/` 下), home 库 `wiki/` 页面, 以及所有写入, 提交, 提交检查和检查点, 追加到 `<数据目录>/events/YYYY-MM-DD.jsonl` (默认 `~/.config/hxoad/events/`, 按本地日期一天一个文件, 一行一个 JSON)。别的读取不记, 日志很小。写日志是异步的, 队列满就丢, 出错就忽略, 不会拖慢或弄失败任何请求。

- 登录: `hxoa login` 打印的 AGENTS.md 记为 `via: "login"` (送达); 2.11 之前的客户端没有这个标记, 连接后 5 秒内读根目录 AGENTS.md 也算送达。
- `hxoa exec` 里 `cat` / `sed` / `head` / `tail` / `less` / `rg` / `grep` 等读到这些文件也算 (尽力解析命令行和 `--stdin` 脚本, 跟踪 `cd`)。命令里的令牌和 `token=...`, `Bearer ...` 一类密钥打码, 最多 300 字。
- `git commit` 在结束时记一条, 带退出码和新的 HEAD。
- 经 home 库自动连接的请求记在项目连接名下 (`link` 是那个 home 连接), 同一个 Agent 的两个工作区算一个会话。
- 检查点: `hxoa ckpt <阶段> <决定> [--why ...] [--evidence <sha|file:line|命令>] [--result ...]`, 字段与 pstack show-me-your-work 的 TSV 一致。

字段和 AGENTS.md 链的判定见 [docs/PROTOCOL.md](docs/PROTOCOL.md#观测日志)。面板左下角 **观测** 是所有工作区, 所有连接合在一起的总览: 每个会话一行的规则覆盖矩阵 (home 库, 分区, 仓库, 子目录 AGENTS.md 和 rules 读了, 登录时送达, 写之前没读), skill 使用排行, 写之前漏读的仓库; 点进会话看每个仓库写入前的 AGENTS.md 链, 打开的 skill (有没有先读 SKILL.md), 检查点和完整时间线。另有一列 verify: 最后一次写入之后有没有 `hxoa ckpt verify ...`, 先只标红不拦截, 看一两周数据再决定要不要进提交闸门。深链接 `/observe/<会话 id>?since=30d&agent=hark`。数据来自 `GET /api/observe?since=168h`。

## 实时活动 (谁在干什么, 哪些在并行)

一个 Agent 常常开几个子 Agent 共用一个令牌并行干活。给每个子 Agent 起个名字, 面板就能分开显示:

```bash
hxoa --as w1 exec 'go test ./...'          # 或 HXOA_AGENT=w1 hxoa ...
hxoa ckpt plan "读契约; 写注册表; 测试"      # 开工先报计划
hxoa ckpt impl "注册表写完" --step 2        # 第 2 步完成
```

hxoad 在内存里按 (令牌, 子 Agent) 记: 正在跑的命令和跑了多久, 计划进度, 最近检查点, 写过的文件和仓库, 关联的 issue / PR (从命令, `gh` 的输出, 分支名和检查点里认出, 标题和状态用本机 `gh` 查), 最近 40 条操作, 30 分钟的每分钟操作数。页面顶部是各 Agent 的 Todo, 一列一个并排 (子 Agent 单独一列): 已完成的步骤和各自用时, 当前一步高亮并显示已用时间和一句摘要 (如 "改 6 个文件 (internal/server/), go test ×3 (1 失败)"), 后面是待做项; 没有在跑的命令又 10 分钟没信号的标 "无信号"。点任一步, 下面展开这条 lane 的步骤图: 每步用时, 摘要, 命令 / 读 / 写的数量和可展开的前 12 条, 测试和构建的通过失败, 返工次数。步骤按 `hxoa ckpt` 切分, 待做项来自 `ckpt plan` 或 `ckpt mode <playbook>` 的 playbook 步骤, 没有检查点时按自动推出的阶段 (阅读/规划, 编码, 验证, 审查, 返工, PR/CI, 合并, 等你) 显示, Agent 不用为它多报, 规则见 [docs/PROTOCOL.md](docs/PROTOCOL.md#实时活动)。下面是需要你看的事和每个 Agent 的卡片。启动时从观测日志回放。数据来自本机 `GET /api/activity`, 远程 `GET /v1/admin/activity`, 形状见 [docs/PROTOCOL.md](docs/PROTOCOL.md#实时活动)。

## 图床仓库 (issue / PR 里的图片)

引用分支里的图片会在分支删掉后裂掉; GitHub 附件又只能用网页登录上传, gh 令牌做不到, 登录一掉就卡住。`hxoa gh attach` 默认用 hxoad 所在机器的 gh 令牌, 把图片提交进一个公开的图床仓库 (默认 `<目标仓库的 owner>/hxoa-assets`, 没有就自动建), 链接固定到那次提交, 拿回 `https://raw.githubusercontent.com/<owner>/hxoa-assets/<提交>/<owner>/<仓库>/<年-月>/<随机>-<文件名>`:

```bash
hxoa gh attach flow.svg --repo owner/name                             # 打印 ![flow.svg](https://raw.githubusercontent.com/owner/hxoa-assets/<提交>/...)
hxoa gh attach a.png b.png --repo owner/name --issue 12 --body-file c.md   # c.md 里的 {{a.png}} 换成图片后发评论, 打印评论地址
hxoa gh attach a.png --repo owner/name --issue 12 --body-file c.md --edit-comment 123456   # 改已有评论
hxoa gh attach shot.png --repo owner/name --browser auto              # 老办法: 借本机浏览器的 github.com 登录传成 GitHub 附件
```

- 要求: hxoad 所在机器 `gh auth login` 过 (要 `repo` 权限), 或给 hxoad 设 `GH_TOKEN`; 每台跑 hxoad 的机器配一次, 之后所有连接都能用, 不靠谁的浏览器登录
- 换图床: 给 hxoad 设 `HXOA_ATTACH_REPO=owner/name`。图床必须公开 (私有的别人看不到图, 会拒绝); 不要改写它的历史, 链接按提交固定
- 同一次的多张图在一个提交里; 别人同时在传时按最新提交重试
- 每个连接默认都能用, 包括只读连接; 限定目录的连接只能传那些目录里的工作区文件 (客户端本地文件照传)。机主不想要时在面板工作区设置里关掉「允许 gh attach」, 只有机主能关
- 规则: 每个 issue 正文至少一张 SVG 流程图或架构图, 用 gh attach 上传。hxoad 在 pstack 提示 / 强制的连接上检查 `gh issue create` 的正文 (规则 `issue_diagram`, 认图床链接与 GitHub 附件), 没有图就提示 / 拒绝; 仓库的 `issue-diagram` workflow 对缺图的 issue 打 `needs-diagram` 标签并留一次说明, 补图后自动去掉, 不关 issue
- `--browser auto|firefox|chrome|chromium|edge|brave` (`--profile` 可指定) 走老办法: hxoad 只读浏览器 cookie, 不要密码, 不启动浏览器; 发评论仍走 REST 令牌
- Chrome 系在 Linux 要能经 secret-tool (GNOME 钥匙环) 或 kwallet-query (KDE) 读到密钥; 读不到时用 Firefox 最省事
- Docker 部署: 容器里的 `HOME` 不是你的家目录, 所以按 `HXOA_BROWSER_HOME` 找浏览器配置; compose 默认把它设成挂进来的 `HXOA_HOST_ROOT` (`setup.sh` 默认就是宿主家目录)。挂的不是家目录时, 把家目录 (或浏览器配置目录) 也挂进来并改 `HXOA_BROWSER_HOME`, 或用 `--profile`。容器里没有桌面钥匙环, Chrome 系通常解不开, 用 Firefox

## GitHub App (智能体的 gh 和 git 用 App 的令牌)

不配置时, 智能体经 `hxoa exec` / `hxoa git` 跑的 `gh` 和 `git push` 用机主自己的 gh 登录: 占机主个人的 5000 次/小时 API 额度, 开的 issue 和 PR 记在机主名下, GitHub 不给自己的动作发通知。配一个 GitHub App 后, 这些命令用 App 的安装令牌: 额度是 App 自己的, issue, PR, 评论和提交都以 `<slug>[bot]` 出现, 机主照常收到通知。只支持一个 App

建 App (一次):

1. GitHub → Settings → Developer settings → GitHub Apps → New GitHub App。名字随意 (决定 `<slug>[bot]`), Homepage 填仓库地址, 取消勾选 Webhook 的 Active
2. Repository permissions: Contents 读写, Issues 读写, Pull requests 读写, Metadata 只读 (默认); 要等 CI 和读失败日志 (`gh pr checks`, `gh run view`) 再加 Actions, Checks, Commit statuses 只读; 要让智能体改 `.github/workflows/` 再加 Workflows 读写。Where can this GitHub App be installed 选 Only on this account
3. 建好后记下 App ID; 页面底部 Generate a private key, 下载的 `.pem` 放在跑 hxoad 的机器上, `chmod 600`
4. 左栏 Install App → 装到你的账号, 选 All repositories 或智能体会碰的仓库

在跑 hxoad 的机器上 (Docker 部署时在容器里, 私钥放进挂载的目录):

```bash
hxoad gh-app set --app-id 123456 --key ~/.config/hxoad/hx-agent.pem   # 查 slug, 安装和 bot 账号, 写 github-app.json
hxoad gh-app status --check                                            # 换一次令牌, 看覆盖哪些仓库 (不打印令牌)
hxoad gh-app off                                                       # 回到机主自己的登录
hxoad gh-app set --role review --app-id 234567 --key ~/.config/hxoad/keys/review.pem  # 评审身份: gh pr review 与评审评论用它
hxoad gh-app pool --owner-reserve 0.2 --weight app:hx-agent=1          # 只读 gh 的令牌池: 你的登录留 20%, 权重
hxoad gh-app coauthor                                                  # 看 bot 提交带 Co-authored-by 谁 (默认你的 gh 登录)
hxoad gh-app coauthor "Ann <1+ann@users.noreply.github.com>" "Bo <bo@x.dev>"  # 换成这些人; --default 回到默认, --off 谁也不带
```

- 运行中的 hxoad 下一条命令就读到, 不用重启。`github-app.json` 在 hxoad 数据目录, 只记 App ID, 安装 ID, 私钥路径, slug 和 bot 账号 id; 私钥只在本机读, 不经中继, 不进配置
- 每条 exec 的环境: `GH_TOKEN` / `GITHUB_TOKEN` 为安装令牌; `https://github.com` 的 git 凭据只给 `x-access-token` + 令牌 (`GIT_CONFIG_*`, 不改任何 gitconfig; ssh 远端照旧用机主的密钥); 提交作者和提交者为 `<slug>[bot] <<bot id>+<slug>[bot]@users.noreply.github.com>`
- 合作者: bot 的每个提交和 squash 合入带 `Co-authored-by`, 计入合作者的贡献图. 默认是机主 gh 登录的 `login <id+login@users.noreply.github.com>` (取不到退回 git config 身份); 面板 GitHub App 页也能改. 提交靠 `core.hooksPath` 指向数据目录 `gh-app-kit/hooks`: `prepare-commit-msg` 加 trailer (`--no-verify` 也加, 不重复), 每个 hook 再转调仓库自己的 hook, 所以 `cd x && git commit`, `git -C`, 脚本里的提交都算; `gh pr merge` 经 PATH 前面的 `gh-app-kit/bin/gh`, 没给 `--body` 时正文为提交标题列表加合作者 trailer, 不再带 bot 自己
- 角色: `github-app.json` 是 author (提交, push, 开 PR/issue); `--role <角色>` 写 `github-app.<角色>.json`. `gh pr review` 和评审评论 (`gh api` POST 到 pulls/N/reviews, pulls/N/comments) 用 review 角色, 没配就用 author; `hxoa exec --gh-role <角色>` 显式指定
- 令牌池: 整条命令里的 GitHub 调用都是只读 (gh api GET, pr view/checks/list/diff, run list/view, search ...) 时, 在所有 App 和机主 gh 登录里挑 `权重 × 已用 / (上限 × (1 - 保留))` 最小的, REST 与 GraphQL 分开算, 过 reset 归零; 额度靠 `GET /rate_limit` (不计额度) 每分钟最多读一次. 机主默认保留 20%, 池子用完时回到 author. hxoad 后台的 gh 读 (直连数据, CI 状态) 也走池子, 但只在命令带 `-R` 或 `repos/<owner>/<name>` 时; viewer 查询仍用机主. 面板 GitHub App 页列出每个身份的剩余额度
- 令牌 1 小时有效, hxoad 只放在内存里, 剩不到 35 分钟就换新 (exec 最长 30 分钟); 命令输出里出现令牌一律换成 `[gh-app-token]`
- 命令目录的 origin 是 App 没装到的 GitHub 仓库时, 这条命令照旧用机主的登录, stderr 多一行说明; 换令牌失败时同样回退并说明原因, 一分钟内不重试
- hxoad 自己在后台调的 gh (CI 状态, pstack 门禁) 和 `hxoa gh attach` 仍用机主的 gh 登录

## 构建防护 (exec 限额)

AI 经 `hxoa exec` 跑的命令都是 hxoad 的子进程。一棵 Gradle 截图测试就能把 8G 的机器顶到负载 131 (HX-AIOA#1120), 所以 hxoad 自己兜底:

- 每个 exec 放进单独的 cgroup `exec/job-<id>`, 所有 exec 共用 `exec` 的限额; 超了内存, 内核整棵杀掉那个 job (`memory.oom.group`), hxoad 本身在旁边的 `hxoad` 叶子里不受影响
- 需要 cgroup v2 和委派: systemd 单元加 `Delegate=yes`, 并且不能开 `ProtectControlGroups` (install.sh 已这样生成)
- 重型构建 (gradlew, tsc, vite, pnpm build/test/typecheck, cargo/go build/test, docker build 等, 按命令位置识别, 不看引号里的字) 按 `HXOA_BUILD_GUARD` 处理:
  - `limit` (默认): 能加限额就照跑, 加不上 (没委派, Docker 里, 非 Linux) 就拒绝
  - `block`: 一律拒绝, 提示到自己的容器 `hxoa pull` + `hxoa run`, 跑不了的交给 CI
  - `off`: 不拦也不限
- 限额: `HXOA_EXEC_MEMORY_MAX` (默认内存的 1/4), `HXOA_EXEC_SWAP_MAX` (256M), `HXOA_EXEC_CPUS` (核数一半), `HXOA_EXEC_PIDS` (1024); 启动日志打一行 `exec 限额已开: ...` 或没开的原因

## 桌面操作 (只有 KDE Plasma)

hxoad 所在机器是 KDE Plasma (Wayland) 时, 远端 AI 可以 `hxoa desk shot` 截图, 再用 `hxoa desk click / drag / scroll / key / type` 直接操作你的桌面: hxoad 自己建一个虚拟鼠标和键盘 (uinput), 和人操作一样, 开箱即用, 不用开任何开关或加参数。你能看到一个蓝色虚拟光标跟着 AI 的每个动作走 (点击有水波纹, 旁边写着「AI · 点击」「AI · 输入 12 字」等)。AI 操作时会动到真实的鼠标指针和键盘焦点, 你和它同时操作会互相打断。怕它误操作时, 让它只用 `hxoa desk draw` 在屏幕上画手绘的箭头, 圈, 框, 下划线和文字气泡指给你看, 你自己点: 标注画在点击穿透的遮罩上, 不碰鼠标键盘焦点和剪贴板, 几秒后自己淡出, `hxoa desk clear` 立即清掉。AI 每次截图后, 屏幕上会用淡蓝方框和一道轻扫光标出它拍到的范围 (约 1 秒淡出, 不闪白, 不进截图); 不想看到就让它加 `--no-frame` 或设 `HXOA_DESK_FRAME=off`。别的机器上这组命令不存在: 路由的回复和未知路径一样, 连接提示和 guide 里都不出现。

- 要求: spectacle, qdbus6, kscreen-doctor, wl-clipboard (Plasma 6 都带); 跑 hxoad 的用户能写 `/dev/uinput` (在 `input` 组或有 uaccess); 虚拟光标用 Plasma 自带的 Qt 6 `qml` 和 layer-shell-qt, 没有也能操作
- 输入文字经剪贴板粘贴 (中文不走输入法), 粘贴后还原原剪贴板; 剪贴板历史 (Klipper) 里会留下这段文字
- 只给能 exec 的连接: 只读, 限目录, 关了 exec 或严格模式的连接看不到也用不了
- 截图走专门的端点, 返回 JPEG 和坐标映射

细节见 [docs/PROTOCOL.md](docs/PROTOCOL.md) 的「桌面」。

## 防止编辑冲突

- 每次读取都返回文件的 `version` (内容哈希); 按行读取还会返回这几行的 `range_version`。
- 每次写入都必须带上版本: 整文件写和 `replace` 用 `version`, 按行改可以只用 `range_version`。
- 从读取到写入之间, 只要文件 (或那几行) 被任何人改过, 包括你本地的编辑器和别的 Agent, 写入就返回 `conflict` (HTTP 409, 客户端退出码 3), 什么都不会写。
- 服务端对同一文件的 "检查 + 写入" 加锁, 写入是临时文件 + rename, 不会写出半个文件。
- 新建文件用 `--new`, 目标已存在会被拒绝, 不会误覆盖。
- 不允许 `..` 和符号链接越出工作区, 不允许直接写 `.git/` 和 `.hxoa/`。

## 客户端

```bash
hxoa login <token> --base <url>
hxoa guide                     # 完整用法和规则
hxoa ls src -d 2
hxoa grep 'func main' -g '*.go'
hxoa cat src/main.go 40 80 -n  # stderr: # src/main.go v=… lines 40-80/312 rv=…
hxoa replace src/main.go -v <v> --old '旧' --new '新'
hxoa patch src/main.go 40 42 -r <rv> < new_lines.txt
hxoa exec 'go test ./...'      # --timeout, --bg, hxoa job <id> --wait 60
hxoa exec --on devbox 'make'   # 经 ssh 在开发机执行, --dir 是远端目录
hxoa ssh devbox                # 之后 exec 默认在 devbox 执行, --local 单次回本机, hxoa ssh --off 回本机; 文件命令和 git 仍作用于本机工作区
hxoa pull src ./local-src      # 整个目录打包下载
```

协议细节见 [docs/PROTOCOL.md](docs/PROTOCOL.md)。

## 安全

- 令牌就是身份, 每个连接一个, 随时在面板删除; 删除工作区会吊销它的所有令牌。
- 面板 (7071) 默认只绑 127.0.0.1, 从不经过隧道; 隧道只暴露 agent API (7070)。
- 面板登录见下面「面板账号」。
- 可以按工作区关闭命令执行, 只保留文件读写。
- 状态保存在 `data/state.json` (权限 0600)。


## 远程管理

面板 "远程管理" 里可以建管理令牌 (默认没有, 即关闭), 让别的 App (如 HX-AIOA) 经公网地址 `/v1/admin/*` 管理工作区, 连接令牌, 选目录和合并, 并一键拿到连接提示。等于这台机器的远程控制权, 只交给信任的 App; 不能远程建管理令牌或改隧道。接口见 [docs/PROTOCOL.md](docs/PROTOCOL.md)。

## 容器工作区 (云 Agent 在自己的容器里干活)

测试, 搜索和编辑不必跑在本机: 云 Agent 把工作区拉进自己的容器, 原生编辑, 在容器里跑测试, 改完推回; 本机 hxoad 只做导出, 回写 (过和 `hxoa write` 一样的 pstack 闸门), 实时活动和在线状态, 提交推送仍在本机用 `hxoa git`

```bash
hxoa pull ./proj              # 空目录: 建副本, 拿快照; 已有副本: 拿本机的新改动
cd proj && vim internal/x.go  # 任何工具
hxoa run -- go test ./...     # 在容器跑, 命令, 退出码, 用时和末尾输出记进面板当前步骤
hxoa push                     # 先拉再推; 本机同时改过的文件退回冲突, 不覆盖
hxoa sync --watch &           # 每 2 秒拉推一次, 每 10 秒心跳; 断开 30 秒且有没推的改动时面板标红
hxoa git commit -am '...'     # 本机提交 (跑 checks.yml)
```

冲突时副本保留自己的版本, 本机版本放在 `.hxoa/copy/theirs/<路径>`, 合并后 `hxoa push --resolved <路径>`。协议见 [docs/PROTOCOL.md](docs/PROTOCOL.md)「容器副本」

连接提示默认带一段让 Agent 这样做 (`prompts/copy.md`)。代码不能离开本机的仓库 (比如公司内网仓库), 在面板工作区设置里关掉「提示 Agent 用容器副本」(或 `PATCH /api/workspaces/{id}` 给 `{"copy_hint": false}`, 远程管理同样), 这个工作区的提示词就不带这段, Agent 直接读写本机; 只有机主能关, 默认开

## 本机 ↔ VPS 工作区同步

本机和 VPS 上同名的工作区 (如 `HX-AIOA`) 双向同步工作树, 含没提交的改动: 每端把变化记成有序的操作日志, 对端按序重放 (临时文件 + rename), 断线后按序号续传; 同一个文件两边都改了按改动时间后者覆盖, 时间相同以 VPS 为准, 时钟偏差按 VPS 校正; 遵守 `.gitignore`, 不搬 `.git`, `node_modules` 和大文件; 两边分支不同时暂停

```bash
hxoad sync on HX-AIOA HX-Home                         # VPS 上 (hub)
hxoad sync peer https://<VPS 地址> <VPS 的管理令牌>     # 本机上 (客户端)
hxoad sync on HX-AIOA HX-Home
hxoad sync status                                     # 最后同步时间, 待推送数, 错误
```

本机有, VPS 没有的工作区: 本机连着 VPS 时自动报清单, VPS 面板左侧列成「远端占位」, 那边点新建只建空目录, 第一次被连接用到才部分克隆并同步; 本机工作区设置里关掉「映射到远端」就不报

设计, 范围和限制见 [docs/SYNC.md](docs/SYNC.md)

## 面板账号

面板有自己的登录页, 右上角菜单里可以改用户名和密码 (保存后其它地方的登录全部失效)。账号存在数据目录的 `auth.json` (PBKDF2 哈希), 会话是签名 cookie, 7 天有效, 重启不掉线; 连续输错 5 次会锁一会儿。

| 配置 | 作用 |
|---|---|
| `HXOA_ADMIN_PASSWORD` / `-admin-password` | 初始密码, 用户名 `admin`。在面板里保存过账号后就不再用它 |
| `HXOA_PANEL_AUTH=password` (默认) | 面板自己登录 |
| `HXOA_PANEL_AUTH=none` / `-panel-auth none` | 面板不做登录, 交给前面的反向代理 (如雷池「身份认证」、SSO 网关)。只在面板端口只能经由它访问时使用 |

本机使用且没设密码时, 面板直接打开, 可以在菜单里设置账号。面板监听非本机地址时必须有账号, 或者用 `none` 模式。

把面板和 agent API 放在同一个域名下 (例如 VPS 上用雷池/nginx 反代): `/v1/` 转给 7070, 其余转给 7071, 并设 `HXOA_PUBLIC_URL=https://你的域名`, 连接提示就会带这个地址。用 `none` 模式交给雷池认证时, 记得让 `/v1/` 不走雷池的身份认证, 否则 hxoa 客户端连不上 (它用令牌认证)。

改前端: `cd web/ui && npm install && npm run dev` (把 `/api` 代理到本机 7071), 改完 `npm run build` 并提交 `web/static`。

## GitHub 直连 (/v1/github/*)

HX-AIOA 的 GitHub 页先直接读 hxoad, 不等 Hub 的低频快照。hxoad 每 30 分钟用本机 `gh` 的登录 (`gh api` 子进程, hxoad 不读也不存 GitHub 令牌) 拉一次: 走势 (一次 GraphQL, 补历史时多翻最多 10 页), 动态 (`/users/<login>/events`), 关注仓库的开着的 PR / Issue 与最近 CI。失败按 5, 10, 20, 30 分钟退避, 一个仓库失败不影响其它; 同一时间只跑一轮。

- 数据存在数据目录的 `github-direct.json` (0600), 重启后照样能读
- 关注清单: 环境变量 `HXOA_GITHUB_TRACKED=owner/a,owner/b` 优先; 没设就用推送密钥签名问一次 Hub 的 `GET /api/v1/github/tracked`, 拿到后缓存, 不再问
- 五个只读端点: `repos`, `repos/{owner}/{name}`, `daily?days=&tz=` (东区分钟数), `trend?tz=&repo=` (IANA 时区), `activity?since=&until=`, 回应与 Hub 的 `/api/v1/github/*` 同形; 用总览令牌, 来源限制同总览, `ctx:` 账号的令牌回 403
- 还没拉到数据时回 503 `github_not_ready` (浏览器改读 Hub); 不直连的路径 (如 history) 回 400 `github_not_direct`; 从不为 "没数据" 回 404
- 错误写进状态文件和日志前都隐去 `ghp_...` / `github_pat_...` / `Bearer ...`
