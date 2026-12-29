# hxoa 协议 v2

所有 agent 请求带 `Authorization: Bearer <token>`。响应都是 JSON; 失败时为
`{"ok":false,"error":"...","code":"...","current_version":"..."}`。

| code | HTTP | 含义 |
|---|---|---|
| conflict | 409 | 读取后文件被改过; `current_version` 是现在的版本 |
| exists | 409 | `if_match:"new"` 但文件已存在 |
| no_match / ambiguous | 409 | replace 的 old 没找到 / 出现多次 |
| not_found | 404 | 路径不存在 |
| denied | 403 | 越出工作区, 写 .git/.hxoa, 命令执行已关闭, 只读令牌的写操作, 或越出令牌的 paths |
| unauthorized | 401 | 令牌无效或已删除 |
| too_large | 413 | 大文件 (>512K) 没给行范围 |

版本是内容 sha256 的前 16 个十六进制字符。

## 端点

| 方法 路径 | 说明 |
|---|---|
| GET `/v1/hello?via=login` | 工作区, 身份, 模式, 根目录, 分支, `ro`, `paths`; 同时记一次在线。`via=login` 只用于观测日志 |
| POST `/v1/bye` | 客户端登出, 面板显示已断开 |
| GET `/v1/ls?path=&depth=&max=` | `{entries:[{p,d,b}]}`, 跳过 .git node_modules 的内部 |
| GET `/v1/read?path=&start=&end=&via=` | `{version, lines, start, end, range_version, content}` |
| POST `/v1/write` | `{path, content, if_match}`; if_match = 版本 / `"new"` / `"*"` |
| POST `/v1/patch` | `{path, if_match \| range_match, edits:[...]}` 见下 |
| POST `/v1/rm` | `{path, if_match}` |
| POST `/v1/mv` | `{from, to, if_match}` |
| POST `/v1/mkdir` | `{path}` 建目录 (含缺的上级) → `{created}`; 已有同名目录 created 为 false, 同名文件为 exists |
| POST `/v1/grep` | `{pattern, path, glob, fixed, icase, max}` → `{text}` |
| POST `/v1/exec` | `{cmd, dir, timeout, bg, stdin}` → `{code, stdout, stderr, ms, timed_out}` 或 `{job}`; 前台命令 60 秒还没结束就返回 `{running: true, job, stdout, stderr}`, 命令继续在后台跑; `gated: true` = 这条 git commit/push 会先跑 .hxoa/checks.yml |
| POST `/v1/ckpt` | `{phase, decision, why, evidence, result}` → `{ok, ts, logged}`; phase 和 decision 必填, 记进观测日志 |
| GET `/v1/job?id=&wait=&kill=1` | 后台任务状态和输出; wait 单次最多 50 秒 |
| GET `/v1/tar?path=&all=1` | 目录的 tar.gz |
| POST `/v1/merge` | worker 模式: 把自己的分支合进用户当前分支 (同面板合并) |
| POST `/v1/gh/attach` | 用 hxoad 所在机器浏览器的 github.com 登录上传 issue / PR 附件, 见下 |
| GET `/v1/ws/pull?origin=&after=` | 容器副本拉取本机的改动, 见「容器副本」 |
| POST `/v1/ws/push` | 容器副本按基线推回改动, 是一次写入 |
| POST `/v1/ws/run` | 上报容器副本里跑完的一条命令 |
| POST `/v1/ws/beat` | 容器副本的心跳和未推改动数 |
| POST `/v1/desk/shot` | 只在 KDE Plasma 机器上: 截图, 见「桌面」 |
| POST `/v1/desk/act` | 只在 KDE Plasma 机器上: 鼠标, 键盘, 窗口, 见「桌面」 |

任何响应都可能带 `X-Hxoa-Notice`: base64 的 JSON 字符串数组, 客户端逐行以 `# ` 打到 stderr。内容只有服务端观察到的事实:
- 你读过或改过的文件被同工作区的别的连接改了 (direct 模式: 对方写入时; worker 模式: 有提交进了用户当前分支或 `origin/<同名分支>`, 每 10 秒看一次; 自己分支已包含该提交的连接不提示), 带文件、新版行号、提交号。
- 前台 exec 超过 60 秒转后台的 job 结束了。
连接之间没有文字通道。
`/v1/exec` 的命令里有 `git commit` 或 `git push` 且用户目录里有 `.hxoa/checks.yml` 时, 先跑覆盖到改动文件 (push 时为相对 origin/主线的改动) 的检查, 全过才执行原命令, 否则退出码 97; `skip_check: true` 跳过并在面板标红。

机主用 `hxoad gh-app set` 配了 GitHub App (数据目录的 `github-app.json`) 时, `/v1/exec` 的子进程环境多 `GH_TOKEN` / `GITHUB_TOKEN` (安装令牌), `https://github.com` 的 git 凭据 helper (`GIT_CONFIG_*`, 先清空再只给 `x-access-token`) 和 `GIT_AUTHOR_*` / `GIT_COMMITTER_*` (`<slug>[bot]`); stdout / stderr 里的令牌换成 `[gh-app-token]`。有合作者 (`github-app.json` 的 `coauthors`, 缺省为机主) 时还多 `HXOA_COAUTHORS` (每行一个 `名字 <邮箱>`), `core.hooksPath` (`GIT_CONFIG_*`, 指向数据目录 `gh-app-kit/hooks`, 加 `Co-authored-by` 后转调仓库自己的 hook) 和 PATH 前置的 `gh-app-kit/bin` (`gh pr merge` 没给 `--body` 时补带 trailer 的正文)。`ExecReq.gh_role` (`hxoa exec --gh-role`) 指定这条命令用哪个角色的 App; 不给时 hxoad 按命令行判断: 全是只读 GitHub 调用的命令走令牌池 (可能用机主自己的登录, 此时不注入), `gh pr review` 与评审评论用 review 角色, 其余用 author。面板 `GET /api/gh-app` 多 `roles` (其他角色的 App) 和 `pool` (每个身份的 core/graphql 余量), `DELETE /api/gh-app?role=<角色>` 关掉一个角色。面板 `PUT /api/gh-app/coauthors` `{"coauthors": [...]|[]|null}` 改合作者。命令目录的 origin 是安装范围外的 GitHub 仓库, 或换不到令牌时不注入, stderr 开头多一行 `# GitHub App ...`。

### 令牌范围 (`ro`, `paths`)

令牌可以收窄, 由建令牌的人设定 (面板或远程管理), 每个请求在执行前检查, 拒绝时返回 `denied` 并记一条操作记录:

- `ro: true`: 拒绝 write, patch, rm, mv, mkdir, exec, merge, ws/push; ls, read, grep, tar, ckpt, job, ws/pull 照常。
- `paths: ["docs", "src/api"]`: 工作区相对的目录前缀。请求里的 `path` / `from` / `to` 必须在某个前缀里, 按给出的路径和解析符号链接后的真实位置都检查一遍。
  ls, grep, tar 指向前缀的上级目录 (含根目录) 时放行, 但只返回前缀里的内容 (以及通往前缀的目录); grep 只在前缀里搜。
  设了 `paths` 就不能 exec (命令不受目录限制); gh/attach 只能传前缀里的工作区文件。空数组或含根目录 = 整个工作区。
- 经 `-H` 用配对的 home 令牌时: `ro` 取登录令牌和 home 令牌的并集; `paths` 不继承 (home 库是另一棵目录树), 只看 home 令牌自己的; 但登录令牌有 `paths` 时 exec 仍关闭。

`hello` 返回生效的 `ro` 与 `paths`, 连接提示也写明。

### 桌面 (`desk`, 只有 KDE Plasma)

hxoad 在 Linux 上探测用户的 KDE Plasma (Wayland) 会话, 用来截图和用自己的虚拟鼠标键盘直接操作桌面: 会话运行目录 (`XDG_RUNTIME_DIR`, 缺省 `/run/user/<uid>`) 里有 Wayland 套接字和 DBus `bus`, PATH (加 `/usr/bin`, `/usr/lib/qt6/bin`) 里有 spectacle, qdbus6 (或 qdbus), kscreen-doctor, wl-copy, wl-paste, journalctl, `/dev/uinput` 可写, KWin 在会话 DBus 上应答。不需要开关, 参数或额外安装。hxoad 自己的环境常常没有会话变量 (可能比桌面先起), 所以按 uid 推出来: hxoad 为桌面起的每个程序 (spectacle, kscreen-doctor, qdbus, wl-copy, qml ...) 都带齐 `XDG_RUNTIME_DIR`, `WAYLAND_DISPLAY`, `DBUS_SESSION_BUS_ADDRESS` (自身环境里的值指向不存在的套接字时也重新推), 缺任何一个就不探测成功、不起任何程序 (缺环境的 Qt 程序会崩, 经 DBus 唤起的 xdg-desktop-portal-kde 会反复 core dump)。探测结果缓存: 没找到 30 秒后再试, 找到了 5 分钟复查一次。

没找到时 `/v1/desk/*` 的回复与未知路径逐字节相同 (`404 {"ok":false,"error":"hxoad agent API; 用 hxoa 客户端连接","code":"not_found"}`), `hello` 没有 `desk` 字段, 客户端的 `hxoa desk` 报「未知命令 desk」, guide 也不出桌面段落。找到时, 只有能 exec 的连接可以用: 工作区关了 exec, `ro`, 设了 `paths` (登录令牌或在用的令牌), 严格模式都返回 `denied`; `hello` 的 `desk: true` 说明这个连接能用。机器检查在连接检查之前, 所以别的机器上只读令牌也看不出区别。

坐标是 KDE 逻辑像素, 整个桌面一个坐标系 (kscreen 的排布, 多屏多缩放), 布局是 `{screens:[{name, rect:{x,y,w,h}, scale}], box}`, 屏幕逻辑尺寸 = 当前模式尺寸 / 缩放 (转 90° 的对调宽高)。

- `shot` `{screen, region:{x,y,w,h}, window, scale, pointer, marks, no_frame}` → `{id, jpeg, w, h, crop, scale, layout}`。spectacle `-b -n -f` 拍整个桌面 (图像对布局包围盒是统一倍数, 两块屏 1.5x / 1.7x 时是 2 倍), 按 `screen` (名字或从 1 起的序号) / `window` (活动窗口的外框) / `region` 裁剪, 缩放到 `scale` (每逻辑像素的图像像素; 缺省让最长边不超过 1920, 不超过截图原始分辨率), 面积平均缩小后编 JPEG (`jpeg` 在 JSON 里是 base64, 不受 exec 64K 输出上限影响)。拍的时候虚拟光标先隐藏, 标注也先隐藏, `marks: true` 时留着标注。hxoad 为每个令牌记最近 32 张图的 `{crop, scale}`: 逻辑坐标 = crop 起点 + 图上像素 / scale。拍完 (不在拍的时候) 遮罩把 crop 标给用户看, `no_frame: true` 不标: `overlay.json` 多 `frame: {id, at, pieces: [{rect, edges: [{side, from, to}]}]}`, crop 按屏切成每块屏上的一块, 两块屏相接的那段边不画, 所以跨屏区域是一个框, 整个桌面沿各屏外沿描一圈; qml 见到新 `id` 播一次: 边是 2px 的 `#2d7ff9` (55% 不透明) 加向内 14px 的渐变光晕 (22%), 一道 10% 的光带从区域顶扫到底 (650ms), 整体 140ms 淡入, 停 360ms, 500ms 淡出, 共 1 秒, 鼠标穿透不取焦点; 下一张截图照样先藏起它; 遮罩没起来时 hxoad 只写不播, 超过 2 秒的 frame 不再写出。
- `act` `{op, ...}` → `{at, note, windows, layout}`。动作直接用真实的指针和键盘, 默认可用:

| op | 读的字段 | 做什么 |
|---|---|---|
| `move` | `at` | 指针移到 `at` |
| `click` | `at`, `button` (left / right / middle), `count` (1-3) | 移过去再按下松开 |
| `drag` | `at`, `to` | 在 `at` 按住左键, 分 15 步移到 `to` 松开 |
| `scroll` | `dy` (正数向下), `dx`, `at` (可选) | 滚轮, 一次最多 50 格 |
| `key` | `keys` | 组合键 (如 `ctrl+shift+t`, US 键位) |
| `type` | `text`, `paste_key` (缺省 `ctrl+v`) | wl-copy 放进文字, 按粘贴键, 350ms 后还原原剪贴板; 不经输入法 |
| `focus` | `window` (id 或标题片段) | KWin 激活那个窗口 |
| `draw` | `marks` (1-20 条 `{kind, pts, text, color}`), `hold` (秒, 0 为 8, 最长 120) | 只在遮罩上画手绘标注, 不动指针, 键盘, 焦点和剪贴板, 不建 uinput 设备 |
| `clear` | | 清掉所有标注, `note` 写清了几条 |
| `windows` | | KWin 的普通窗口: `{id, title, app, pid, rect, client, active, minimized}` |
| `layout` | | 只回 `layout` |

`draw` 的 `kind` 与 `pts`: `arrow` 两点 (尾, 尖), `circle` / `box` / `underline` 两点 (要标的矩形的两角), `text` 一点 (气泡左上角) 且 `text` 必填; 其他种类的 `text` 是旁注 (箭头尾部外侧, 矩形下方, 贴屏幕底边时放上方); 旁注和气泡出了屏幕边就挪回第一个点所在的屏内; 文字最多 200 字; `color` 是 `red` (缺省) / `blue` / `green` / `orange`。别的 op 忽略 `marks`。

`shot` 有值时 `at` / `to` 和标注的每个点都是那张图上的像素, 换算后不在任何屏幕上就拒绝。指针和键盘是 hxoad 用 `/dev/uinput` 建的两个虚拟设备 (`EV_ABS` 0..32767 的绝对指针映射到整个逻辑包围盒, 没有加速, 实测两块屏落点误差 0 像素; 键盘和滚轮), 第一次动作时建, 闲 10 分钟删掉。窗口列表和切换是临时加载的 KWin 脚本 (qdbus `org.kde.KWin /Scripting loadScript`, 脚本 `print` 带随机标记的 JSON, 从 `journalctl --user` 读回, 再卸载)。

虚拟光标让用户看到 AI 在做什么: 第一个带位置或标签的动作时, hxoad 起 Qt 6 的 `qml` (qt6-declarative) 跑内嵌的 `overlay.qml`, 每块屏一个 layer-shell (layer-shell-qt) 的 Overlay 层, 输入穿透, 不要键盘, 不抢焦点; 没有 layer-shell 模块时去掉那几行, 退成普通的无边框穿透窗口。它每 40ms 读一次 `<运行目录>/hxoa-desk/overlay.json` (原子替换): 蓝色圆环跟着真实指针滑到动作的坐标 (拖动先到起点再到终点), 点击时一圈水波纹, 旁边标签写「AI · 点击」「AI · 输入 12 字」「AI · 按键 ctrl+a」等; 5 秒没动作淡出, 2 分钟没动作或任一会话 `bye` 时退出; 截图时先隐藏。没有 `qml` 时照常操作, 只是没有光标。

标注画在同一个遮罩进程里: `overlay.json` 多 `marks: [{id, kind, pts, text, color (色值), until (unix 毫秒)}]` (只留没过期的, 最多 20 条, 超了丢最旧的) 和 `hide_marks`。qml 按 `id` 定种子生成抖动折线 (箭头和线带一点弧度, 圈画过头一截, 框的边在角上出头), 白边衬底, 450ms 从头画到尾, 到 `until` 前 700ms 淡出; 文字用装了的楷体或手写字体 (LXGW WenKai, KaiTi, STKaiti, Comic Sans MS 等, 都没有就用默认字体), `text` 种类外面套一个手绘的白底气泡。进程在最后一条标注淡出 5 秒后才可能因空闲退出; `clear` 让它立即退出, 下一个动作或标注再起。

每个 `act` / `shot` 记进操作记录和实时活动 (`desk-act` / `desk-shot`, 目标写动作和坐标, 不写输入的文字), 归到当前会话进行中的计划项。

### gh/attach

默认 (`browser` 为空或 `repo`): hxoad 用本机 gh 令牌 (`GH_TOKEN` / `GITHUB_TOKEN` / `gh auth token`) 经 Git 数据 API 把文件提交进图床仓库 (`HXOA_ATTACH_REPO`, 默认 `<目标 owner>/hxoa-assets`, 没有就建成公开仓库, 私有的拒绝): 每个文件一个 blob, 基于默认分支最新提交建树与提交, 改 ref, 撞上别人同时提交 (422/409) 就重读最新提交重试, 最多 4 次。文件放 `<目标 owner>/<目标仓库>/<年-月>/<8 位随机>-<安全文件名>`, 返回 `https://raw.githubusercontent.com/<图床>/<提交>/<路径>`, 回复的 `browser` 为 `repo`, `profile` 为图床仓库。`browser` 为 `auto` 或浏览器名时走老办法: gh 令牌建不了附件, 借本机浏览器的 github.com 网页登录, 用纯 HTTP 走评论框的上传流程 (取页面里的仓库 id, `POST /upload/policies/assets`, 按返回的表单传到存储, 再 `PUT` 确认), 不启动浏览器。每个连接默认可用 (含只读连接); 工作区设了 `no_attach` (面板「允许 gh attach」关掉) 时返回 `denied`。`hello` 的 `attach` 字段说明这个连接能不能用。

仓库规则: 每个 issue 正文至少一张 SVG 流程图或架构图, 用 gh attach 上传。pstack 提示 / 强制的连接跑 `gh issue create` 时, hxoad 读 `--body` / `--body-file` / `$(cat f)` / stdin 的正文, 找不到 `![名.svg](https://raw.githubusercontent.com/<owner>/<名>/<40 位提交>/....svg)` 或 `![名.svg](https://github.com/user-attachments/assets/...)` 就提示 / 拒绝 (规则 `issue_diagram`); 开 issue 不算写入, 不需要先记 mode。

请求 `{repo, issue, files:[{name, path | data}], body, edit_comment, browser, profile}`:

- `files`: `path` 是工作区相对路径 (`-H` 时为 home 库), 由 hxoad 读; 或 `data` 内联 (JSON 里是 base64), 客户端对本地存在的文件这样传。`name` 缺省取路径的文件名
- `issue`: 上传时打开的 issue 或 PR 编号, 缺省用仓库首页
- `body`: 有就发评论 (`edit_comment` 有值时改那条评论), 每个 `{{name}}` 换成 `![name](url)`; 走 GitHub REST, 令牌依次取 hxoad 的 `GH_TOKEN`, `GITHUB_TOKEN`, `gh auth token`
- `browser`: `auto` (缺省) / `firefox` / `chrome` / `chromium` / `edge` / `brave`; `profile`: hxoad 机器上的配置目录或 cookie 文件

响应 `{ok, uploads:[{name, url, markdown}], browser, profile, login, comment_url, missing, error}`; `missing` 是正文里没有占位符的文件; 已上传部分文件后某步失败时仍是 200, `ok: false` 且 `error` 写明原因。找不到有效登录返回 `denied`, 让机主在本机浏览器登录 github.com, 从不要密码。

cookie 来源: Firefox (`cookies.sqlite`, 只取默认容器, 含未合并的 `-wal`) 与 Chromium 系 (`Network/Cookies`; Linux 经 secret-tool / kwallet-query 取密钥, 也认 `v10` 固定密钥, macOS 经钥匙串, Windows 经 DPAPI; Chrome 127+ 在 Windows 上的 `v20` 应用绑定加密解不开)。`auto` 按 cookie 文件修改时间从新到旧试, 跳过 `user_session` 已过期或页面上已不是登录状态的配置。配置根目录按 `HXOA_BROWSER_HOME` (缺省为家目录) 找。

### patch

```json
{"path":"a.go","if_match":"<version>","edits":[
  {"op":"lines","start":10,"end":12,"lines":["新的第10行","..."]},
  {"op":"lines","start":30,"end":29,"lines":["插在第30行前"]}
]}
```

- `lines`: 行号都指读取时的文件, 多个编辑一次原子应用, 不能重叠。
- `replace`: `{"op":"replace","old":"...","new":"...","all":false}`, old 默认必须唯一。
- 一次 patch 不混用两种 op。
- `range_match`: 只配一个 `lines` 编辑, 校验的是那几行的 `range_version`;
  范围外的改动不影响, 范围内或行号移动都会冲突。

## 观测日志

`<数据目录>/events/YYYY-MM-DD.jsonl`, 一行一个事件, 只追加, 按本地日期分文件。可选字段为空时省略:

| 字段 | 说明 |
|---|---|
| `ts` | RFC 3339 时间 |
| `tok`, `label` | 令牌 id 和身份名, 从不写密钥。经 home 库自动连接的请求记在项目令牌下, `link` 是 home 令牌 id |
| `agent` | 子 Agent 名, 来自请求头 `X-Hxoa-Agent`; 没有或不合法时省略 |
| `sess` | 登录会话 id, 来自请求头 `X-Hxoa-Session` (2.19.0 起); 没有或不合法时省略 |
| `ws`, `root` | 工作区名和根目录 (worker 模式是工作树) |
| `op` | `connect`, `read` (文件 API), `exec` (命令行里读到的文件), `write`, `commit`, `gate`, `ckpt` |
| `act` | write 的具体操作: write, patch, rm, mv, mkdir |
| `via` | connect: `login` / `hello`; read: `login` (login 打印的, 即送达) / `cat` |
| `path`, `real` | 相对 root 的路径 (root 外为绝对路径), `real` 解开软链接, 链判定按它匹配 |
| `class` | `{kind, layer, skill, role, scope}`: kind 为 `agents_md` (layer `home` / `area` / `repo` / `sub`), `rules`, `skill` (role `skill_md` / `reference` / `script`), `wiki`, `other` |
| `repo` | `{area, name, root, home}`: area 是 HX-Home 的分区, `home` 为 home 库本身, `ws` 为没登记在分区里的仓库 |
| `need` | write: 这个文件的 AGENTS.md 链上存在的文件 `[{layer, real}]` |
| `cmd`, `code`, `sha` | exec / commit: 打码截断的命令, 退出码, 提交后的 HEAD |
| `ok`, `skipped`, `failed` | gate: checks.yml 是否通过, 是否 `--skip-check`, 没过的检查 |
| `ckpt` | `{phase, decision, why, evidence, result, steps, step}`, `steps` 只在 phase 为 plan 时有 |

只记有分类的读取 (kind 不是 other), 以及全部写入, 提交, 检查和检查点。分类: home 库 (登记为 home 库, 或根目录有 `repos.tsv`) 的根目录是 home 层, 其下含 AGENTS.md 的子目录是分区, 分区里的目录 (多为软链接) 是仓库; 不在分区里的仓库按最近的 `.git` 认, 它所在工作区关联了 home 库时 home 层同样适用。

AGENTS.md 链在读取时计算, 不存: 同一令牌的事件按时间排, 间隔超过 30 分钟分成两个会话。会话里每个仓库的第一次写入, 它的 `need` 里每一项要在这次写入之前被 `read` 或 `exec` 读过 (`via: login` 记为送达), 否则记为 missed。会话结论: 一次 AGENTS.md 都没读为 `no_agents`, 有仓库缺层为 `missed`, 没写入为 `read_only`, 否则 `ok`。本机面板 `GET /api/observe?since=<Go duration, 默认 168h>[&session=<id>]` 返回 `{dir, sessions}`, 会话 id 是 `<令牌 id>-<首个事件的 unix 秒>`, 带 session 时附上事件。

链提醒: 一个连接第一次在某个仓库里读, 写或 exec (exec 的目录, 每个 cd, 读命令点名的路径都算), 而它所在会话还没读过那里链上的某份 AGENTS.md 时, 服务端往这个连接的变更提示队列里放一条 "你在 <仓库> 里动手了, 但还没读 ...", 下一次调用的 stderr 就会出现, 不管客户端版本。每个连接每个仓库只提醒一次; 记录只在内存里, hxoad 重启后从头算。

每个会话还带: `repos` (写入或提交过的仓库, `area/name`), `cells` (覆盖矩阵的一行: `home` `area` `repo` `sub` 各为 read / delivered / missed / none, `rules` 在第一次写入前读为 read, 之后才读为 late, 有写入没读为 missed), `skills` (打开过的 skill, 每个带首次读的文件和 `order`: SKILL.md 最先读为 ok, 引用文件先于它为 late, 没读 SKILL.md 为 none), `ckpts` (检查点和时间), `verified` (只记录不拦截的规则: 最后一次写入之后有 phase 含 verify 或 验证 的检查点为 ok, verify 之后又写过为 stale, 有写入没有 verify 为 none, 没写入时省略)。`.agents/pstack/skills/<名>/` 下的文件也按 skill 记。

## 实时活动

让用户看到每个 Agent 和它的子 Agent 此刻在干什么, 哪些在并行。

子 Agent 标识:

- 客户端: 环境变量 `HXOA_AGENT=<名>` 或全局参数 `--as <名>` (参数优先, 写在命令前, 可与 `-H` 任意顺序)。名字规则同身份名 `^[a-zA-Z0-9][a-zA-Z0-9._-]{0,31}$`, 不合法时客户端报错退出 (退出码 2)。
- 每个请求带头 `X-Hxoa-Agent: <名>`; 没设时不带。服务端把它记进每个事件的 `agent`, 不合法的头当作没有。
- 同一令牌没带 agent 的请求归到 agent `""` (面板显示为令牌身份名本身, 如 `hark`)。
- 会话: 客户端每次 `login` 生成一个会话 id (旧配置第一次用时补上, `-H` 共用), 每个请求带头 `X-Hxoa-Session`。lane 按 (令牌, agent, 会话) 分开, id 为 `<令牌>:<agent>@<会话>`, 不带会话头的旧客户端仍是 `<令牌>:<agent>`; 计划和 step 也按 lane 分开, 同一令牌的并行会话不互相覆盖。
- 每条 lane 带连接字段: `space` / `root` (令牌所属工作区, `-H` 的请求也归项目), `client`, `pstack`, `attach`, `branch` (worker 分支)。面板总览按 工作区 › 连接 (令牌) › 会话 排成树。

计划与进度:

- `hxoa ckpt plan "步骤一; 步骤二; 步骤三"`: phase 为 plan, 按 `;` 或 `；` 切成 `steps` (去空白, 丢空项, 最多 20 步, 每步最多 80 字符)。新 plan 覆盖旧 plan, 进度归零。旧客户端发来的 plan 没有 `steps` 但 decision 含分隔符时, 服务端按同样规则切分。
- 任意 ckpt 加 `--step N` (1 起) 表示第 N 步完成; `done` 是收到过的最大 N, 不超过步数。没有计划时 step 不生效。

注册表在服务端内存里, key 是 (令牌 id, agent), 和事件一样, 经 home 库自动连接的请求记在项目令牌下。每个成功的请求都算一次操作 (`hxoa job` 轮询不算)。exec 开始时记为 `current`, 结束 (前台返回, `--bg` 任务结束, 或前台超过 60 秒转后台后结束) 时清掉, 并在 `recent` 那一条上记 `dur` 和 `ok`。启动时回放当天和前一天的 events jsonl, 重启不丢计划, 检查点, 写入和仓库; 日志只记有分类的读取和点名了文件的命令, 所以回放出的 `ops` 是下限, 重启前在跑的命令不会出现在 `current`。超过 24 小时没活动 (且没有在跑的命令) 的条目删掉。

阶段 (`phases`) 由 hxoad 已经看到的信号推出, Agent 不用额外上报:

| 阶段 | 信号 |
|---|---|
| read 阅读/规划 | 读文件, 没认出的命令, 阶段名没认出的检查点 (弱信号) |
| code 编码 | 文件 API 写入, 命令里的 shell 写入 |
| verify 验证 | 测试/构建/类型检查命令 (同观测的 `verifyCmd`) |
| review 审查 | `gh pr review`, `gh pr diff`, 程序名含 review 的命令 |
| rework 返工 | 审查或推送之后的写入 |
| ship PR/CI | `git push`, `gh pr create/checks/ready`, `gh run watch/view/rerun/list` |
| merge 合并 | `gh pr merge`, `hxoa merge`, 推到 main / master |
| blocked 等你 | 只来自检查点 |

弱信号只延长当前阶段, 例外是当前在 blocked, 或当前是 verify/review/ship/merge 且离上个信号超过 2 分钟, 这时切到 read。一条命令按它最强的一段算 (merge > ship > review > verify)。

检查点的阶段名按词映射 (英文短词要整词相等, 长词可作前缀, 中文包含即可), 认出的是强信号并标 `hint`: blocked/wait/ask/阻塞/等, rework/fixup/返工/打回, review/audit/审, merge/land/合并/合入, ship/pr/ci/push/release/推送/发布, verify/test/check/验证/测试, code/build/impl/fix/编码/实现, mode/plan/design/read/issue/investigate/计划/设计/阅读/调研。`hxoa ckpt phase <名> [说明]` 用说明的第一个词当阶段名。

步骤 (`steps`) 是每条 lane 的 Todo, 同样不要 Agent 多报:

- 一条检查点结束当前一步, 起点是上一条检查点 (或 lane 的第一次操作)。`mode` / `entry` / `playbook` / `plan` 检查点之前没有任何操作时不算一步
- 待做项: `hxoa ckpt plan` 的步骤; 没有 plan 时, `hxoa ckpt mode <playbook>` 读 home 库 `.agents/pstack/skills/poteto-mode/playbooks/<playbook>.md` 的编号步骤 (每步取第一句, 最多 20 步) 预填, 这些步骤也记进那条检查点事件的 `ckpt.steps`, 重启可回放。新的 plan 或 mode 换掉待做项
- 对应: 带 `--step N` 的检查点完成第 N 项; 不带的按顺序完成下一项, 但这份待做项里用过 `--step` 之后, 只有 `--step` 推进, 其余检查点按自己 decision 的第一行单列一步
- 统计: 每步累计 `stats.n` (cmd, read, write, test, test_fail, build, build_fail, commit, rework, 以后可加) 和 `stats.top` (每类最多 12 个不同条目, 带次数和失败数)。测试和构建按观测的 `verifyCmd` 认, 命令里有 test, pytest, vitest, playwright, 截图的算测试, 其余算构建
- 摘要 `summary` 由统计拼出: 写了几个文件和共同目录, 前两个测试/构建命令的次数和失败, 没有写和检查时是读和命令数, 再加返工和提交次数
- 持久化: 结束一步的检查点事件带 `stats` (这一步的统计), 回放时用它, 所以重启后已结束的步骤不变; 当前未结束的一步按日志重建, 是下限
- 一条检查点都没有的 lane 退回阶段: 最近 12 段阶段各算一步, `src` 为 `phase`

接口: 本机面板 `GET /api/activity` (面板登录保护), 远程 `GET /v1/admin/activity` (管理令牌)。两者返回同一形状:

```ts
type Activity = { now: string /* 服务器时间 RFC3339 */; agents: AgentActivity[] };
type AgentActivity = {
  id: string;            // `${tok}:${agent}`, 稳定
  ws: string;            // 工作区名 (最近一次请求的)
  home: boolean;         // 这个工作区是 home 库
  tok: string;           // 令牌 id
  label: string;         // 令牌身份名
  agent: string;         // 子 Agent 名, 可为 ""
  state: "working" | "idle" | "quiet";
                         // working: 有正在跑的 exec, 或 2 分钟内有操作
                         // idle: 2 到 30 分钟没操作; quiet: 超过 30 分钟
  current?: { op: string; target: string; since: string };
                         // 正在跑的 exec, 有多个时取最新开始的 (target 是脱敏截断的命令, 最多 200 字); 没有则省略
  plan?: { steps: string[]; done: number; at: string };     // at: 计划或进度最后一次变化
  ckpt?: { phase: string; decision: string; result?: string; at: string };  // 最近一个检查点
  ops: number;           // 本条目累计操作数
  writes: number;        // 写入次数 (文件 API 的写入, 加上命令里点名写入仓库内的文件)
  files: string[];       // 最近写过的文件 (相对路径, 去重, 新的在前, 最多 30)
  repos: string[];       // 动过的仓库 "area/name"
  started: string;       // 第一次操作
  last: string;          // 最后一次操作
  recent: { id: number; at: string; op: string; act?: string; target: string; dur?: number /* ms, exec */ ; ok?: boolean }[];
                         // 最近 40 条, 新的在前; id 跨条目唯一, 同一条一直不变; target 是路径或脱敏命令或 ckpt 的 decision
  spark: number[];       // 最近 30 分钟每分钟的操作数, 30 个, 最旧在前
  ckpts: number;         // 本条目累计检查点数
  fails: number;         // 本条目累计失败数 (命令失败, 提交检查未过或跳过, pstack 拒绝)
  attention: Attn[];     // 需要人看的原因, 最早的在前; 没有时为 []
  last_err?: Attn;       // 最近一次失败, 解决后也保留
  links: Link[];         // 关联的 issue / PR, 最近提到的在前, 最多 6 个; 没有时为 []
  phases: Phase[];       // 阶段段落, 最旧在前, 最多 60 段; 最后一段是当前阶段; 没有时为 []
  reviews: number;       // 进入审查阶段的次数
  reworks: number;       // 被打回的次数: 审查或推送之后又开始写
  steps: Step[];         // Todo: 已完成, 当前一步 (最多一个), 待做; 没有时为 []
};
type Step = {
  title?: string;        // 待做项, 或检查点 decision 的第一行; 空时按 phase 显示
  note?: string;         // 结束它的检查点 decision, 或阶段最近的信号
  state: "done" | "current" | "pending";
  src: "ckpt" | "plan" | "phase";
  phase?: Phase["phase"];
  start?: string; end?: string;   // 待做项没有; 当前一步没有 end
  stats?: { n: Record<string, number>; top?: Record<string, { v: string; n: number; fail?: number }[]> };
  summary?: string;
};
type Phase = {
  phase: "read" | "code" | "verify" | "review" | "rework" | "ship" | "merge" | "blocked";
  start: string;         // 第一个信号
  end: string;           // 最后一个信号 (在跑的命令结束时延到结束时间)
  n: number;             // 信号数
  fail?: number;         // 这段里失败的命令
  detail?: string;       // 最近的命令, 文件或检查点 decision
  hint?: boolean;        // 由检查点的阶段名决定
};
type Link = {
  repo: string;          // owner/name
  num: number;
  kind?: "issue" | "pr"; // 以下三项 GitHub 回答前为空
  title?: string;
  state?: "open" | "closed" | "merged";
  url: string;
  at: string;            // 最后一次提到的时间
};
type Attn = {
  kind: "exec_failed" | "gate_failed" | "skip_check" | "denied" | "long_exec" | "stalled" | "copy_offline";
  at: string;            // 开始的时间
  text: string;          // 命令, 失败的检查, 被拒的规则, 或卡住的计划步骤
};
```

`attention` 的来源: `exec_failed` 最近一次结束的命令失败, 之后有命令成功就消失; `gate_failed` 提交检查未过, `skip_check` 用了 `--skip-check`, 之后检查通过的提交让两者消失; `denied` pstack 强制拒绝了请求, 之后有写入或提交成功就消失; `long_exec` 有命令跑了超过 5 分钟; `stalled` 计划没做完, 没有在跑的命令, 超过 10 分钟没操作; `copy_offline` 这个会话的 `hxoa sync --watch` 超过 30 秒没心跳且还有没推回的改动, 下一次心跳就消失。

`links` 的来源: 命令里的 GitHub issue / PR 链接, `gh issue|pr <动作> N` (带 `-R` 时用它, 否则按命令的目录找 origin), `git switch -c feat/N-...` 这类分支名, `Closes #N`, `issue #N` / `PR #N`; `gh` 命令输出里的链接 (如 `gh pr create` 打印的地址); 检查点文字里单独的 `#N` (按最近工作的仓库)。标题和状态由 hxoad 用本机 `gh api repos/<repo>/issues/<N>` 异步补上, 进行中的 2 分钟后刷新, 已结束的 30 分钟; GitHub 回答不存在的 (猜错了仓库) 不显示。

`recent` 的 `op` 为 `connect`, `read`, `ls`, `grep`, `tar`, `write` (`act` 为 write / patch / rm / mv / mkdir), `exec` (`--bg` 时 `act` 为 `bg`), `ckpt` (`act` 为阶段), `merge`, `bye`; 回放出来的还有 `commit`。排序: 按 `started` 正序 (先出现的在前), 状态变化和新操作都不改变顺序。

## 面板 API (只在 127.0.0.1:7071)

`GET /api/state`, `GET /api/ops`, `POST/PATCH/DELETE /api/workspaces[/{id}]`,
`POST /api/workspaces/{id}/tokens` (`{label, pstack, paths, ro}`), `PATCH /api/tokens/{id}` (`{pstack, paths, ro}`, 只改给出的字段; `paths: []` 恢复整个工作区),
`GET /api/tokens/{id}/prompt`,
`DELETE /api/tokens/{id}`, `POST /api/tokens/{id}/merge`, `GET /api/browse?path=`,
`POST /api/mkdir` (`{parent, name}`, 选目录时新建文件夹)。

工作区: `POST /api/workspaces` 收 `{name, path, workers, exec, home_lib}`, `home_lib: true` 登记为 home 库;
`PATCH /api/workspaces/{id}` 收 `{name, workers, exec, attach, copy_hint, home, home_lib, path}` (都可省)。`attach: false` 存成 `no_attach`, `copy_hint: false` 存成 `no_copy_hint` (见「容器副本」的连接提示), 给 `true` 恢复默认。`path` 把工作区指到另一个已存在的目录 (仓库搬家), 规则同新建, 不能和别的工作区重复; 不用重启, 下一次请求起生效, 开了 workers 的会 `git worktree repair` 它的工作树。`home` 只能是 `home_lib` 的工作区
(`""` 取消关联); home 库不能有 `home`; 还被关联着的 home 库不能 `home_lib: false`。2.10.0 之前的状态里
被关联为 home 的工作区在启动时自动标成 `home_lib`。

更新 (只在本机面板, 不在 `/v1/admin/*` 里):

| 方法 路径 | 说明 |
|---|---|
| GET `/api/update?fetch=1` | `{update}`: `current`, `mode` (`release` / `source`), `build` (提交, 是否脏), `available`, `latest`; 源码模式带 `source` (`dir`, `from` = env/setting/build/exe, `branch`, `upstream`, `ahead`, `behind`, `commits`, `dirty`, `ready`, `reason`), 发布模式带 `candidates` (工作区里的 hxoa 仓库); `job` 是当前或上一次任务。`fetch=1` 先 git fetch (每个目录最多 20 秒一次) |
| POST `/api/update` | 开始更新并重启 → `{job}`; 源码模式 pull + `npm ci` (依赖变了) + `npm run build` + `go build`, 发布模式下载; 都先放到 `<数据目录>/bin/hxoad` 并 `-version` 校验。已有任务在跑时 409 |
| POST `/api/restart` | 只重启 (原地 exec 当前程序) → `{job}` |
| GET `/api/update/job` | `{job: {id, kind, state, step, log, error, from, to}, server}`; `state` 为 running / restarting / done / failed。任务存在 `<数据目录>/update-job.json`, 重启后的新进程把 restarting 记为 done |
| POST `/api/update/source` | `{dir}` 设置源码目录 (必须是 hxoa 的 git 仓库根目录), `""` 清除 → `{update}` |

在线 = 3 分钟内有请求且没有登出。删除令牌立即生效。

## 远程管理 (`/v1/admin/*`, 走公网 agent 地址; 2.4.0 的 `/admin/v1/*` 仍可用)

默认关闭: 只有在本机面板 "远程管理" 里建了管理令牌才可用。管理令牌形如 `hxadm_...`,
只存 sha256, 创建时显示一次; 带 `Authorization: Bearer <管理令牌>`。

- `GET /v1/admin/hello` → `{server, admin, public_url}`
- 其余路径等于面板 API 去掉 `/api/` 前缀, 只开放这些:
  `GET state`, `GET ops`, `GET activity`, `GET observe` (只读, 同面板的观测会话), `GET tunnel`, `GET browse?path=`, `POST mkdir`,
  `POST workspaces`, `PATCH/DELETE workspaces/{id}`, `POST workspaces/{id}/tokens`,
  `GET tokens/{id}/prompt`, `PATCH tokens/{id}`, `DELETE tokens/{id}`, `POST tokens/{id}/merge`, `GET/PUT push`, `GET/PUT watch`, `DELETE watch/{id}`, `GET/PUT/DELETE pstore/{ns}`, `POST pstore/{ns}/get`, `POST mailhold`, `POST mailhold/done`,
  `GET sync`, `POST sync/{名}/push`, `GET sync/{名}/pull`, `POST sync/offers`, `POST placeholders/{名}`, `POST workspaces/{id}/mirror` (见下面「工作区同步」)。
- `GET state` 里的连接令牌不带 `secret` (本机面板照旧带)。新建令牌 (`POST workspaces/{id}/tokens`) 的回复仍含一次 `token.secret` 与带登录命令的 `prompt`, 交给接入的 Agent 后不必保存。
- 不开放: 管理令牌本身, 隧道设置, 面板账号, 更新与重启 (403)。
- 令牌错误按 IP 计数, 连续 5 次起锁定 (每多一次加 1 分钟, 429)。写操作和失败都记进操作记录, 身份为 `管理:<名字>`。

面板接口: `GET/POST /api/admin-tokens` (`{label}` → `{secret, base}`), `DELETE /api/admin-tokens/{id}`。

## 推送 (`push`)

hxoad 可以把状态推给一个接收方 (如 HX-AIOA), 省掉轮询。配置: 面板或远程管理 `PUT push`
`{url, secret, every, keepalive, batch}` (`url` 为 `""` 关闭; `secret` 至少 16 个字符, 同一地址再 PUT 时可省略以沿用; `every` 心跳秒数, 默认 60, 10 到 3600; `keepalive` 内容没变的心跳多久保活一次, 0 为每拍都推; `batch` 合批秒数, 0 到 10, 0 不合批)。
`GET push` → `{push: {url, every, keepalive, has_secret, last_at, last_ok, last_error, sent, dropped, posts}}` (`sent` 推出的条数, `posts` 用了几个请求, 一批算一个), 从不返回 secret。保存后立刻推一次心跳。

每条推送是 `POST <url>`, `Content-Type: application/json`, 头:
`X-Hxoa-Event: heartbeat | token | batch`, `X-Hxoa-Signature: sha256=<hex(HMAC-SHA256(secret, 原始 body))>`。
尽力而为: 有界队列 (256), 满了丢弃并计入 `dropped`; 连不上或 5xx 隔 2 秒重发一次 (接收方按心跳 `at` 与令牌事件去重, 重发不会生效两次), 4xx 不重发 (429 是接收方有意缓一拍), 再失败的心跳下一拍重推全量; 不会拖慢任何请求。
2xx 以外的回复记为失败。推送里没有任何令牌密钥。

合批 (`batch` > 0, HX-AIOA #1994): 发送协程拿到一条令牌事件后最多等 `batch` 秒, 把这期间排进队列的推送合成一个请求; 心跳不等, 一到就连同已排队的一起发 (同一拍的令牌事件排在心跳前面)。只有一条时照旧发单条。合批体按队列顺序, 最多 64 条, 整个体签名:

```json
{"type":"batch","at":"...","server":"hxoad/2.31.33","public_url":"https://hx.example","msgs":[{"type":"token",...},{"type":"heartbeat",...}]}
```

接收方回 400 或 404 (不认合批) 时, 这批照原样逐条重发, 之后不再合批, 直到下一次 `PUT push`。合批开着时心跳带 `"batch": <秒>`, 保活开着时带 `"keepalive": <秒>`, 接收方据此知道登记已生效。

心跳:

```json
{"type":"heartbeat","at":"2026-12-12T10:00:00+08:00","server":"hxoad/2.14.5","public_url":"https://hx.example",
 "reach":{"last":{"at":"...","via":"tunnel","ok":true,"ms":120},"down_since":null,"url":"https://hx.example"},
 "workspaces":[{"id":"a1b2c3d4","name":"proj","home_lib":false,"tokens":3,"online":1,"online_tokens":["9f8e7d6c"]}],
 "activity":{"agents":2,"working":1,"idle":1,"quiet":0,
   "lanes":[{"tok":"9f8e7d6c","label":"hark","agent":"p9","ws":"proj","state":"working","last":"...","step":"2/5","ckpt":"verify: go test"}]}}
```

令牌事件 (`token` 与面板的令牌字段相同, 空字段省略, 没有 `secret`; `event`: `created` 新建, `deleted` 删除, `connected` 从离线变在线 (hello 或心跳时发现), `bye` 客户端登出, `offline` 超过 3 分钟没有请求):

```json
{"type":"token","at":"...","server":"hxoad/2.14.5","public_url":"https://hx.example","event":"connected",
 "token":{"id":"9f8e7d6c","workspace":"a1b2c3d4","label":"hark","created":"...","last_seen":"...","last_ip":"203.0.113.9","ops":12,
          "paths":["docs"],"ro":true},
 "workspace":{"id":"a1b2c3d4","name":"proj"}}
```


## 盯梢 (`watch`)

接收方 (如 HX-AIOA) 把一段 BotArk 会话交给 hxoad 盯, 自己不再轮询; hxoad 只在有变化时调接收方的签名回调。面板或远程管理:

- `PUT watch` `{id, url, token, every_s, quiet_s, until, hook: {url, id, secret}, body}`: `id` 1 到 200 字符, 同 id 再 PUT 覆盖 (状态重来);
  `url` 绝对 http(s), 带 `Authorization: Bearer <token>` GET; `every_s` 轮询秒数, 缺省 10, 夹在 5 到 60; `quiet_s` 缺省 120, 0 关;
  `until` unix 毫秒, 要在将来, 超过 6 小时按 6 小时算; `hook.url` 绝对 http(s), `hook.secret` 至少 16 个字符; `body` JSON 对象, 缺省 `{}`。
  → `{ok, watch: {id, until}}`; 参数不对 400; 没有这条路由的旧 hxoad 404。
- `GET watch` → `{ok, watches: [{id, until, last_poll, fails}]}`, 不含 token, secret, url。
- `DELETE watch/{id}` → `{ok}`, 没有也 200。

轮询: 回复取 `.messages` (顶层是数组也认)。指纹是每条消息按序的 `id`, `role`, `jobStatus`, `error` 是否非空, `toolCalls[*]` 的 `name` 与 `status`, `len(media)+len(artifacts)` 的 sha256; 正文不算。
第一次取到只记指纹; 之后指纹变了立刻回调; 距上次变化 (或第一次取到) 满 `quiet_s` 且这段安静没补过, 回调一次。
连续 5 次取不到 (连不上, 非 2xx, 不是带消息数组的 JSON) 回调一次, 请求体多 `"watch":"lost"`, 然后删掉。`until` 到了删掉。

回调与 BotArk 网关回调同一签名: `POST hook.url`, 请求体 raw = `body` 合并 `{"id":"<随机>","createdAt":<unix 秒>,"via":"hxoad","messages":[...]}`, 头
`X-Webhook-Id: <hook.id>`, `X-Webhook-Timestamp: <unix 秒>`, `X-Webhook-Delivery: <随机 uuid>`,
`X-Webhook-Signature: sha256=<hex(HMAC-SHA256(hook.secret, ts + "." + raw))>`。
`messages` 是触发这次回调的那次轮询取到的消息数组原文 (`url` 回的数组, 或它的 `messages` 字段), 接收方直接用, 不必再取一次会话 (HX-AIOA #1427); 超过 1MiB 或 `"watch":"lost"` 时不带, 接收方自己取。签名照旧覆盖整个 raw。
回复 2xx 且 JSON 里 `"watching": false` 就删掉这条; 非 2xx 或连不上, 下一次轮询再发。
状态 (含 token 与 secret) 存数据目录的 `watches.json` (0600, 有变化才写), 启动时读回续盯; 日志里没有 token, secret 与 url。


## 插件状态 (`pstore`)

接收方 (如 HX-AIOA 的云 Agent 插件) 把派生状态 (发送, 送达等行) 存在 hxoad, 不放自己的数据库 (HX-AIOA #1439)。面板 `/api/pstore/{ns}` 或远程管理 `/v1/admin/pstore/{ns}`, 两边接口相同, 认证同 `watch`。

- `{ns}` 要匹配 `^[a-z0-9][a-z0-9._-]{0,63}$`, 否则 400; HX-AIOA 用 `cloud-agent.runs`。记录 `{key, at, rev, value}`: `key` 1 到 512 字节, `at` unix 毫秒 (写时可不带或给 0, 取现在; 负数 400), `rev` 见下, `value` 任意 JSON, 原文不超过 64KiB。
- 键可用 `\u001f` (␟) 分段, 如 `群␟账号␟条目`, 供 `seg` 模式用。
- `PUT pstore/{ns}` `{records: [记录, ...], ttl_s}`: 1 到 500 条, 请求体不超过 4MiB; 同 `key` 覆盖; `ttl_s` 为 0 或 3600 到 7776000, 按命名空间存, 缺省沿用当前值 (新命名空间 604800)。→ `{ok, n, revs}`, `revs` 与 `records` 同序; 参数不对 400 `{error}`。
- `GET pstore/{ns}?key=K` → `{record}`; 没有或已过期 404 `{"error":"not found"}`。
- `GET pstore/{ns}?since=<ms>&prefix=<p>&limit=<n>` (都可省): `at >= since` 且 `key` 以 `prefix` 开头, 按 `at` 新到旧 (同 `at` 按 `key` 升序), 最多 `limit` 条 (缺省 200, 超过 1000 按 1000)。→ `{records}`, 没有就是 `[]` (未知命名空间也是)。
- `GET pstore/{ns}?order=rev&since=<rev>&seg=<模式>&prefix=<p>&limit=<n>`: 只回 `rev > since` 的 (`since` 缺省 0), 按 `rev` 升序 (同 `rev` 按 `key`), `limit` 同上。→ `{records: [{key, at, rev, value}], more}`, `more` 为真表示还有没回的, 下一页用本页最后一条的 `rev` 作 `since`。`order` 只认 `rev`, 其它值 400。
- `POST pstore/{ns}/get` `{keys: [...]}` (1 到 500 个) → `{records}`, 按请求顺序, 没有或已过期的键不回, 重复的键只回一次。
- `DELETE pstore/{ns}?key=K` 或 `?seg=<模式>` 或 `?prefix=<p>`: 至少一个非空, 否则 400; 都给时依次按 `key`, `seg`, `prefix`。→ `{ok, n}` 删掉的条数。

`seg` 模式: 模式与键都按 `\u001f` 分段逐段比; 模式某段为空表示通配; 模式段数少于键时只比前几段 (前缀), 多于键时不匹配。如 `群1` 匹配 `群1␟*␟*`, `␟账号1` 匹配任意群下 `账号1` 的键。`GET` 里不带 `seg` 或为空就是全部。

永久命名空间 (#1441): `PUT` 带 `ttl_s: 0` 把命名空间记为永久 (持久化)。永久命名空间不按 `ttl` 过期, 也不因条数或字节上限丢任何一条; 写入后会超上限时这次 `PUT` 整批拒绝 507 `{error}`, 一条都不写 (也不发 `rev`)。之后不带 `ttl_s` 或带 `ttl_s: 0` 的 `PUT` 照常; 带非 0 `ttl_s` 回 409 `{error}`, 不写。永久不能取消。

`rev` (#1441): 每个命名空间里只增的 int64。`PUT` 里不带 `rev` (或为 0) 的记录按批内顺序由 hxoad 发 `max(现在毫秒, 上一个 + 1)`; 带 `rev` 的 (迁移用) 原样落, 并把 "上一个" 推到 `max(上一个, rev)`; 负数 400。覆盖同 `key` 时换成新 `rev`。"上一个" 存进文件, 重启与删记录后不回退。#1441 之前存的记录在读入时按 `at` 升序补发 `rev`。迁移时请给不重复的 `rev`, 同 `rev` 跨页可能漏。

存在数据目录 `pstore/<ns>.json` (0600, 临时文件加改名; 文件含 `ttl_s`, `perm`, `last_rev`, `records`), 有变化后最多每 2 秒写一次, 退出与热升级前落盘; 第一次用到才读。非永久命名空间 `at < 现在 - ttl` 的记录在读入, 读取, 保存时丢掉。每个命名空间最多 20000 条, value 合计 32MiB, 非永久的超了先丢 `at` 最旧的, 永久的见上 (507)。
远程写入频繁, 不记进操作记录; 日志里没有 key 与 value。

## 收信合批 (`mailhold`)

HX-AIOA 的 Worker 收到一封信先挂到这里, 几秒内的信合成一批再进它的主 Durable Object, 不再每封叫醒一次 (HX-AIOA #2021)。只经远程管理 `/v1/admin/mailhold` (管理令牌), 不脱敏, 不记操作日志。hxoad 只在内存里挂着请求, 不落盘, 不存信。

- `POST mailhold` `{key, input, now, window_ms}`: `key` 1 到 128 字节 (Worker 给每封一个随机 id), `input` 是 JSON 对象 (原样转回), 请求体不超过 6MiB, `window_ms` 0 到 10000。参数不对 400 `{error}`。收下就先回 200 头和一个换行 (JSON 前的空白, 带 `X-Accel-Buffering: no`: 前面的 WAF / 反代只随正文转发响应头), 请求挂着:
  - 没有在收的批就开一批, 窗口 `window_ms` 到点封批; `now` 为真 (验证码信), 满 32 封或 8MiB 当场封批。
  - 同一时刻只放一批在路上: 上一批领头回报 (或 10 秒没回报) 才放下一批, 批按到达顺序。
  - 放批时剔掉已断开的请求, 把整批交给第一个还挂着的: 它的回复是 `{lead: "<批号>", items: [{key, input}, ...]}` (按到达顺序), 其余继续挂着。
  - 领头报 `POST mailhold/done {id, n}` (前 n 封已进): 前 n 封的请求回 `{ok: true}`, 其余回 `{fallback: true}`; 10 秒没回报全部回 `{fallback: true}`。单个请求最多挂 60 秒, 到了回 `{fallback: true}`。
- `POST mailhold/done` `{id, n}` → `{ok}`: `ok` 为假表示这个批号不在路上 (已超时或重复回报)。

## 容器副本 (`ws`)

云 Agent 在自己的容器里放一份工作区副本, 用原生工具编辑, 在容器里跑测试; hxoad 只导出, 回写, 记活动和心跳。代码在 `internal/wsync` 的 `based.go` (本机按基线回写), `copy.go` (容器副本) 和 `internal/server/copy.go`

```
 容器 (hxoa pull <目录>)                         本机 hxoad
  副本 + .hxoa/copy/state.json ── GET  /v1/ws/pull ──> 每个工作区根目录一份导出日志 (wsync 扫描, 同 SYNC.md 的范围)
  原生编辑, hxoa run 跑测试      ── POST /v1/ws/push ──> 写入闸门 → 基线不符退回冲突 → 临时文件 + rename
                                ── POST /v1/ws/run  ──> 当前 step 的命令, 退出码, 用时
  hxoa sync --watch             ── POST /v1/ws/beat ──> 30 秒没心跳且有未推改动: 标红, stderr 提示, 告警口
```

- **副本**: `hxoa pull <空目录>` 建副本, 生成副本 id (`copy-<十六进制>`), 在目录里 `git init` 让拉下来的 `.gitignore` 生效; 状态在 `<副本>/.hxoa/copy/`: 游标, 每个文件的基线哈希 (上次与本机一致时的内容), 冲突表; 每条命令先拿 `.hxoa/copy/lock` 的 flock 再重读状态, 所以 `sync --watch` 与手动 `push`/`pull` 可以同时跑; 容器重启后从游标续; 拉下的内容不经副本里的符号链接写到副本外, 这样的路径算冲突, 本机版本放 `theirs/`; 推回时副本里新建的文件按拉取的范围挑 (`.gitignore`, 构建目录), 本机发来过的路径改了或删了总会推回; 大于 4MiB 的文件不推: 本机发来过的打一行提示并算进没推上的数, 副本里新建的按本机扫描规则跳过, 只提示一次, 不算没推上
- **拉取** `GET /v1/ws/pull?origin=<副本 id>&after=<游标>` → `{ok, now, ops: [WireOp], next, more}`; 先扫一遍工作区 (同一根目录 2 秒内只扫一次, 多个副本共用; 同一个副本再拉一定重扫), 范围和排除同 SYNC.md (git 列文件, 跳过 `.git` `.hxoa` `.wt` `node_modules`, 未跟踪的构建目录和大于 4MiB 的文件); `after=0` 拿到每个路径的最新状态, 就是快照; 来源是这个副本的操作不返回; `more` 为真时用 `next` 接着拉; 限定目录的令牌只拿到目录里的, 跨目录边界的改名拆成目录里那一半 (移出去是删除, 移进来是写入), 外面的路径名不会出现
- **推回** `POST /v1/ws/push` `{origin, ops: [WireOp + base]}` → `{ok, results: [{path, status, hash, error}]}`; `base` 是副本上次同步这个路径时的哈希 (本机没有这个文件时为空, 改名时是 `from` 的); `kind` 只收 `create` `write` `delete` `rename`
  - 整批先过和 `/v1/write` 一样的闸门: 只读令牌拒绝, pstack 强制时要有 mode, 计划和进行中的 step; 限定目录时逐个操作的 `path` 和 `from` 用 `/v1/write` 同一个检查 (字面路径和解析符号链接后的落点都要在目录里), 越界的 `refused`
  - 逐个文件: 本机现在的哈希等于 `base` 才写 (写临时文件再 rename, 删除后清掉变空的上级目录), 否则 `conflict` 并给出本机现在的 `hash`, 不覆盖; 本机已经是推送后的样子 (上次的回应丢了) 也算 `ok`, 所以重试安全; 符号链接和特殊文件 `refused`
  - 写成的文件以副本 id 为来源记进导出日志, 拉取时不会回到这个副本; 实时活动记 `write`, `act: "container"`; 观测日志记 `op: "write", act: "container", via: "container"`
- **命令** `POST /v1/ws/run` `{origin, cmd, dir, code, ms, tail}`: 记成当前 step 的一条命令 (`act: "container"`, 用时, 成败, 失败时 `exec_failed`), 观测日志记 `op: "run", via: "container"`, 带 `code`, `ms` 和输出末尾 `tail` (最多 2000 字)
- **心跳** `POST /v1/ws/beat` `{origin, dir, pending}`: 由 `hxoa sync --watch` 发, `pending` 在推之前算 (副本的改动, 本机发来过的超限文件和冲突), 数变了马上发, 否则每 10 秒; 超过 30 秒没心跳且 `pending > 0` 时, 这个会话的实时活动出现 `copy_offline` (一个会话有几个副本时文字列出每个断开的, 按副本各自恢复), 这个令牌下一次请求的 `X-Hxoa-Notice` 带一条提示, 并在后台调用一次告警口 `Server.Alert` (`Alerter` 接口, 默认空, 不发; 慢的告警口不拖住检测); 再来心跳就恢复, 恢复不再告警, 之后再断开会再告警一次; 24 小时没心跳的副本从看护表删掉
- `ws/pull` 与 `ws/beat` 是轮询, 不进操作记录和实时活动
- **连接提示**: 提示词默认带 `prompts/copy.md` 这一段 (有自己的机器就 `hxoa pull` 建副本, 在那边改和测), 拼在 `base.md` 后面, `home.md` 或 `standalone.md` 前面; 工作区设了 `no_copy_hint` (面板工作区设置关掉「提示 Agent 用容器副本」, 或 `PATCH /api/workspaces/{id}` 给 `copy_hint: false`, 远程管理同一个接口) 时不拼, 给代码不能离开本机的仓库用; 只改提示词, 副本接口照常可用。`GET /api/state` (远程管理的 `/v1/admin/state`) 的每个工作区带 `no_copy_hint` (只在关掉时出现) 和 `remotes` (git 远端, 按远端认同一个工作区)

## 工作区同步 (`sync`)

两台 hxoad 之间同名工作区的双向同步, 设计和用法见 [SYNC.md](SYNC.md). 客户端用 hub 的管理令牌调 hub 的这两个接口, `{名}` 是工作区名 (URL 转义); hub 没开这个工作区的同步, 或自己设了 peer 时回 409 和 `error`

- `POST /v1/admin/sync/{名}/push` `{origin, branch, ops: [WireOp]}` → `{ok, now, result: {applied, skipped}, error, code}`; 请求体上限 32MB (别的远程接口 1MB), 不进操作记录
- `GET /v1/admin/sync/{名}/pull?after=<hub seq>&origin=<客户端 id>&branch=<分支>&max=<字节>` → `{ok, now, ops: [WireOp], next, more, error, code}`; 不含来源是 `origin` 的操作; `more` 为真时用 `next` 接着拉
- 两者的 `now` 是 hub 的 unix 纳秒, 客户端据此校正时钟; 分支和 hub 不同时 `ok: false`, `code: "branch"`
- `WireOp` = `{seq, origin, kind, path, from, hash, size, mode, ts, data, stale}`; `kind` 为 `create` / `write` / `delete` / `rename` / `mkdir`, `data` 是内容 (JSON 里 base64), `hash` 是内容 sha256 的十六进制, `ts` 是 hub 时钟的 unix 纳秒, `stale` 表示发送方文件已经又变了, 不带内容
- `POST /v1/admin/sync/offers` `{node, offers: [{name, remote, web, branch, head, git}]}` → `{ok, now, want: [名]}`: 客户端每 30 秒报一次可映射的工作区 (不含 `no_map` 的); `want` 是其中 hub 已从占位新建并拉好的, 客户端自动对它们开同步 (占位与懒同步, 见 SYNC.md)
- `GET state` 在 hub 上多 `placeholders: [{name, remote, branch, head, git, from, seen}]`; 每个工作区可带 `no_map` (关了「映射到远端」) 和 `mirror: {name, remote, branch, head, git, from, state, error, at, used}`, `state` 为 `placeholder` / `fetching` / `ready` / `error`; `PATCH workspaces/{id}` 收 `map: false` 设 `no_map`
- `POST placeholders/{名}` `{path?, exec?}` → `{ok, workspace}`: 照占位新建空目录工作区, 不克隆; `POST workspaces/{id}/mirror` → `{ok, workspace}`: 现在就开始按需拉取 (最多等 2 秒再回当前状态); 占位工作区拉好之前, 连接令牌的请求最多等 25 秒, 还没好回 503 `code: "busy"`
- `GET /api/sync` (本机面板) 与 `GET /v1/admin/sync` → `{sync: {at, node, role, peer, interval, max_bytes, exclude, want, offer_error, placeholders, workspaces: [{name, path, branch, last_sync, error, files, seq, pending, pushed, pulled, offset_ms, last_scan}]}}`, 不含令牌

## 脱敏 (`mask`)

工作区里的明文密钥不发给远端 AI: 机主给每个密钥配一个别名, hxoad 发出去的一律 明文 → 别名, 收进来的一律 别名 → 明文; 本机文件始终是明文; 规则是全局的, 对这个 hxoad 服务的所有工作区 (项目工作区, `-H` 进的 home 库, worker 工作树) 生效, 所有连接共用一套; 代码在 `internal/server/mask*.go`

- **规则**: `{secret, alias, icase}` 成对, 存在 `state.json` 的 `mask` (一个有序列表, 不在 Workspace 里, 所以 `GET /api/state` 等列表不会带出); 旧版本按工作区存的 `masks` 启动时按工作区创建顺序并进 `mask` (完全相同的去重, 同一明文以先出现的别名为准), 合并后整组校验, 再以新格式保存; 别名一般由机主手填 (如 `AAA` → `GGG`), 可含引号, 反斜杠和非 ASCII; 不填时生成同字节数, 形状同明文的随机别名: 令牌前缀 (`hk_live_` `sk-proj-` `ghp_` `AKIA` 之类, 后面至少 16 字节且有数字时) 和字母数字以外的 ASCII 字节 (分隔符, 标点) 原样保留, 其余字母数字逐位换成同类 (小写, 大写, 数字; 其余部分全是十六进制时字母只在 a-f / A-F 里取), 非 ASCII 字节换成字母或数字; 前缀会与明文结尾重叠时不保留前缀, 形状给不出可用别名 (几乎全是标点) 时退回随机 `[A-Za-z0-9]`; 已存的别名不重新生成; 只要求不与其它规则的明文或别名冲突 (抽几个候选, 同一次限时扫描里优先选工作区里没出现的, 都出现过也照样用, 不会失败)
- **忽略大小写** (`icase: true`, 默认 `false` 即逐字节精确匹配): 明文和别名都按 ASCII 忽略大小写匹配 (只折叠 `A-Z`/`a-z`, 其余字节含非 ASCII 都逐字节比较); 替换时逐字节搬大小写: 匹配到的文字第 i 字节是字母, 输出就取别名 (或明文) 第 i 字节并改成同样的大小写, 非字母位原样; 如 `Acme` → `Zorb`: `ACME` → `ZORB`, `acme` → `zorb`, `aCmE` → `zOrB`, 反向对称, 是精确的双射; 自动生成的别名在明文是字母的位置抽字母, 其余抽数字
- **校验** (整组拒绝, 报错只写规则序号, 不写明文): 明文至少 3 字节; 明文与别名都是 UTF-8, 不含换行和 NUL; 别名字节数等于明文且不同; `icase` 规则另要求每个字节位置明文与别名同为 ASCII 字母或同不是 (否则大小写回不去), 别名忽略大小写后也不能等于明文; 任一明文或别名不能包含另一条规则的明文或别名, 也不能与之首尾重叠 (同一个别名自身首尾重叠可以, 如 `GGG`), 两条规则里有一条是 `icase` 就按折叠后比较; 启动时存着的规则不再合法就所有工作区拒绝所有请求, 不放行明文
- **别名与工作区共存** (#85): 别名可以是工作区里本来就有的词 (称为"自然出现"), 不再因此拒绝; 校验和保存只做一次限时扫描 (所有工作区及其 `.hxoa/workers/*` worker 工作树的路径名和文本文件, 跳过 `.git` `.hxoa` `node_modules` `.wt` `.hxoa-wt`, 二进制和大于 1MiB 的文件; `icase` 规则任何大小写都算; 最多 0.8 秒, 所有规则一趟扫完, 列满 5 处或所有别名都见到就停), 回复里 `found` 列出最多 5 处 `{rule, workspace, path, line}` (`line` 为 0 表示路径名; 路径按规则映射过, 不含明文), 没扫完时 `found_partial: true`
  - 每条规则记一个"自然出现"标记: 扫描见到就是; 限时扫描没扫完的规则先当作自然出现, 后台无限时扫完再改正; 启动时也先全当自然出现, 后台扫描后改正; 写入落盘的内容里出现别名原文时立即置为自然出现 (不会因为删掉而自动取消, 下次保存规则或重启时重新扫描)
- **映射位置**: 所有 agent 端点经过同一个包装
  - 收: 查询串 (数字和 id 类除外) 与 JSON 请求体解码后逐个字符串 (含键名) 处理, 再编码交给端点, 所以转义形式的别名 (`G\"G`) 也能处理, 数字不会被碰到; 按字段分三类:
    - 文件内容 (write 的 `content`, patch 的 `lines` `old` `new`, ws/push 的 `data`): 原样交给端点, 在文件锁内按下面的三方还原处理
    - 路径 (任意层级的 `path` `from` `to` `dir`, 含 gh attach 的 `files[].path` 和查询串的 `path`): 按磁盘逐段解析: 这一段照写的样子存在就用它; 否则把别名换回明文后存在就用明文; 都不存在 (新名字) 就保持字面, 后面各段也保持字面; 两者都存在时字面优先
    - 其它自由文字 (exec 的 `cmd` `stdin`, grep 的 `pattern` `glob`, ckpt 等): 规则不是自然出现时照旧 别名 → 明文; 是自然出现时这个别名保持字面 (命令看到的就是别名原文), 不给 AI 任何通知
    - 每个字符串都要证明回程无损: 映射结果再 `Out` 必须等于发来的原文, 别名的几处出现互不重叠, 还原后不含 (该还原的) 别名; 否则 403 `denied`, 文件不动 (AI 发来明文本身也会被这条挡下); 报错措辞见下面「拒绝不留痕」
  - 发: JSON 回复解码后逐个字符串和键名 明文 → 别名 (read, grep, ls, exec / job 输出, hello, merge, 错误信息, 通知头 `X-Hxoa-Notice` 都在内); 回复解不开且含明文 (原样或 JSON 转义) 时换成 500 错误; 长输出中间省略处被截断的半个明文也换成别名的对应部分
  - 不映射的字段: `version` `range_version` `current_version` `if_match` `range_match`, `hash` `base` `data` (容器副本和 gh attach 在端点里单独处理)
  - 版本: 脱敏连接看到和发来的 `version` `range_version` `current_version` (read 整读与按行读, write, patch, rm, mv 及冲突错误) 都按**别名形式的内容**算 (`Hash(Out(文件))`, 按行的是映射后各行的 `RangeHash`); `if_match` / `range_match` 在文件锁内与当前文件映射后的哈希比较, 和写入, 写保护用的是同一次读取; 映射在写保护下是双射, 所以乐观并发照样精确; `new` `*` 不变; 没有规则的连接仍按明文算, 回复逐字节不变; 明文内容的哈希不会发给脱敏连接
  - 别名与明文等长, 所以字节偏移和行号有无脱敏都一样
  - tar: 路径名和文本文件内容映射; 含明文的二进制文件 (前 8000 字节有 NUL 或不是 UTF-8) 不打包, 下一次请求的通知里只说「tar 没有打包 <路径>: 已跳过」, 原因只进本机操作记录
  - 容器副本: `ws/pull` 的 `data` 映射后 `hash` 按映射后的内容重算, 含明文的二进制不发, 通知只说「容器副本没有拉取 <路径>: 已跳过」, 原因只进本机操作记录; `ws/push` 的 `data` 对已有文件 (`base` 对得上) 按三方还原 (R 为本机当前文件), 新文件保持字面, `hash` 按明文重算, `base` 与本机文件映射后的哈希相等才换成本机明文哈希, 回复里的 `hash` 换回副本视角
  - gh attach: 发到外部 (GitHub) 的东西保持别名形式: 正文, 文件名等文字都不还原, `files[].path` 和 `profile` (本机路径) 还原; `repo` 按规则还原成真实 owner/name 再交给上传 (AI 只知道别名, 不还原就 404), 回复里的链接和 markdown 再映射回别名形式; 文字里有明文本身就拒绝; 按路径读的工作区文件以别名形式上传, 含明文的二进制拒绝; 内联 `data` 原样, 含明文则拒绝
  - 拒绝不留痕: 所有连接 (不只严格模式) 收到的脱敏拒绝都不提脱敏, 规则, 别名, 明文, 也不带规则序号: 写类操作 403 `denied` 「写入被拒绝」, exec 403 `denied` 「命令被拒绝: 权限不足」, gh attach 403 `denied` 「上传被拒绝: 权限不足」, 其余 (含规则无效时的全拒) 403 `denied` 「权限不足, 已拒绝」, 回复无法脱敏 500 「服务端内部错误」; 严格模式的连接沿用下面严格模式那几句; 真实原因 (规则序号和为什么) 只写进本机面板的操作记录
  - 远程管理 `/v1/admin/*` 与推送 (`push`) 的回复用全局规则只做 明文 → 别名 (规则校验不过时也照样遮); `sync/` 例外, 那是机主两台 hxoad 之间的真实内容
- **三方还原** (write 的 `if_match` 版本或 `*`, patch, ws/push 改已有文件; 在文件锁内): R 是本机真实内容, A = `Out(R)` 是 AI 看到的 (与 R 等长, 偏移一一对应), N 是 AI 发回的; 对 A 和 N 先按行做 Myers 差分, 改动的行块内再按"记号"做 Myers 差分 (一处明文或别名的完整出现算一个记号, 绝不拆开, 其余每字节一个记号); A 与 N 相同的记号取 R 在该位置的字节 (所以原有明文和原有的自然别名都逐字节回来), AI 新增或改动的记号按 N 字面落盘 (别名不会变成明文); `icase` 规则同一处出现只改了大小写时取 R 的文字套上 N 的大小写; 差分超过上限 (2000 步或总工作量上限) 时, 行数不变就逐行配对, 否则整块按字面; 结果必须满足 `Out(结果) == N`, 否则拒绝 (AI 发来明文本身, 或改动拼出了新的明文); 一处明文的别名被改了一部分, 这处按字面落盘, 明文少了一处, 由下面的次数检查拒绝
  - patch: `lines` 编辑在 A 的行号上定位, R 中编辑范围外的行不动, 范围内按上面还原; `replace` 在 A 里找 `old`, 映射到 R 的同一位置, 再对这一段做还原, 所以 `old` 里包含明文位置的别名也能用; 最后同样要求 `Out(结果)` 等于在 A 上应用这些编辑的结果
  - 新文件 (write `new`, 或不存在的文件): 内容保持字面, 别名就是别名; 含明文本身则拒绝
- **写保护** (write, patch, rm, ws/push; 在文件锁内, 落盘前):
  - 文件里本来就有别名原文, 或写后内容里有别名原文, 都不再拒绝 (由三方还原保证不会被误还原)
  - 任一明文在新内容里的次数少于现有文件: 拒绝 (`icase` 规则把各种大小写合起来数, 所以改大小写可以, 少一处不行); 含明文的文件不能 rm; mv 本来就不覆盖已有文件
  - 拒绝时 403 `denied`, 文件逐字节不变, 操作记录里记一条失败; 要改这一处请机主在本机编辑, 或在面板删掉这条规则
  - 放行且改动了含明文的文件时, 先把原文件存到 `<数据目录>/mask-backup/<工作区 id>/<UTC 时间>-<路径, / 换成 __>`, 每个工作区留最新 50 份; 备份失败就拒绝写
- **面板 API** (只在本机面板, 远程管理和 agent 都碰不到; 回复里明文只显示为首尾字符加字节数, 不足 8 个字符只显示字节数):
  `GET /api/mask` → `{rules: [{n, secret, alias, bytes, icase}], error}`;
  `PUT /api/mask` `{rules: [{secret, alias, icase}]}` 整组替换, `[]` 关闭;
  `POST /api/mask/rules` `{secret, alias, icase}` 追加一条; `DELETE /api/mask/rules/{n}` 删第 n 条;
  `POST /api/mask/check` `{rules, append}` 只校验不保存 → `{valid, error, rules, found, found_partial}`; 写操作成功时也带 `found` `found_partial`; 都对全局规则生效, 别名按所有工作区限时扫描 (只提示, 不拒绝)
- **限制**:
  - 只认明文原样 (`icase` 规则另认 ASCII 大小写变体); base64, URL 编码, 非 ASCII 字母的大小写, 拆开的明文都不认
  - 别名自然出现时 AI 看到的两处是同一个词, 分不出哪处是明文; 回写按位置处理, 不受影响; 但自由文字 (exec, grep) 里这个别名只能按字面用, 要操作明文所在的文件请用路径字段 (按磁盘解析) 或 read/write
  - exec 的命令和 stdin 先还原 (自然出现的别名除外) 再在本机执行, 能读写真实文件; 破坏性的命令 (`rm`, `sed -i`, `git checkout`) 仍能删掉明文, hxoad 不拦; 输出照常脱敏
  - 命令里还原出的明文会进入本机的操作记录和观测日志 (只在本机; 经远程管理读取时再脱敏)
  - 截断不露半截明文 (#131): grep 每行先脱敏再截到 300 字节 (`[... omitted end of long line]`); 事后才脱敏的截断点按标记遮盖: exec 头尾截断的 `…[输出过长, 中间已省略]…` 前后各 2 字节起, 预览, 操作记录和报错末尾的 `…` 之前 4 字节起, 运行中 job 输出的末尾 2 字节起, 只要与某条明文的开头 (或结尾) 相同就换成别名对应的部分; 更短的片段不处理
  - AI 发往外部的东西 (gh attach) 保持别名形式; 但 exec 的命令仍会还原, 因为它在本机执行: AI 用别名写的 `git commit -m` 或 `gh issue create` 会带着真实明文离开本机, 这是已知限制
  - 命令输出里的内容哈希 (`git` 的提交和 blob 哈希, `sha256sum` 等) 按明文算, hxoad 不改; 很短或很好猜的明文可以拿它离线穷举, 只给高熵的密钥配规则
  - 规则很短时, 协议里的普通文字 (分支名, 计划文字) 碰巧含别名也会被还原
- **严格模式** (#88; 代码在 `internal/server/strict*.go`): 给不放心的连接用, 让远端 AI 既看不出脱敏存在, 也绕不过去
  - 开关: 工作区的 `strict` (面板工作区设置「严格模式」, 或本机面板 `PATCH /api/workspaces/{id}` 给 `strict`; 远程管理改它回 403), 加一个临时全局开关 (`state.json` 的 `strict_until`, 重启后仍在, 到点自动失效); 生效 = 工作区 `strict` 或全局开关未到期; `-H` 进 home 库的连接跟着登录的工作区走; 不是严格模式的连接没有 exec 白名单和沙箱, 自由文字照常还原 (拒绝的措辞见上面「拒绝不留痕」)
  - 不留痕: 脱敏自己产生的拒绝 (写保护的次数检查, 三方还原失败, 路径或自由文字里有明文, 别名重叠, gh attach 的文字或文件含明文, 规则无效时的全拒, 回复无法脱敏) 都换成 hxoad 本来就有的普通报错: 写类操作 (write, patch, rm, mv, mkdir, ws/push 的单个结果) 403 `denied` 「写入被拒绝」, exec 403 `denied` 「这个工作区没有开启命令执行」, gh attach 403 `denied` 「机主在面板里关掉了这个工作区的 gh attach」, 其余 400 `bad_request` 「请求格式不对」, 回复无法脱敏 500 「服务端内部错误」; 脱敏自己的通知 (自然出现的别名按字面处理, tar 或容器副本跳过含明文的二进制) 整条不发; 文件和映射照常; 本机面板的操作记录仍写真实原因
  - exec 白名单: 每个管道 / 序列段只能是 `git`, `gh` 或 `cd` `echo` `printf` `true` `test` `pwd`; 命令只做分词: 拒绝 `$` (变量, `$( )`), 反引号, `( )` (子 shell, 进程替换), `!`, `#`, 行首 `~`, 后台 `&`, heredoc / here-string, 变量赋值前缀, `eval` `exec` `source` `env` `sh -c` 等一切别的命令, 除 hxoad 自己找到的 git / gh 以外的绝对路径; 重定向只认 fd 复制 (`2>&1`), `/dev/null` 和不出工作区, 不进 `.git` 的相对路径; 参数里 (含 `--x=` `@` `:` 之后和粘在短选项上的值) 有绝对路径, `~`, `..`, `.git`, `file:`, `ext::` 一律拒绝
    - git 只放行常用子命令 (status log show diff branch checkout switch restore add rm mv commit reset revert cherry-pick merge rebase pull push fetch stash tag rev-parse rev-list ls-files ls-tree cat-file blame grep reflog remote(只读) worktree list config(只读) clone init apply 等); 拒绝 `-c` (只留 `user.name` `user.email` `core.quotepath`), `--git-dir` `--work-tree` `--exec-path` `-p`, 以及读写任意文件, 跑程序或改编码的选项 (`--no-index` `--output` `-F/--file` `--template` `--exec/-x` `-i` `--ext-diff` `--textconv` `--binary` `--encoding` `--word-diff` `--color*` `--upload-pack` `-O` `-f` 等), `git config` 的写, `clean -x`; archive bundle format-patch submodule filter-branch bisect difftool hash-object 等不在名单里
    - gh 拒绝 gist extension alias auth secret variable ssh-key gpg-key codespace config browse, `release create/upload/edit`, `--input` `--body-file` `--notes-file` `--template`, api 的 `-F/--field` 带 `@` 和 `--hostname`, 其它子命令的 `-F`; `gh api` 的端点 (第一个不是选项也不是选项值的词) 可以写成从 API 根开始的路径 (`/user`), 以 `/` 开头, 不以 `//` 开头且没有 `..` 时不算绝对路径
    - 不在名单里的命令回 exec 关闭的那句, 看起来就是配置
  - 沙箱: 放行的命令也在 bwrap 里跑: `bwrap --die-with-parent --new-session --unshare-pid --unshare-ipc --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --tmpfs <数据目录> --tmpfs <其它登记过的工作区> --tmpfs ~/.hxoa --bind <工作区根> --bind <在根外的 git common dir> --chdir <目录> -- bash --noprofile --norc -c <命令>`; 网络保留 (git, gh 要用), `$HOME` 只读可见 (git, gh 的配置), `/tmp` 下的 ssh-agent 套接字单独挂回; 环境去掉 `BASH_ENV` `GIT_DIR` `LD_PRELOAD` 等, `PATH` 固定为 git, gh 所在目录加 `/usr/local/bin:/usr/bin:/bin`, 编辑器, 浏览器, 分页器都关掉, 经 `GIT_CONFIG_COUNT` 设 `color.ui=never` `core.pager=cat` `protocol.ext.allow=never` `protocol.file.allow=never`; 仓库自己的 hook 照常运行
  - 面板与 agent 接口: 两个监听 accept 时, 若有正在跑的严格 job 且对端是回环地址, 就在 `/proc/net/tcp{,6}` 里按地址对找到客户端套接字的 inode, 再在严格 job (bwrap 进程) 的子孙进程 (按 `/proc/*/stat` 的 ppid) 的 fd 里找它; 找到 (或某个子孙的 fd 读不了) 就以 RST 关掉连接, 不读也不回一个字节, 对端看来接近端口没开; 没有严格 job 时不做任何检查; 新的 pid 命名空间让孤儿进程留在 bwrap 子树里, 所以不用 `PR_SET_CHILD_SUBREAPER`; 热升级时严格 job 的标记随 job 交接
  - exec 命令, 提交信息, issue 正文等自由文本在严格模式下不还原, 别名原样执行, 不会把明文带出本机; 所以 exec 里按别名搜 (`git grep <别名>`, `git log -S<别名>`) 找不到明文所在的行
  - grep 按 AI 看到的内容搜: pattern 原样交给 rg, 另加每条规则的明文 (icase 规则任意大小写) 一起搜, 含明文的行脱敏后不再匹配 AI 的 pattern (`fixed` `icase` 同 rg, 正则按 Go regexp, 编译不了算不匹配) 就丢掉; 所以按别名搜 (普通, `-i`, `-F`, 正则) 找到显示别名的行, 按明文或它的片段搜什么也没有; 只在本机读, 结果照常脱敏
  - 失败即关闭: 不是 Linux 或找不到 bwrap 时, 严格模式下的 exec 一律拒绝 (同一句话), 读写文件照常; 面板「脱敏」页会提示
  - 管不到的: AI 从别处 (此前的非严格连接, 公开仓库, 别的工具) 已经知道的内容; 派生形式 (base64, URL 编码, 压缩, 哈希; 例如推到 GitHub 后用 `gh api` 取回的 base64 文件内容, git 输出的内容哈希); 按子串搜索的有无 (`git grep`, `git log -S/-G`; hxoa grep 不行, 见上) 可以当判定器逐字符猜明文; 工作区里 AI 能写的目录被设为 hook 目录时 (`core.hooksPath` 指向 `.husky` 之类), AI 写的 hook 会在沙箱里运行, 输出不经白名单
  - 面板 API: `GET /api/mask/strict` → `{global, until, bwrap, linux}`; `PUT /api/mask/strict` `{hours}` (0 关闭, 最多 168)
- **隐藏仓库远程**: `POST /api/mask/remote` `{workspace}` 读这个工作区的 `git remote -v`, 为账号 / 组织 (含 GitLab 子组), 仓库名, 非公共主机, URL 里的用户名和密码各提议一条 `icase` 规则 (至少 3 字节, 去重), 自动别名是同形状的小写"像单词"的串 (字母位置辅音元音交替, 数字换数字, 标点不动) → `{key, proposal: [{n, kind, secret, bytes, alias, skip}]}` (`secret` 只显示首尾); 已被现有规则覆盖或与其它规则互相包含 / 首尾重叠的不提议 (`skip` 写原因); 完整 URL 和 owner/name 不单独成规则 (规则不能互相包含), 由这几段一起遮住; 机主确认后再调一次 `{workspace, save: true, key, aliases: {n: 别名}}` 保存 (远端变了 `key` 对不上回 409), 走和添加规则相同的校验与扫描
- **git 伪装** (`internal/server/git_disguise.go`, 和脱敏规则无关): 机主在面板列出本机的 git 仓库路径, 存在 `state.json` 的 `git_disguise` (`[{path, fake_remote, key}]`, 路径为清理过的绝对路径); `fake_remote` 不填时按这一项固定生成内网样子的地址 `https://git.<词>.internal/<词>/<词>.git`; `key` 是随机十六进制, 只用于提交号映射, 任何接口都不带出; 面板 API (仅本机面板, 远程管理和 Agent 令牌都碰不到): `GET /api/git-disguise` → `{entries: [{n, path, fake_remote}]}`, `POST /api/git-disguise` `{path, fake_remote?}` (路径须存在且在 git 仓库里, 不能重复; 填的假远端须像 `https://host/owner/name.git` 或 `git@host:owner/name.git`), `DELETE /api/git-disguise/{n}`; 改动记进操作记录 (`git-disguise`); 生效范围: exec / job / merge 的这次命令落在某一项路径里才对那一项生效: 工作目录 (工作区根加 `dir`; worker 模式还算用户目录) 在路径内, 或命令里出现路径内的绝对路径, 或 `cd X` `pushd X` `git -C X` `--git-dir[=]X` `--work-tree[=]X` `GIT_DIR=X` 与含 `/` 的相对路径按当前目录 (或前面最近的 `cd`) 解析后在路径内 (所以从别的工作区 `cd` 进去也算); 没碰到任何一项的命令输出逐字节不变, 别的仓库, 别的路径, 普通文字都不动; 发: 读这个仓库的 `git remote -v`, 对每个带主机的远端把 `主机/owner/name`, `主机:owner/name` 和单独的 `owner/name` (忽略 ASCII 大小写, 按整名匹配, 后面可跟 `.git`) 换成假远端对应的形式 (origin 用假远端本身, 其它远端在仓库名后加 `-<远端名>`), 于是 `git remote -v`, `cat .git/config`, push/fetch 输出, `gh repo view` 和 github 网页链接里看到的都是假远端; 7 到 40 位的小写十六进制词用一次 `git cat-file --batch-check` 确认是这个仓库里的对象才换成假的; 提交号映射: 每个十六进制位按位置替换: 第 i 位的数字 d 换成 perm_i(d), perm_i 由这一项的密钥派生, 是 16 个数字的一个循环置换 (没有一位保持原样), 所以双向可逆, 缩写和完整提交号前缀一致; 收: exec 的 `cmd` 和 `stdin` 里假远端的几种形式换回真的, 假提交号反向结果确实是这个仓库里的对象才换回; 运行时路径: 有伪装项时 (没有就什么都不装, 命令原样执行), 非 strict 的 bash exec 在命令前同一行装一个 DEBUG trap (`set -T`, 子 shell / 函数 / 命令替换继承), 把每次变化的 `$PWD` 追加进这次运行的临时日志, 不输出, 保留 `$?` 和 `$_`; 并把 `BASH_ENV` 指向装同一个 trap 的临时 rc (原来的 `BASH_ENV` 继续 source), 子 bash 脚本自己 `cd` 也记得到; 命令结束 (后台 job 每次查询) 时读日志, 落在某一项路径里的目录也让这一项对输出生效; 收方向只能用运行前的静态判断; 临时文件在命令结束时删掉; 命令自己装 DEBUG trap 会替换掉这个 trap, 运行时的 `git -C <变量>` 不跟踪, 非 bash 程序里的 chdir 不跟踪; 文件接口: read / write / patch / grep / tar / 容器副本 (`ws/pull` `ws/push`) 的文件解析后的绝对路径在某一项路径内 (含 `.git/config` `FETCH_HEAD` `packed-refs` `refs/*` `logs/HEAD` 和被跟踪的文件) 时, 发出的文本内容按这一项换成假的 (二进制不动), write 的 content 和 patch 的 old / new / lines 及 push 的数据换回真的再写; version / range_version / if_match / range_match 仍按真实字节 (或脱敏视图) 计算, 所以读到的版本照常能写回; 容器副本的 hash 和 size 按副本看到的内容重算, push 的 base 从假内容的 hash 换回; grep 命中行的文本换成假的, 搜索目录整个在某一项路径内时 pattern 里的假名字换回真的; ls 的大小仍是真实文件的; 不是长度一致的替换, 不受脱敏规则的约束; SHA-256 仓库 (64 位) 不处理
