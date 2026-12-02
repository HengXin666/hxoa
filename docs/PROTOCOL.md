# hxoa 协议 v2

所有 agent 请求带 `Authorization: Bearer <token>`。响应都是 JSON; 失败时为
`{"ok":false,"error":"...","code":"...","current_version":"..."}`。

| code | HTTP | 含义 |
|---|---|---|
| conflict | 409 | 读取后文件被改过; `current_version` 是现在的版本 |
| exists | 409 | `if_match:"new"` 但文件已存在 |
| no_match / ambiguous | 409 | replace 的 old 没找到 / 出现多次 |
| not_found | 404 | 路径不存在 |
| denied | 403 | 越出工作区, 写 .git/.hxoa, 或命令执行已关闭 |
| unauthorized | 401 | 令牌无效或已删除 |
| too_large | 413 | 大文件 (>512K) 没给行范围 |

版本是内容 sha256 的前 16 个十六进制字符。

## 端点

| 方法 路径 | 说明 |
|---|---|
| GET `/v1/hello?via=login` | 工作区, 身份, 模式, 根目录, 分支; 同时记一次在线。`via=login` 只用于观测日志 |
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

任何响应都可能带 `X-Hxoa-Notice`: base64 的 JSON 字符串数组, 客户端逐行以 `# ` 打到 stderr。内容只有服务端观察到的事实:
- 你读过或改过的文件被同工作区的别的连接改了 (direct 模式: 对方写入时; worker 模式: 有提交进了用户当前分支或 `origin/<同名分支>`, 每 10 秒看一次; 自己分支已包含该提交的连接不提示), 带文件、新版行号、提交号。
- 前台 exec 超过 60 秒转后台的 job 结束了。
连接之间没有文字通道。
`/v1/exec` 的命令里有 `git commit` 或 `git push` 且用户目录里有 `.hxoa/checks.yml` 时, 先跑覆盖到改动文件 (push 时为相对 origin/主线的改动) 的检查, 全过才执行原命令, 否则退出码 97; `skip_check: true` 跳过并在面板标红。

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
| `ckpt` | `{phase, decision, why, evidence, result}` |

只记有分类的读取 (kind 不是 other), 以及全部写入, 提交, 检查和检查点。分类: home 库 (登记为 home 库, 或根目录有 `repos.tsv`) 的根目录是 home 层, 其下含 AGENTS.md 的子目录是分区, 分区里的目录 (多为软链接) 是仓库; 不在分区里的仓库按最近的 `.git` 认, 它所在工作区关联了 home 库时 home 层同样适用。

AGENTS.md 链在读取时计算, 不存: 同一令牌的事件按时间排, 间隔超过 30 分钟分成两个会话。会话里每个仓库的第一次写入, 它的 `need` 里每一项要在这次写入之前被 `read` 或 `exec` 读过 (`via: login` 记为送达), 否则记为 missed。会话结论: 一次 AGENTS.md 都没读为 `no_agents`, 有仓库缺层为 `missed`, 没写入为 `read_only`, 否则 `ok`。本机面板 `GET /api/observe?since=<Go duration, 默认 168h>[&session=<id>]` 返回 `{dir, sessions}`, 会话 id 是 `<令牌 id>-<首个事件的 unix 秒>`, 带 session 时附上事件。

链提醒: 一个连接第一次在某个仓库里读, 写或 exec (exec 的目录, 每个 cd, 读命令点名的路径都算), 而它所在会话还没读过那里链上的某份 AGENTS.md 时, 服务端往这个连接的变更提示队列里放一条 "你在 <仓库> 里动手了, 但还没读 ...", 下一次调用的 stderr 就会出现, 不管客户端版本。每个连接每个仓库只提醒一次; 记录只在内存里, hxoad 重启后从头算。

每个会话还带: `repos` (写入或提交过的仓库, `area/name`), `cells` (覆盖矩阵的一行: `home` `area` `repo` `sub` 各为 read / delivered / missed / none, `rules` 在第一次写入前读为 read, 之后才读为 late, 有写入没读为 missed), `skills` (打开过的 skill, 每个带首次读的文件和 `order`: SKILL.md 最先读为 ok, 引用文件先于它为 late, 没读 SKILL.md 为 none), `ckpts` (检查点和时间), `verified` (只记录不拦截的规则: 最后一次写入之后有 phase 含 verify 或 验证 的检查点为 ok, verify 之后又写过为 stale, 有写入没有 verify 为 none, 没写入时省略)。`.agents/pstack/skills/<名>/` 下的文件也按 skill 记。

## 面板 API (只在 127.0.0.1:7071)

`GET /api/state`, `GET /api/ops`, `POST/PATCH/DELETE /api/workspaces[/{id}]`,
`POST /api/workspaces/{id}/tokens`, `GET /api/tokens/{id}/prompt`,
`DELETE /api/tokens/{id}`, `POST /api/tokens/{id}/merge`, `GET /api/browse?path=`,
`POST /api/mkdir` (`{parent, name}`, 选目录时新建文件夹)。

工作区: `POST /api/workspaces` 收 `{name, path, workers, exec, home_lib}`, `home_lib: true` 登记为 home 库;
`PATCH /api/workspaces/{id}` 收 `{name, workers, exec, home, home_lib}` (都可省)。`home` 只能是 `home_lib` 的工作区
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
  `GET state`, `GET ops`, `GET tunnel`, `GET browse?path=`, `POST mkdir`,
  `POST workspaces`, `PATCH/DELETE workspaces/{id}`, `POST workspaces/{id}/tokens`,
  `GET tokens/{id}/prompt`, `DELETE tokens/{id}`, `POST tokens/{id}/merge`。
- 不开放: 管理令牌本身, 隧道设置, 面板账号, 更新与重启 (403)。
- 令牌错误按 IP 计数, 连续 5 次起锁定 (每多一次加 1 分钟, 429)。写操作和失败都记进操作记录, 身份为 `管理:<名字>`。

面板接口: `GET/POST /api/admin-tokens` (`{label}` → `{secret, base}`), `DELETE /api/admin-tokens/{id}`。
