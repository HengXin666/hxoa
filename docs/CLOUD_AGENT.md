# 云 Agent 插件

hxoad 内置的可选插件: 把 BotArk 的 REST v1 封成 `hxoa cloud` 命令和 A2A 端点, 本机 Agent 和远端 AI 都能用它调度 BotArk 上的云 Agent (Hark, Grok, Dot, Mmai, Hermes)。接口形状尽量同 HX-AIOA 的云 Agent 网关 (HX-AIOA `docs/api/cloud-agent.md`)

## 最快上手: hxoa cloud exec

![调度方式](cloud-agent-dispatch.svg)

像起一个子 Agent: 给提示词, 它自己干, 结果回来; 不带 `-r` / `-c` 每次都开新会话 (同 claude -p), 不接着 Agent 的当前会话

```
hxoa cloud exec "登录页校验有 bug, 修好并跑测试"            只有一个云 Agent 时 -a 可省
hxoa cloud exec -a hark1 -C wsB "..."                       派到另一个工作区
echo "总结这个 diff" | hxoa cloud exec -                     提示词从 stdin
hxoa cloud exec -c "再补一个测试"                           接着本令牌和这个 Agent 最近的会话
hxoa cloud exec -r acc1/s1 --output-format json "..."       接着指定会话, 结果一个 JSON
```

如果你会用 claude -p / codex exec: 阻塞到这一回合结束, 回复打到 stdout, 进度打到 stderr; `-p` 可写可不写; `-r/--resume`, `-c/--continue`, `--output-format text|json|stream-json` 同 claude; `--json` (= stream-json), `-C/--cd` 同 codex exec

| 选项 | 说明 |
| --- | --- |
| `-a, --agent <Agent>` | Agent id 或名字; 能调度的只有一个时可省, 否则报错并列出 (退出码 2) |
| `<提示词>` | 为 `-` 或省略且有管道输入时读 stdin |
| `-r, --resume <会话>` | `<账号>/<会话>`, 或只写会话 id (本令牌发过的会话, 再是各 Agent 的当前会话, 对上一个才行) |
| `-c, --continue` | 本令牌和这个 Agent 最近的会话 |
| `-C, --cd, --workspace <.\|工作区>` | 新会话给它哪个工作区的连接令牌; 不给就是本工作区 (同 `-C .`), `--no-workspace` 不给令牌 |
| `--title T` | 新会话标题 |
| `--output-format text\|json\|stream-json`, `--json` | 见下 |
| `--timeout 秒` | 默认 1800; 到时退出码 5, stderr 提示 `hxoa cloud wait <message_id>` 或 `hxoa cloud exec -r <账号>/<会话> "..."` |
| `--bg` | 不等: 打印 message_id (json 格式时打印 init 事件), 同 `send` |
| `-g 网关` | 同其他子命令 |

- 退出码: 0 完成, 1 这一回合出错 (BotArk 报错) 或请求失败, 2 用法, 4 找不到 (Agent, 会话), 5 超时
- `text`: stdout 只有最终回复; 工具进度 `# 工具 search running` 与对方的计划, 步骤 (hxoad 提示) 在 stderr
- `json`: 一个对象, 形状同 claude 的 result: `{"type":"result","subtype":"success"|"error","is_error":bool,"result":"<回复>","session_id":"<账号>/<会话>","message_id":"m2","duration_ms":N}`, 出错或超时多一个 `error`
- `stream-json`: JSONL, 依次 `{"type":"system","subtype":"init","session_id","message_id","agent"}`; 回复每变一次 `{"type":"assistant","message":{"content":[{"type":"text","text":"..."}]},"session_id"}`; 工具每变一次 `{"type":"tool","name","status","summary","session_id"}`; 派出的云 Agent 的计划, 步骤, 最后操作每变一次 `{"type":"progress","plan":[{id,title,status}],"current","last_op","stalled","session_id"}`; 最后 `result` 对象
- 读都走 hxoad 的缓存: 客户端每轮 `GET /v1/cloud/reply?...&changed=<fp>&wait=50`, 回复或进度变了才返回, 不额外打 BotArk

要点:

- 全部异步: 发消息马上返回 `message_id`, hxoad 替发送方盯着回复, 到了在它下一次 hxoa 调用的提示里说
- 读走缓存: 每条网关一条 BotArk 事件流, 会话消息缓存由事件保持最新, 循环读 `reply` / `log` 不打 BotArk
- 缓存不准会被发现: 待回复的会话定时和上游对账, 事件流漏了东西就记「失步」, 清缓存, 通知发送方
- 派出去的云 Agent 拿着 hxoa 令牌干活时, 它的计划, 步骤和最近操作回报给派它的人

## 从零开始

在本机面板 (7071) 上, 用面板接口也一样:

1. 建工作区: `POST /api/workspaces {"path": "/abs/dir", "name": "wsA"}` → `{ok, workspace: {id, ...}}`
2. 给它建连接令牌: `POST /api/workspaces/{id}/tokens {"label": "me"}` → `{ok, token: {id, secret, ...}, prompt}`; 不给 `label` 是 400 `缺少 label`; `GET /api/state` 列出工作区和各自的令牌 (本机面板才带 `secret`)
3. 本机 Agent 连上: `hxoa login <token.secret> --base http://127.0.0.1:7070`
4. 加 BotArk 网关并打开插件: `POST /api/cloud-agent/gateways {"name", "base", "token"}`, `PUT /api/cloud-agent {"enabled": true}` (见下)
5. `hxoa cloud agents`, 然后 `hxoa cloud exec -a <Agent> "任务"`

派出去的云 Agent (下称 B) 拿到的令牌和别的连接一样受工作区的 pstack 约束: 工作区强制 pstack 时它第一次写之前要 `hxoa plan -f`, 计划里要有 `issue:` 和 `arch:` 两行, 否则写入被拒

## 开关与配置

- 默认关, 开关在 hxoad 全局; 关着时 `/v1/cloud/*` 与 `/a2a/*` 一律 404, `code: not_found`, 正文 `云 Agent 插件没开: 到面板「云 Agent」页 打开`
- 配置存数据目录的 `cloud-agent.json` (0600):

```json
{
  "enabled": true,
  "gateways": [
    { "id": "g1a2b3", "name": "botark", "base": "http://127.0.0.1:17170", "token": "bak_...", "added_at": 1767000000, "groups": ["grp_1"] }
  ],
  "reconnect_after_min": 15,
  "reconnect_cooldown_min": 60,
  "correct": { "max": 2 }
}
```

- `base` 只收 http / https, 不带账号, 查询串和锚点, 可以带路径前缀; 最多 20 条
- `token` 是 BotArk 的 API 密钥, 任何接口都不返回它, 日志不打它
- `groups` 是允许调度的 BotArk 分组 id; `null` (或没有) 是全部分组; 没分组的 Agent 总能调度 (见「分组白名单」)
- `reconnect_after_min` / `reconnect_cooldown_min` 是自动重接的两个时间 (分钟, 没有就是默认 15 / 60, 任一个 0 关掉自动重接), 见「重接」
- `correct` 是遇错即停自动纠正的规则 (`max`, `claims`, `giveup`, `errors`), 没有就是默认, 见「遇错即停自动纠正」

## 面板接口 (只在本机面板)

| 方法 路径 | 说明 |
| --- | --- |
| `GET /api/cloud-agent` | `{ok, enabled, gateways: [{id, name, base, added_at, groups}]}`; `?health=1` 时每条并行探一次 `/api/v1/health`, 带 `health: {ok, version?}` 或 `error` |
| `PUT /api/cloud-agent` | `{enabled?, reconnect_after_min?, reconnect_cooldown_min?}` 开关与自动重接 (0 关, -1 回默认); `GET` 多回 `reconnect: {reconnect_after_min, reconnect_cooldown_min}` (生效的值) |
| `POST /api/cloud-agent/reconnect` | `{gateway, account, session}` 重接, 回复同 `POST /v1/cloud/reconnect` |
| `POST /api/cloud-agent/gateways` | `{name, base, token}` 新增; 先探 `/api/v1/health` 与 `/api/v1/workspace` (令牌有效) 才保存; `base` 已是另一条网关的是 409 `conflict` (同一个 BotArk 只加一条, 换令牌改那条) |
| `PATCH /api/cloud-agent/gateways/{id}` | `{name?, base?, token?}`; 改成别的网关的 `base` 同样 409 |
| `DELETE /api/cloud-agent/gateways/{id}` | 删除 |
| `GET /api/cloud-agent/gateways/{id}/workspace` | 分组视图, 见下; `?refresh=1` 强制重读额度; 面板在页面可见时每 30 秒静默重读一次 |
| `PUT /api/cloud-agent/gateways/{id}/groups` | `{groups: [分组 id, ...]}` 或 `{groups: null}` (全部); 分组要是 BotArk 上有的, 否则 400; 回复同上面的 GET |

分组视图 (每次现读 BotArk `/api/v1/workspace`; 额度见「额度的实时性」):

```json
{
  "ok": true,
  "groups": [{
    "id": "grp_1", "name": "工作", "allowed": true,
    "agents": [{ "id": "hark1", "name": "Hark", "platform": "hark", "account": "acc1", "reconnectable": true, "reconnect_session": "s7", "auto_reconnects": 0 }],
    "accounts": [{
      "id": "acc1", "name": "a@x", "platform": "hark", "status": "online", "locked_remote": false,
      "quota": [{ "id": "daily", "label": "今日额度", "used": 30, "limit": 120, "unit": "token", "percent": 25, "reset_at": 1798848000 }],
      "quota_error": "只有这个账号额度读失败时才有"
    }]
  }],
  "ungrouped": { "id": "", "name": "未分组", "allowed": true, "agents": [], "accounts": [] },
  "quota_at": 1798818599,
  "quota_error": "整个额度接口失败时才有"
}
```

- `accounts` 是该组 Agent 正在用的账号 (去重); `locked_remote` 是账号在 BotArk 上锁定为仅本地使用
- `reconnectable` 是这个 Agent 的账号有 hxoad 颁过令牌的会话, `reconnect_session` 是其中最新的 (重接就发它), `auto_reconnects` 是它自动重接过几次
- 额度按 HX-AIOA `server/src/cloud-agent/quota.ts` 归一: 字段对 `dailyUsed/dailyLimit` (daily, token), `poolUsed/poolLimit` (pool, token), `usedTokens/limitTokens` (tokens, token), `used/limit` (used, count), `used/total` (total, count), `spent/budget` (budget, count), 以及任意 `*Percent` / `*Ratio` 字段 (unit `percent`, ratio 0 到 1 乘 100); `percent` 0 到 100 取整; `reset_at` 与 `quota_at` 都是 unix 秒

## 额度的实时性

- 每条网关按账号存额度读数; 第一次 (或 `refresh=1`) 读整份 `/api/v1/quota`, 之后只对过期的账号读 `/api/v1/accounts/{id}/quota`
- 过期: 那个账号上一回合结束 (事件流的 `message` 角色不是 user, 或 `message_delta` 带 `done: true`), 账号 `status` 事件, 或读数满 60 秒; 没有事件的 60 秒内不再出网
- 读时才取 (懒), 同一账号同时只有一次上游调用, 其余等它; 取的途中又过期的, 结果照样记成过期
- 面板读分组视图时会打开这条网关的事件流 (30 分钟没人用就关), 这样回合一结束额度就过期
- 面板和 `hxoa cloud status` 显示具体数值: `已用 1.88K / 2K, 剩 120` (K/M/B, 1000 以下原样), 进度条颜色 75% 起警告, 90% 起危险

## 分组白名单

- 网关的 `groups` 不是 `null` 时, 只有 `groupId` 在单子里的 BotArk Agent 能被看见和调度; 没分组的 Agent 不受限
- 账号也按它判断: 至少有一个允许的 Agent 在用这个账号, 才能对它开会话, 发消息, 读回复, 读会话
- `hxoa cloud agents` 只列允许的; 对不允许的 Agent 或账号发, 读, 开会话, 以及 A2A, 都是 403 `code: denied`: `网关 botark 的分组 私人 没开放调度: 到面板「云 Agent」勾选; 可用的: hark1 (Hark)`

## 缓存与可靠性

- 每条网关 hxoad 最多开一条 BotArk `GET /api/v1/events` (SSE), 第一次用到时才开, 开着时 30 分钟没有读也没有待回复就关; 断了按 1 秒到 30 秒退避重连, 带 `Last-Event-ID`; 60 秒收不到任何字节 (BotArk 每 20 秒发心跳) 算断
- 快照帧和 `snapshot` / `status` 事件维护 Agent, 账号, 分组与锁定状态; `message` / `message_delta` 事件更新已缓存会话的消息 (每个会话存最新 200 条)
- 会话第一次读时从上游取一次, 同时读同一会话的请求共用这一次; 此后由事件保持最新, 读不再出网
- 每次重连 (BotArk 在 `Last-Event-ID` 过期时什么也不补, 而且不说) 所有会话缓存作废, 下次读重取
- 事件流断着时读直接走上游, 但同一会话同时只有一次, 且 2 秒内复用上次结果
- 对账: 有待回复消息的会话每 60 秒, 以及回复晚于 90 秒时立即, 从上游读一次和缓存比; 上游有缓存没有的消息, 角色或内容不同, 或上游已完成而缓存还在跑, 5 秒后仍不一致就记失步: 网关状态带 `desync`, 全部缓存作废, 该会话换成上游的内容, 每个有待回复消息的发送方收到一条通知
- 有待回复消息而事件流 10 分钟没有事件时, 状态里标 `silent`
- 账号锁定为仅本地时 (BotArk `account_locked_local_only`), 发之前就拒: 403, `账号 acc1 在 BotArk 上锁定为仅本地使用, 远程发不出去: ...`

## 跟踪发出的消息

- 每次发出 (`send`, `new`, A2A) hxoad 都记一条跟踪项 `{message_id, gw, account, session, agent, state, at, settled_at?, reply?, error?, token_id?, progress?}`, `state` 是 `pending` / `replied` / `failed` / `expired`, 时间是 unix 毫秒
- 跟踪项只属于发出它的令牌: 别的令牌 `reply` / `wait` 这个 message_id 都是 404, A2A 的 task 同理 (见 A2A)
- 回复完成 (匹配规则见下) 时, 给发送方令牌排一条提示, 它下一次任何 hxoa 调用在 stderr 看到: `云 Agent Hark 回复了 m8 (acc1/s1): <开头 80 字>; hxoa cloud reply acc1/s1 m8 看全文`; 出错, 失步, 超过 6 小时放弃各有一条; 发送方正在 `wait` 这条时不再重复提示
- 跟踪项存数据目录 `cloud-pending.json` (0600), 重启后接着跟; 每个令牌最多 200 条, 完成的留 1 小时

## 派出的云 Agent 的进度

- 新会话默认给云 Agent 一个 hxoa 连接令牌 (`--no-workspace` 不给); hxoad 记下它是谁派的, 派到哪个会话
- 这个令牌是「临时连接」(`temp`): 面板里折进「临时连接 N 个」, 照常按闲置回收 (见 recycle.md); 之前颁的、插件还记着的云 Agent 令牌在插件启动时各转一次临时, 之后在面板改回用户的不再转
- 这个令牌 (身份 `cloud-*`, 或插件记着是派出去的, 下称 B) 也能用插件, 所以 B 能再派 C, 像子 Agent 再起子 Agent; 限制:
  - 只能给自己的工作区: `-C` 别的工作区是 403 `denied`; `workspaces` 只列自己的
  - 只能用自己开的会话: `send` (要写 `<账号>/<会话>`, 不能只写 Agent), `log`, `reply`, `stop`, A2A 的 `contextId` 对别的会话都是 403 `denied`; `sessions` 只列自己开的; `wait`, `status`, A2A task 本来就按令牌分
  - 层数: 跟踪记着每个令牌是谁派的 (`depth` 是派它的人的层数加一, 没人派的是 0); 新建会话会让层数超过 3 时 403 `denied`: `派发已到第 3 层 (上限 3): ...`, 没被插件记着的 `cloud-*` 令牌算第 1 层
  - 读回来的内容照样隐去连接令牌
- 进度只往上报一层: C 的计划与步骤提示给 B, B 的给 A; A 的 `hxoa cloud status` 在 B 那条下面每个 C 一行 `↳ Hark acc1/s7 pending: ▶p1 读代码`
- 它 `hxoa plan -f` 定计划时, 派它的人收到计划各项 (id 和标题), 可以及早纠正: `hxoa cloud send acc1/s1 "..."`
- 它 `hxoa step <id> start|done|blocked` 时收到一行 `▶` / `✓` / `卡住`
- 它的回复还没到而 10 分钟没有任何 hxoa 调用时, 收到一次「可能卡住」, 有新调用后重新计时
- `hxoa cloud status` 每条跟踪项下一行进度: `▶p1 读代码  ·p2 改; 最后 exec go test (20s 前)`

## 遇错即停自动纠正

派出的云 Agent 常在第一次报错 (401, denied, 连不上) 就停下, 把「没权限 / 要令牌 / 要人来做」当结论交回; hxoad 在它的回复完成时判一次, 判成遇错即停就在同一会话发一条纠正, 让它接着找路, 不当回复结清

- 判的依据: 这一回合的回复全文, 和这一回合里它的 hxoa 调用; hxoad 给每个派出的令牌记最近 8 次调用 (跟踪文件的 `links.<id>.ops`: `{op, err?, at}`), 失败的带报错: 处理出错, 目录范围与 pstack 拒绝, `exec` 退出码非 0 (`退出码 N: <stderr 最后一行>`); 没有令牌的会话只看回复
- 三类规则, 都是正则, 不分大小写:

| 类 | 键 | 判法 | 默认 (节选) |
|---|---|---|---|
| 声称 | `claims` | 单独命中就算遇错即停 | `没(有)?权限`, `权限不(够\|足)`, `无权`, `需要.{0,10}(令牌\|token\|授权\|权限\|密钥\|凭据\|登录)`, `要一把`, `请.{0,8}(授权\|开通\|给我.{0,6}(令牌\|权限))`, `(只能\|需要\|得\|要)(你\|主人\|人工\|用户\|管理员).{0,8}(来\|操作\|处理\|手动\|清\|点\|执行)`, `permission denied`, `not authorized`, `(need\|require)s? (a \|an \|the )?(token\|permission\|access\|credential)`, `ask (the )?(owner\|admin\|user)` |
| 放弃 | `giveup` | 命中且有报错证据才算 | `放弃`, `停(下\|在\|了)`, `先不(做\|动)了?`, `无法继续`, `没法继续`, `做不了`, `清不了`, `没动`, `卡(住\|在)`, `交回`, `gave up`, `giving up`, `cannot proceed`, `can't proceed`, `unable to (continue\|proceed)`, `blocked` |
| 报错 | `errors` | 回复里的报错证据 | `\b(401\|403\|404\|5\d\d)\b`, `denied`, `unauthorized`, `forbidden`, `报错`, `失败`, `错误`, `拒绝`, `无效`, `not found`, `error`, `timeout`, `超时`, `连不上` |

  - 报错证据: 这一回合最后连着几次调用都失败 (失败的尾巴), 或回复命中 `errors`
  - 正常收尾不算: `PR 已开: ..., 测试全过, 交你审`, `需要你审一下再合`, `之前 401, 改用主人身份后已清完`
  - 紧跟在否定词 (`不`, `无`, `无需`, `不用`, `不必`, `not`, `no`, `don't`, `doesn't`) 后面的命中不算: `这一步不需要额外权限`, `无需授权`
- 配置在 `cloud-agent.json` 的 `correct`; 哪个列表不给或给空就用默认, 给了就整个换掉; 写错的正则跳过, 不报错; `max` 是每条派活最多纠正几次, 不给是 2, 0 关掉

```json
"correct": { "max": 2, "claims": ["没(有)?权限", "要一把"] }
```

- 流程:
  1. 回复完成, 不是出错 (`failed`), 也不是被重接接管的那条; 判成遇错即停且纠正次数没到 `max`: 跟踪项仍是 `pending`, 同一会话发一条纠正, 跟踪项换成跟这条纠正 (原 message_id 记进 `was`, `wait` / `reply` / `forget` / `status` 用原 id 照样认), `corrections` 加一
  2. 它接着做完, 照常结清, 提示末尾加 `(已纠正 N 次)`
  3. 纠正到 `max` 次后还判成遇错即停: 记 `replied`, `blocked` 写命中的原话和最后报错, 当真阻塞交回
  4. 纠正发不出去: 记 `replied`, `blocked` 是 `纠正发不出去: <报错>`; 发到一半 hxoad 重启, 下一轮再发一次 (不先查上游, 可能重复一条)
- 提示 (派它的人下一次 hxoa 调用在 stderr 看到):
  - `云 Agent Hark (acc1/s1) 遇错即停, 已自动纠正 (第 1/2 次): 说缺权限或要人 「要一把」; 最后报错 exec gh api repos/x/issues: 退出码 1: HTTP 401 Bad credentials; 它接着做, hxoa cloud status acc1/s1 看进度`
  - `云 Agent Hark 纠正 2 次后仍放弃, 作为真阻塞交回 m8 (acc1/s1): <回复开头 80 字>; 试过: <最多 3 条 调用: 报错>; hxoa cloud reply acc1/s1 m8 看全文`
- 状态: 跟踪项带 `corrections` 与 `blocked`, 进度带 `progress.corrections`; `hxoa cloud status` 进度行末尾 `; 已纠正 N 次` (没有进度时单独一行 `已纠正 N 次`), 真阻塞多一行 `真阻塞 (纠正 N 次后仍放弃): <blocked>`
- 纠正消息不提 hxoad, 派活的人或身份, 不改任务:

```
刚才这一回合停在了报错上。报错不是结论, 先别交回, 按 poteto-mode 接着找路:
1. 把「没权限 / 要令牌 / 要人来做」当成待验证的前提 (Attack the Premise), 先验证它, 不当结论
2. 至少换三条路: 读相关文档与 issue, 看前人怎么做成的 (hxoa -H cat AGENTS.md, 仓库 docs, 相关 issue 与 PR); 找已有的合法身份或工具 (hxoa guide, 本工作区连接, gh, 现成 CLI); 换命令或换接口
3. 三条都不通, 再原样贴每条报错和试过的命令, 说清卡在哪一步
任务不变, 接着做原来的任务。

你最后的报错:
- exec gh api repos/x/issues: 退出码 1: HTTP 401 Bad credentials
你回复里的原话: 「群议题没动: 14 份外接令牌全报 401, 要一把群 100008 的议题令牌才能清」
```

  没有失败的调用时没有「你最后的报错」一段; 原话取命中处前后最多 120 字

## 重接

云 Agent 的容器被回收后它丢了 hxoa 登录, 回复就一直不来; 这时重发它会话里的连接提示, 等令牌重新连上再接着做

```
$ hxoa cloud reconnect acc1/s7
acc1/s7: 重发了连接提示 m31 (原令牌 cf863419); 令牌连上后接着做 m12 「修登录页」 (跟踪 task-m31)
```

- 目标同 `send`; 只写 Agent 时取它账号上 hxoad 颁过令牌的最新会话; 只有 `hxoa cloud new` / `exec` (带令牌) 开的会话能重接, 别的 404 `这个会话没有 hxoad 颁的连接令牌 ...`
- 发的还是「新会话的两条消息」那两条, 走同一套交接:
  1. 连接提示原文, 和新会话第一条一样, 别的什么都不加
  2. 会话里有没回的消息时, 令牌连上 (或那一回合结束, 或 10 分钟) 后发 `连上我的本地工作区之后再做:`, 空一行, `接着做刚才的任务: message_id <没回的那条> 「<它的第一行>」`; 没有没回的消息就只发第一条
- 令牌还在 (且没到回收时间) 就用原令牌; 被删了 (含被回收) 或已到回收时间就在同一工作区按同样的开放目录和只读新颁一个临时连接, 跟踪从旧令牌挪到新令牌 (`reissued: true`), 旧 id 不再认
- 接着做的那条成了跟踪项 (占位 id `task-<连接提示 id>`, 同新会话); 原来没回的那条记 `expired`, `error` 写接着做的占位 id; 接着做还在等连接时再重接不会再发, 回同一条 (`waiting: true`)
- 自动重接: 每个派出的会话在下面全都满足时, hxoad 自己重接一次, 并给派它的人一行提示 `云 Agent Hark (acc1/s7) 已自动重接: ...`
  - 有没回的消息, 且没有在等连接的交接
  - `reconnect_after_min` (默认 15 分钟) 里令牌没有任何 hxoa 调用, 没有首次认证, 没有重接, 也没有新发的消息
  - 上游这一回合已结束: BotArk 的 `activity` 没报这个会话在忙, 会话里也没有还在跑工具的消息 (10 分钟没变化的 running 不算, 回收的容器不会把它收尾)
  - 离上次自动重接超过 `reconnect_cooldown_min` (默认 60 分钟)
  - 从上游重读会话 (不走缓存) 后仍有没回的消息: 上游在那条 (或同一会话之后发的一条) 后面已有完成的 Agent 回复时, 那条记 `replied`, `settled_by: "answered"`, 回复开头取上游的, 不重接; 上游读不出这一轮就跳过
- 手动重接同样先从上游重读: 没回的都已回复时只重发连接提示, 不发接着做, 回复带 `answered: [message_id...]`, 命令行 `上游显示 m12 已回复, 不接着做, 只重发了连接提示`
- 两个时间在 `cloud-agent.json` 或面板 `PUT /api/cloud-agent` 里改, 任一个 0 关掉自动重接
- `hxoa cloud status` 的进度行末尾显示 `; 已自动重接 N 次`; 跟踪项的 `progress.auto_reconnects` 是同一个数
- 会话的令牌记录在最后一次使用 (建, 认证, 调用, 重接) 后保留 7 天, 期间都能重接

## 工作区选择

- `new` (以及 `exec` 与 A2A 新 context) 的 `workspace`: 不给就是调用者自己的工作区 (同 `"."`), 第一条消息是它的连接提示, 任务是第二条; `no_workspace: true` (命令行 `--no-workspace`) 或 `workspace: false` 不发令牌; `init: false` 又没给 `workspace` 时也不发; JSON 里 `true` 当 `"."`; 其余按工作区名或 id 选, 任何工作区都行 (派出去的云 Agent 只能选自己的)
- 新令牌身份 `cloud-<Agent 名>`; 调用者只读则它只读; 调用者的连接限在部分目录时, 只能选自己的工作区 (否则 403 `denied`), 令牌限在同样的目录
- `GET /v1/cloud/workspaces` 列出能选的: `{workspaces: [{id, name, mode, home?, own?}]}`, `mode` 是新令牌会得到的 `ro` / `rw`, 加 `exec`, `strict`, `paths=...`

## 新会话的两条消息

- 给了工作区时 (默认就是自己的), 新会话发两条消息:
  1. 第一条只是给云 Agent 新建的那个令牌的连接提示, 别的什么都没有; 和在面板上建令牌时给的完全一样 (`GET /api/tokens/{id}/prompt` 的同一个函数, 随连接提示各段的模板走); 不加 Agent 名, 会话标题, 分隔线, 也不说这是经工具转发的
  2. 第二条是 `连上我的本地工作区之后再做:`, 空一行, 再接任务原文; 在 hxoad 第一次看到那个令牌认证 (Agent 用它调了任何 hxoa 命令) 时马上发出; 第一条的回合结束了令牌也没用过, 紧接着发 (它好回话或提问); 10 分钟两样都没发生也发
- 第二条只发一次: 状态存在 `cloud-pending.json` 的跟踪项里, hxoad 重启不丢也不重发 (发到一半重启时, 先到上游找有没有这条, 有就认它); 发失败重试, 三次都失败这一项记 `failed`
- 调用者拿到的 `message_id`, 跟踪项, `wait` / `reply` / `exec` 的输出都指第二条 (任务) 和它的回复, 不是连接提示那一回合; 任务还没发出时 `message_id` 是占位的 `task-<第一条的 id>`, 回复 `{pending: true, connecting: <开始等的时间>}`, 跟踪项带 `connecting`, `hxoa cloud status` 显示 `等连接 1m20s`; 发出后占位 id 照样能用 (`reply` 多回一个真的 `message_id`), 跟踪项换成真的 id
- 连接提示那一回合的回复留在会话记录里 (`log` 看得到), 不当回复返回
- `hxoa cloud exec` 一直等到任务回复完, 期间 stderr 说在等 Agent 连上本地工作区; `--bg` 打印占位 id
- `--no-workspace` (或没有令牌) 时只有一条消息, 就是任务原文
- 没有单独的「云 Agent 初始化」模板: 改第一条消息就改连接提示的各段 (面板「提示词」)
- hxoad 还没有公网地址 (隧道没就绪) 时, 连接提示里的地址是本机的 `http://127.0.0.1:<Agent 端口>`, 回复带 `warning`, 命令行 stderr 打印 `# 隧道还没就绪, 连接提示里用的是本机地址, 只有同机的 Agent 能连`
- 读回来的消息 (`log`, `reply`, 提示, A2A 的 task 与 artifact) 里的 hxoa 连接令牌 (`hx_` 加十六进制) 与 `--login` 的参数一律换成 `***`; BotArk 上存的原文不变
- Agent 发来要转给 BotArk 的文字 (`new` / `send` / `exec` 的任务与消息, 会话标题, A2A 的 text part) 在 hxoad 里按脱敏规则整条还原成真名 (同名的别名在工作区里本来就有, 或严格模式, 也还原), BotArk 看到的是真仓库名和真地址; 连接提示是 hxoad 自己写的, 从不经过脱敏; 读回给 Agent 的 (`reply`, `log`, 状态里的回复开头) 照旧脱敏

## Agent 接口 (hxoa 令牌)

都要 hxoa 连接令牌 (Bearer), 走隧道或本机 7070; 没带令牌是 401 `缺少 Bearer 令牌`, 令牌不对是 `令牌无效或已被删除`。`gw` 是网关 id 或名字, 只有一条网关时可省; 有多条而没给时, 按 Agent (id 或名字) 或账号找, 只在一条网关上有就用那条, 多条都有报错并列出, 哪条都没有是 404

| 方法 路径 | 说明 |
| --- | --- |
| `GET /v1/cloud/gateways` | `{gateways: [{id, name, base}]}` |
| `GET /v1/cloud/agents?gw=` | `{agents: [{id, name, platform, account, session?, session_title?, session_new?, status?, group?, gw?, gw_name?}]}`; `status` 为 `busy` 或 `locked`; `group` 是分组名; 有多条网关而没给 `gw` 时列出全部, 每个带 `gw` / `gw_name`; `session_new` 见下 |
| `GET /v1/cloud/workspaces` | 见「工作区选择」 |
| `GET /v1/cloud/sessions?gw=&account=` | `{sessions: [{id, title?, status?}]}`, 15 秒内复用; `account` 也可以是 Agent id 或名字, 取它的账号 |
| `POST /v1/cloud/sessions` | `{gw?, agent? \| account?, title?, workspace?, no_workspace?, init?: bool (默认 true), text?, wait?}` 新建会话并发连接提示, text 等 Agent 连上再发 (见「新会话的两条消息」; 没有令牌时只发 text) → `{account, session, message_id, token_id?, warning?, pending, connecting?, reply?}` |
| `POST /v1/cloud/send` | `{gw?, agent? \| account?, session?, text, wait?}` → `{account, session, message_id, pending, reply?}`; 不给 session 时发到 Agent 当前会话 |
| `GET /v1/cloud/reply?gw=&account=&session=&message_id=&wait=&changed=` | `{pending, reply?, error?, connecting?, message_id?}` (后两个见「新会话的两条消息」), 读缓存; 带 `changed=<fp>` (第一次给空) 时等到回复或派出的云 Agent 的进度和 fp 不同, 回复完成或 wait 到, 回复多带 `progress` 与新的 `fp` (exec 用它); 别的令牌发的 message_id 404; 本令牌发的但不在这个会话, 404 并说它在哪个会话; 不在跟踪的, 缓存新鲜而会话最新 200 条里没有也是 404 |
| `GET /v1/cloud/messages?gw=&account=&session=&limit=` | `{messages: CloudMessage[]}`, 默认 50, 最多 200, 读缓存 |
| `GET /v1/cloud/wait?ids=m1,m2&wait=` | 等本令牌的跟踪项完成, 不给 ids 是它全部待回复的 → `{items: [跟踪项], done}`; ids 里有不是本令牌发的就 404 |
| `GET /v1/cloud/status?target=` | `{gateways: [网关状态], items: [本令牌的跟踪项, 新的在前]}`; 派出的云 Agent 又派出的, 在它最新那条跟踪项的 `children: [{agent, session, state, line}]`; `target` 是 Agent 名, 账号, `<账号>/<会话>` 或 message_id; 待回复的项带 `unmatched: true` 表示它之后已有 Agent 消息, 但都配给了更早的发送 |
| `POST /v1/cloud/reconnect` | `{gw?, agent? \| account?, session?}` 重发连接提示 (见「重接」) → `{account, session, message_id, task_id?, resume_of?, resume_title?, token_id, reissued?, waiting?, answered?}`; 只给 agent 时取它账号上 hxoad 颁过令牌的最新会话; 派出的云 Agent 只能重接自己开的会话 |
| `POST /v1/cloud/forget` | `{message_id}` 手动结清本令牌的一条跟踪项 (可给 `task-` 替身 id) → 跟踪项, `state: "expired"`, `settled_by: "forgotten"`; 已结清的原样返回; 别的令牌发的 404 |
| `POST /v1/cloud/stop` | `{gw?, account, session}` 转 BotArk stop; BotArk 没有这个接口时 `{ok: false, unsupported: true}` |

- `agent` 先按 Agent id, 再按名字, 再按不分大小写的名字 (只有一个对上时) 找; `POST /v1/cloud/sessions` 找不到时再当账号; 找不到是 404, 错误里写 `目标写 Agent id/名字 或 <账号>/<会话>` 并列出可用的 Agent, 不会透传 BotArk 的 404
- Agent 的当前会话是 BotArk 报的活动会话; hxoad 刚给它 `new` 过一个会话, 而 BotArk 还报着那之前的活动会话时, 当前会话是新建的那个 (`session_new: true`, 命令行 `acc1/s1 (新建)`), 发往这个 Agent (不给会话) 也发到那里; BotArk 报了别的活动会话就以 BotArk 为准
- `wait` 是秒数, 服务端一次最多等 50 秒; 不给或 0 就不等 (只记跟踪项)
- 回复按 `message_id` 配, 一次发送的回复是一个回合: 从它开始的一串 Agent 消息, 到下一条用户消息 (或别的跟踪发送的回复) 为止; BotArk 的 Hark 发送回的 `message_id` 就是回复第一条 (常是空的占位) 的 id, 于是从这条开始; 别的平台回的是发出那条的 id, 就按顺序配它之后第一串还没配给这个会话更早的跟踪发送的 Agent 消息 (中间隔着别的用户消息也行; 几条跟踪发送排在同一串前面时前几条各取一条, 最后一条取剩下的); 都配完了就接着等, 状态里标 `unmatched`; BotArk 事件里的 `hark_` 前缀去掉再比
- 回复正文是这一回合所有非空文字, 空一行拼起来 (Hark 常先发一条短结论, 再发一条长报告), 工具也合在一起, `id` 是最后一条的; 有进行中的工具或还没收尾的流式消息时 `pending: true` 并带目前的 `reply`; 新的 Agent 消息来了, 前面没收尾的流式消息算结束 (BotArk 不总发它的最后一个 delta)
- 回合什么时候算完: 后面有了用户消息就完; 否则要没有进行中的工具, BotArk 的 `activity` 没报这个会话在忙 (10 分钟没更新的 busy 不算), 且这一回合 10 秒没有变化 (一个字都没有时 2 分钟); 最后一条带 BotArk 错误时马上算完 (`failed`)
- Hark 的发送在事件流里以回复的 id 回显成一条用户消息; 缓存把它当这次发送的替身, 回复到了放在它后面, `log` 里这条用户消息不带 id; 对账时上游有缓存没有的那条真正的用户消息 (同样文字, 或紧挨着替身 id 的回复) 和空的已完成占位不算失步
- 跟踪项不是靠事件流看到自己的回复结清时带 `settled_by`: `answered` (重接前上游重读看到了回复), `covered` (同一会话里之后发的一条回复了, 之前没回的都记 `replied`, `covered_by` 是那条的 message_id), `forgotten` (`hxoa cloud forget`); `hxoa cloud status` 在状态后显示 `已结清: 上游已回复` / `已覆盖: 被 <mid> 的回复覆盖` / `手动 forget`
- `CloudMessage` 是 `{id, role: "user" | "assistant", text, tools?: [{name, status: running|done|error, summary?}], created_at?}`
- 网关状态是 `{id, name, stream: idle|connecting|up|down, since?, last_event?, version?, error?, silent?, desync?: {at, detail, count}, accounts: [{id, name?, platform?, status?, locked?, quota?: [额度], quota_error?, quotaAt?}], other_accounts?, cache: {hits, misses, shared, upstream: {messages, reconcile, recheck, bots, groups, projects}, events, reconnects, sessions}}`; 时间 unix 毫秒
- BotArk 的 400 / 401 / 403 / 404 / 409 / 429 原样透传, 错误 code 为 `cloud_agent`; 其余 502; 单次出网 20 秒超时
- BotArk 前面的网关 (Cloudflare) 答 502 / 503 / 504 / 52x (正文不是 BotArk 的 JSON, 如 `error code: 502`) 或根本没应答时: GET 隔 0.5 秒, 1.5 秒再试两次; POST 一律不重发 (第一次可能已经建了会话或发出了消息); 建会话或发消息这一步失败时报 502 `cloud_agent`: `BotArk 给账号 acc9 建会话失败 (HTTP 502), 换个 Agent 或稍后再试` (发消息是 `发消息失败`), 命令行退出码 1

## hxoa cloud

```
hxoa cloud exec [-a Agent] [-r 会话 | -c] [-C 工作区 | --no-workspace] [--output-format ...] "提示词"   见「最快上手」
hxoa cloud agents [-g 网关]                  表格: (网关), ID, 名字, 平台, 账号/当前会话, 状态, 分组, 会话标题
hxoa cloud workspaces                        new --workspace 能选的工作区: 名字, ID, 新令牌权限, home 库
hxoa cloud new <Agent|账号> [--title T] [--workspace <.|工作区> | --no-workspace] [--no-init] [--wait 秒] [消息]
hxoa cloud send <目标> <消息> [--wait 秒]     消息为 - 时读 stdin
hxoa cloud wait [message_id...] [--wait 秒]   默认等本令牌全部待回复的, 最多 300 秒
hxoa cloud status [目标]                      网关, 账号与额度, 缓存, 发出的消息与对方进度 (它派出的每个一行)
hxoa cloud reply [目标] <message_id> [--wait 秒]
hxoa cloud log <目标> [-n 条] [--full]
hxoa cloud sessions <账号|Agent> / hxoa cloud gateways / hxoa cloud stop <目标>
hxoa cloud reconnect <账号>/<会话>|<Agent> [-g 网关] [--json]   见「重接」
hxoa cloud forget <message_id> [--json]      不再等本令牌发出的这条回复
```

- 目标写 Agent id/名字 (发到它当前会话, 名字不分大小写) 或 `<账号>/<会话>`; 都可加 `-g 网关`, `--json` 打印原始 JSON; 有多条网关而没给 `-g` 时, Agent 只在一条网关上就用那条, `agents` 列出全部网关并多一列网关
- 表格 (`agents`, `workspaces`, `sessions`, `gateways`, `status` 的发出消息) 第一行是中文列名, `--json` 没有; 时间按运行 hxoa 那台机器的时区显示
- `send` / `new` 默认不等: stdout 打印 message_id, stderr 提示 `已发出, 不等回复...`; 回复到了在下一条 hxoa 命令的 stderr 里 (`# 云 Agent Hark 回复了 ...`)
- 账号一行带额度: `账号 acc1 a@x hark online  今日额度 已用 1.88K / 2K, 剩 120`
- `status` 只列允许的分组里本令牌发过消息的账号 (在跟踪的项用到的), 其余记在 `other_accounts`, 命令行一行 `另有 N 个账号没列出 ...`; 额度只读列出的账号, 逐个读 `/api/v1/accounts/{id}/quota` (最多 8 个并行), 不读整份 `/api/v1/quota` (BotArk 会逐个问全部账号); 读过的账号立刻给上次的读数 (不论多旧, `quota_at` 是读数时间, unix 秒), 过期的在后台重读 (最多 8 个并行), 读失败不覆盖好读数; 只有从没读过的账号最多等 1.5 秒, 没回来的标 `额度读取中`; 读数存在数据目录 `cloud-quota-<网关id>.json`, 重启后先用它; 事件流开着时每 5 分钟在后台重读允许的账号; 几百个账号时也在 2 秒内返回 (全部账号和额度看面板)
- `--workspace` 总要带值: `.` 是自己的工作区, 否则是工作区名或 id (`--workspace wsB "任务"` 与 `--workspace=wsB` 一样); 放在最后不带值是用法错误 (退出码 2)
- `reply` 只给 message_id 时按本令牌发出的消息找会话; 回复好了 stdout 打印全文; 还没好时 stdout 什么也不打, stderr `# 还没回复 (search 进行中); hxoa cloud wait m8`, 退出码 5
- `log` 每条只显示前 3 行, 后面是 `… (+N 行, --full 看全文)`; `--full` 全部显示
- `--wait N` 阻塞到回复或 N 秒, 超过 50 秒时客户端分轮等; 没等到退出码 5, 提示 `hxoa cloud wait <message_id>` 续等
- `wait` 完成后逐条打印全文 (`── m8 Hark acc1/s1` 一行, 然后回复); 还有没回复的退出码 5

例: 派一个云 Agent 去另一个工作区干活, 边做别的边等

```
$ hxoa cloud workspaces
$ hxoa cloud new hark1 --title 修登录页 --workspace wsB "登录页校验有 bug, 修好并跑测试"
m2
# 给云 Agent 建了连接令牌 cf863419, 不用时到面板删掉
# 会话 acc1/s1, message_id m2
$ hxoa ...任何命令...
# 云 Agent Hark (acc1/s1) 定了计划:
#   p1 读登录页代码
#   p2 修校验
# 理解有偏差就现在纠正: hxoa cloud send acc1/s1 "..."
$ hxoa cloud status acc1/s1
$ hxoa cloud wait m2 --wait 600
```

## A2A

A2A 协议 0.3 的 JSON-RPC 传输, 一个云 Agent 一个端点, 鉴权同 Agent 接口; 只有 Agent Card 从本机直连 (不经隧道或代理) 时不要令牌:

| 方法 路径 | 说明 |
| --- | --- |
| `GET /a2a/{gw}/{agent}/.well-known/agent-card.json` | Agent Card: `name`, `description`, `url` (下面的端点), `protocolVersion: "0.3.0"`, `capabilities: {streaming: true, pushNotifications: true}`, `defaultInputModes/defaultOutputModes: ["text/plain"]`, `skills: [{id: "chat"}]`, `securitySchemes: {bearer}` |
| `POST /a2a/{gw}/{agent}` | JSON-RPC 2.0 |

- `message/send`: `params.message.parts` 里的 text 拼成正文; 没有 `contextId` 时新建会话 (先发连接提示, 任务作第二条, Task 对应任务那条; `message.metadata.workspace` 或 `params.metadata.workspace` 同 `workspace` 选工作区, 不给是调用者自己的, `false` 不发令牌), 有就发到那个会话; `configuration.blocking` 为 true 时等回复 (最多 50 秒, 没等到返回 `working`); `configuration.pushNotificationConfig` 同下面的 set; 结果是 Task
- A2A 发出的消息同样记跟踪项, 归调用的令牌 (回复到了它下一次 hxoa 调用也有提示), 派出去的云 Agent 用 A2A 接着自己开的会话也凭这个
- `message/stream`: 同上, 以 SSE 返回: 先一个 Task, 之后回复或对方进度每变一次一个 `status-update` (`working`, 消息是目前的回复, 后面一行 `进度: 工具 search 进行中; ▶p1 读代码 ...`: 各工具和状态, 派出的云 Agent 的计划与最后操作; 什么都还没有时没有消息), 最后 `artifact-update` 和 `final: true` 的 `completed` (或 `failed`); 最长 30 分钟, 到时以 `working` 的 `final: true` 结束; 约每 15 秒一行 SSE 注释保活
- `tasks/resubscribe`: `{id}`, SSE, 先当前 Task, 之后同 `message/stream`; 任务已结束时紧跟一个 final `status-update` 就完
- `tasks/get`: `{id}` → Task; `tasks/cancel`: `{id}` → 转 stop, 成功后 `canceled`
- `tasks/pushNotificationConfig/set`: `{taskId, pushNotificationConfig: {url, token?, authentication?: {schemes, credentials}}}`, url 只收 http / https; 任务状态或进度每变一次 hxoad 把 Task POST 到 url (头 `X-A2A-Notification-Token: <token>`, 有 credentials 时 `Authorization: <schemes[0]> <credentials>`), 失败重试 3 次, 按顺序, 最后一次总是终态; 设的时候任务已结束就立即推一次; `tasks/pushNotificationConfig/get`: `{id}` → 同形状
- 映射: `contextId` = BotArk 会话 id, Task `id` = 发出那条的 message_id; task 表在内存, 最多 1000 条, 重启后 `-32001`
- task 只属于建它的令牌和端点: 别的令牌, 或别的 `/a2a/{gw}/{agent}` 上的 `tasks/get`, `tasks/cancel`, `tasks/resubscribe`, `tasks/pushNotificationConfig/*` 都是 `-32001`
- `status.timestamp` 是 RFC 3339 UTC, 如 `2027-01-01T16:03:00Z`
- Task 状态: 等回复 `working`, 有回复且不再 pending `completed` (回复放 `artifacts[0].parts` 与 `status.message`), BotArk 报错 `failed`, stop 后 `canceled`
- 错误码: 参数 `-32602`, 方法不存在 `-32601`, 任务不存在 `-32001`, 不支持取消 `-32002`, 上游错误 `-32603` 并在 `data` 带状态码; 分组没开放与账号锁定也是 `-32603`

## 用量

- 每条在用的网关一条常驻事件流; 读不出网, 除了每个会话的第一次读, 重连与失步后的重读
- 每个有待回复消息的会话每 60 秒一次对账读; 事件流断着时每 10 秒一次
- 一次发送 1 次出网 (会话还没缓存时先读一次)
- 额度: 每个账号每回合结束或状态变化后, 下次读时 1 次; 否则最多每 60 秒 1 次, 且只在有人读 (面板, `status`) 时

## 测试用的假 BotArk

`internal/cloudagent/botarkfake`: 内存里的 BotArk REST v1 与事件流; `FAKE_BOTARK_ADDR=127.0.0.1:17170 FAKE_BOTARK_TOKEN=bak_x go test ./internal/cloudagent/botarkfake -run TestServe` 起一个; 控制口都用 `POST /_fake/<名>`: `step`, `drop?n=`, `lose`, `kill`, `down?on=1|0`, `lock?account=`, `status?account=&status=`, `groups` (hark1 进分组 工作, 加 Dot dot1/acc2 进分组 私人), `hark?on=1|0` (发送像 BotArk 的 Hark: 回复 id 当 message_id, 空占位, 结论, 报告各一条, 前后有 activity), `fail502?account=&on=1|0` (给这个账号建会话时答 Cloudflare 的 `error code: 502`), `accounts?n=` (加 n 个账号 bulk1.., 各配一个 Agent 进分组 批量), `calls` (单账号额度记作 `GET quota/<账号>`); `TestServe` 给 acc1 额度 1880/2000 与 9.4M/12M, 每次回复 `dailyUsed` 加 40; 别的名字 404 并列出这些, 非 POST 405
