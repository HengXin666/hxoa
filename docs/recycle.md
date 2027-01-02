# 工作区分类与回收 (#87)

Agent 调度会给工作区建大量连接 (AIOA 映射每个 Agent 一把令牌, worker 模式每把一个工作树), 用完没人收, 越堆越多。hxoad 把它们分成两类并定期回收。

## 分类

| 类 | 判定 | 回收 |
| --- | --- | --- |
| 用户的 (`kind: "user"`) | 面板里建的工作区与连接; 没带 `temp` 的一律算这类, 老数据也是 | 永不 |
| 临时的 (`kind: "temp"`) | 建连接时带 `"temp": true` (AIOA 映射颁发的), 云 Agent 会话颁的 `cloud-*` 令牌 (回收后重接会新颁一个), 或配对生成的 home 库令牌 (`auto`); 建工作区时带 `"temp": true` | 过了交接期才回收 |
| 旧的 Agent 连接 (`kind: "temp"`, 无 `recycle_at`) | 标签 `agent-<n>` 但没带 `temp` (#87 之前 AIOA 颁发的); 它配对的 home 库令牌也显示为临时; 只在列表里折叠 (#124) | 本身不回收 |

`GET /api/state` 每个工作区多 `kind` 与 `temp_tokens` (临时连接数, 给列表折叠用), 每个连接多 `kind` 与 `recycle_at` (临时连接一直闲着的话哪天回收)。`PATCH /api/tokens/{id}` 可改 `temp` 与 `keep` (保留, 不回收)。

## 回收规则

- 闲置怎么算: 取下面最晚的一个, 不看目录时间 (目录 mtime 只在直接子项增删时变; 工作树 `logs/HEAD` 的 mtime 会被 git gc 整批重写; index 的 mtime 任何 git status 都可能刷新):
  1. 连接最后一次请求 (没请求过按创建时间)
  2. 工作树 reflog 最后一条记录里的时间 (提交, 切分支, 合并, reset)
  3. 未提交文件 (改过的, 新建的) 里最新的 mtime
  读 git 一律 `--no-optional-locks`, 扫描本身不刷新 index, 不会让工作树看起来"刚用过"。
- 两段: 闲置满 `files_hours` (默认等于交接期) 时只清临时连接的工作树文件, 连接和分支留着, 再连上时从分支重建工作树; 闲置满交接期 (`idle_hours`, 默认 7 天) 连接也收。孤儿工作树 (没有连接对应) 闲置满 `files_hours` 就清。
- 不动别人的东西: 在线, 还有后台命令, 标了保留, 目录里有进程在跑 (`/proc/*/cwd`), 里面还套着别的工作树的, 一律跳过 (报告里写 hold 和原因)。
- 未提交改动先归档再清: 用临时 index 把工作树 (改动, 删除, 未跟踪, 不含被忽略的) 做成一个提交, 写到 `refs/hxoa/archive/<key>-<UTC 时间>`, 不动它自己的分支和 stash; 被忽略又不能重新生成的文件 (`.env` 之类, 不含 node_modules, dist, build 等) 打成 `<工作区>/.hxoa/archive/<同名>.tar.gz`, 超过 50M 就 hold。用归档提交重新暂存一遍, 树不变才算校验过, 过了才删。报告条目的 `archive` 是 ref, 操作日志也记一笔。恢复: `git worktree add <目录> <ref>`, 再 `tar -xzf <tar.gz> -C <目录>`。
- 分支只在已合并时删 (`git branch -d`), 没合并的提交留着。
- 临时工作区: 过了交接期且没有连接时取消登记, 目录与文件不动。
- 不频繁: hxoad 启动 10 分钟后扫一次, 之后每 6 小时一次; `off` 关掉自动扫。每次回收记进操作日志 (`回收`)。

## 接口 (本机面板与远程 admin 都可调)

- `GET /api/recycle`: 设置, 上次回收报告, 以及现在扫的话会怎样 (`plan`, 只看不删)。
- `PATCH /api/recycle` `{"idle_hours": 168, "files_hours": 72, "off": false}`
- `POST /api/recycle/run` 立刻扫一次; `?dry=1` 只出报告。
