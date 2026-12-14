# 工作区同步 (本机 ↔ VPS)

两台 hxoad 上同名的工作区保持一致: 本机改了 VPS 跟着变, VPS 改了本机跟着变; 同一个文件两边都改了, 按改动时间后者覆盖, 时间相同以 VPS 为准, 所以不需要手动合并; 代码在 `internal/wsync` (同步本身) 和 `internal/server/sync.go` (接进 hxoad)

```
 本机 hxoad (客户端)                          VPS hxoad (hub)
  扫描工作树 → 操作日志 ── push ──HTTPS──> /v1/admin/sync/<名>/push → 重放, 记进 hub 日志
  重放 <────────────────── pull ─────────  /v1/admin/sync/<名>/pull  ← hub 日志里的操作
```

## 角色

- **hub**: 没设 `peer` 的那台, 一般是 VPS; 它的操作日志是权威: 收到的操作按规则重放, 赢了就记进自己的日志 (保留来源), 别的客户端从这里拿到
- **客户端**: 设了 `peer` 的那台, 一般是本机; 它主动连 hub, 所以只要 VPS 有公网地址, 本机在 NAT 后面也行; 认证用 VPS 面板「远程管理」里建的管理令牌, 走现有的 `/v1/admin/*` 通道
- 工作区按 **名字** 配对: 本机叫 `HX-AIOA` 的工作区和 VPS 上叫 `HX-AIOA` 的工作区同步; 两边都要在各自面板里添加这个工作区, 并各自 `hxoad sync on <名>`

## 原子操作流

每端把工作树的变化记成有序的操作, 存在 `<数据目录>/sync/ws/<名>-<键>/ops.jsonl`, 一行一个:

| 字段 | 含义 |
|---|---|
| `seq` | 本端日志里的序号, 严格递增; hub 转记别人的操作时重新编号 |
| `origin` | 产生它的那台机器的 id (`hxoad sync status` 第一行) |
| `kind` | `create` `write` `delete` `rename` (`from` → `path`) `mkdir` |
| `path`, `from` | 工作区相对路径, `/` 分隔 |
| `hash`, `size`, `mode` | 内容的 sha256, 字节数, 权限位 |
| `ts` | 改动时间, 换算到 VPS 时钟的 unix 纳秒 |

- **怎么发现变化**: 每隔 `interval` (默认 3 秒) 扫一遍; git 仓库里用 `git ls-files` 列文件, 所以所有 `.gitignore`, `.git/info/exclude`, 全局忽略都生效; 已跟踪的文件被删也能看到; 修改时间和大小没变就不读文件, 变了才算哈希; 同一轮里一个文件消失, 另一个同内容的文件出现, 记成 `rename`
- **时间戳**: 写入取文件的修改时间, 删除和改名取发现的时间; 都加上时钟偏差换到 VPS 时钟, 不超过当前时间, 同一路径的新操作一定比旧操作晚
- **重放**: 按 `seq` 顺序; 写入先写同目录的临时文件 `.hxoa-sync-*`, 再 `rename` 到目标, 不会出现写了一半的文件; 改名在两边内容一致时直接 `rename`; 删除后顺手删掉变空的上级目录
- **续传**: 客户端记两个游标, 已被 hub 确认的本端序号和已重放的 hub 序号, 每批之后落盘; 断线, 重启, hxoad 升级之后从游标继续, 只传增量; 重复送达的操作 (同一来源同一时间) 直接跳过, 所以重试是安全的
- **防回环**: 重放写盘后立刻把新的修改时间和大小记进索引, 下一次扫描看到的就是 "没变"; 拉取时 hub 不把来源是这个客户端的操作发回去
- **日志压缩**: 一个操作涉及的每个路径都有更晚的操作时, 它就没用了, hub 会删掉它; 客户端再删掉 hub 已确认的; 所以新客户端从 0 拉, 拿到的就是每个路径的最新状态
- **内容**: 日志里不存内容, 发送时现读文件; 文件已经又变了 (哈希对不上) 就标 `stale` 不带内容, 后面那条新操作会带

## 冲突

对每个路径, 本端索引记着最后一次操作的时间 (删除也记, 是墓碑):

1. 来的操作比本端新, 采用
2. 一样新, 以 hub 为准: hub 不采用客户端的, 客户端采用 hub 的
3. 比本端旧, 丢弃; 本端那条更新的操作会发给对方, 对方会采用它

重放前先看一眼这个路径在磁盘上是不是又被改过但还没扫到, 是的话先把本端的改动记下来 (带它自己的时间) 再比较, 免得一个刚保存的文件被旧版本盖掉

**时钟偏差**: 客户端每次请求都量往返时间, hub 在回应里带自己的时间; 取一轮里往返最短的那次, 偏差 = hub 时间 − 请求中点; 客户端所有时间戳都加这个偏差, 两边在同一把尺子上比

**两边分支不同时暂停**: 同步只搬工作树, 历史靠 git 自己; 两边检出的分支不一样时 (本机切了分支, VPS 没切) 同步会把两个分支的文件搅在一起, 所以 hub 拒绝, 状态显示 "两端分支不同", 本机继续记日志; 切到同一分支后自动继续

## 同步范围

- 工作树里的文件, 含没提交的改动和没跟踪的新文件
- 不同步: `.git` 本身, `.hxoa` (含 workers 的工作树), `.hxoa-wt`, `.wt`, 所有 `node_modules`; git 忽略的文件; 未跟踪文件里名为 `dist build out target .next .gradle __pycache__ .venv .cache` 的目录 (可改); 超过 `max-size` (默认 4MiB, 最大 16MiB) 的文件; 符号链接和特殊文件; 非 git 目录里的空目录会同步
- 一个文件变成被忽略或太大时只是不再同步, 不会让对方删掉它

## 用法

```bash
# VPS (hub)
hxoad sync on HX-AIOA HX-Home HX-UI HX-AI-Review

# 本机 (客户端)
hxoad sync peer https://<VPS 公网地址> <VPS 的管理令牌>
hxoad sync on HX-AIOA HX-Home HX-UI HX-AI-Review

hxoad sync status          # 每个工作区: 正常/错误, 最后同步时间, 文件数, 待推送数, 时钟偏差, 分支
hxoad sync off HX-UI
hxoad sync set interval 5s
hxoad sync set max-size 8MiB
hxoad sync set exclude dist,build    # default 恢复默认, none 不跳过
```

- 命令只改 `<数据目录>/sync/config.json`, 运行中的 hxoad 一秒内读到; `-data` 或 `HXOA_DATA` 指定数据目录, 和运行中的 hxoad 一致; Docker 部署在容器里跑: `docker compose exec hxoad hxoad sync status`
- 状态也能从 API 读: 本机面板 `GET /api/sync`, 远程 `GET /v1/admin/sync` (管理令牌)
- 第一次开同步是并集: 只在一边有的文件复制到另一边, 两边都有但内容不同的取修改时间晚的, 不会删任何东西; 开之前让两边在同一分支, 最好同一提交
- 改了根目录, `peer` 或换了 hub 时, 会开新的同步状态从头对一遍 (同样是并集)

## 提交之后另一边怎么跟上

同步只搬文件, 一边提交并推送后, 另一边的工作树已经是新内容了, 但它的 HEAD 还在旧提交上, `git status` 会显示这些文件被改了或没跟踪; 这时 **不要** 在另一边 `git pull`: 新增的文件已经在工作树里, git 会以 "untracked working tree files would be overwritten" 中止; 改用只移动 HEAD 和索引, 不碰工作树的:

```bash
git fetch && git reset origin/<分支>    # 默认的 --mixed, 工作树不动, 之后 git status 干净
```

## 限制

- 第一次同步会把两边的文件各传一遍 (内容相同的也传), 大仓库要等一会儿
- 发现变化靠轮询, 延迟最多一个 `interval` 加一次往返
- 只支持一个 hub 多个客户端, 不支持链式
- 面板还没有同步页, 用 `hxoad sync` 命令
- 不会自动让另一边的 HEAD 跟上新提交, 见上一节
