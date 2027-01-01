# 云 Agent 插件

hxoad 内置的可选插件: 把 BotArk 的 REST v1 封成 `hxoa cloud` 命令和 A2A 端点, 本机 Agent 和远端 AI 都能用它调度 BotArk 上的云 Agent (Hark, Grok, Dot, Mmai, Hermes)。对应 HX-AIOA 的云 Agent 网关 (HX-AIOA `docs/api/cloud-agent.md`), 接口形状尽量一致

## 开关

- 默认关, 开关在 hxoad 全局, 开了对所有工作区和连接生效
- 关着时 `/v1/cloud/*` 与 `/a2a/*` 一律 404, `code: not_found`, 正文 `云 Agent 插件没开: 到面板「云 Agent」页 打开`
- 配置存数据目录的 `cloud-agent.json` (0600):

```json
{
  "enabled": true,
  "gateways": [
    { "id": "g1a2b3", "name": "botark", "base": "http://127.0.0.1:17170", "token": "bak_...", "added_at": 1767000000 }
  ]
}
```

- `base` 只收 http / https, 不带账号, 查询串和锚点; 可以带路径前缀; 最多 20 条
- `token` 是 BotArk 的 API 密钥, 任何接口都不返回它, 日志不打它

## 面板接口 (只在本机面板)

| 方法 路径 | 说明 |
| --- | --- |
| `GET /api/cloud-agent` | `{enabled, gateways: [{id, name, base, added_at}]}`; `?health=1` 时每条并行探一次 `/api/v1/health`, 带 `health: {ok, version?}` 或 `error` |
| `PUT /api/cloud-agent` | `{enabled}` 开关 |
| `POST /api/cloud-agent/gateways` | `{name, base, token}` 新增; 先探 `/api/v1/health` 与 `/api/v1/workspace` (令牌有效) 才保存 |
| `PATCH /api/cloud-agent/gateways/{id}` | `{name?, base?, token?}` |
| `DELETE /api/cloud-agent/gateways/{id}` | 删除 |

## 初始化提示词

- 新建会话时第一条消息是初始化提示词, 模板是提示词编辑器里新的一段 `cloud` (`prompts/cloud.md`), 和连接提示的各段在同一处改
- 变量: `{{agent_name}}` 云 Agent 名, `{{session_title}}` 会话标题, `{{connect}}` hxoa 连接提示 (只有带 `--workspace` 时才有, 否则为空)
- 带 `--workspace` 时 hxoad 为调用者自己的工作区新建一个连接令牌 (身份 `cloud-<Agent 名>`), 只读与开放目录照抄调用者的令牌, 不能给别的工作区发令牌; `{{connect}}` 是这个令牌的完整连接提示
- 同时给了用户消息时, 初始化提示词和它拼成一条发出 (中间一行 `---`), 只占一个回合

## Agent 接口 (hxoa 令牌)

都要 hxoa 连接令牌 (Bearer), 走隧道或本机 7070。`gw` 是网关 id 或名字, 只有一条网关时可省; 有多条而没给时报错并列出各条

| 方法 路径 | 说明 |
| --- | --- |
| `GET /v1/cloud/gateways` | `{gateways: [{id, name, base}]}` |
| `GET /v1/cloud/agents?gw=` | `{agents: [{id, name, platform, account, session?, session_title?, status?}]}`, 取自 BotArk `/api/v1/bots` |
| `GET /v1/cloud/sessions?gw=&account=` | `{sessions: [{id, title?, status?}]}`, 取自 `/api/v1/accounts/{account}/projects` |
| `POST /v1/cloud/sessions` | `{gw?, agent? \| account?, title?, workspace?: bool, init?: bool (默认 true), text?, wait?}` 新建会话并发初始化提示词 → `{account, session, message_id, token_id?, pending, reply?}` |
| `POST /v1/cloud/send` | `{gw?, agent? \| account?, session?, text, wait?}` → `{account, session, message_id, pending, reply?}`; 不给 session 时发到 Agent 当前会话 |
| `GET /v1/cloud/reply?gw=&account=&session=&message_id=&wait=` | `{pending, reply?}` |
| `GET /v1/cloud/messages?gw=&account=&session=&limit=` | `{messages: CloudMessage[]}`, 默认 50, 最多 200 |
| `POST /v1/cloud/stop` | `{gw?, account, session}` 转 BotArk 同路径 stop; BotArk 没有这个接口时 `{ok: false, unsupported: true}` |

- `POST /v1/cloud/sessions` 的 `agent` 先按 Agent id / 名字找, 找不到再当账号 (取用这个账号的 Agent 名做 `{{agent_name}}`); 找不到时错误里列出可用的 Agent
- `wait` 是秒数, 服务端最多等 50 秒, 每 3 秒取一次会话消息; 客户端要等更久就循环调 `reply`
- 回复按 `message_id` 精确匹配 (同 HX-AIOA): 这个 id 本身是 Agent 的回复就用它; 是发出的消息就取紧跟其后的第一条 Agent 消息, 中间隔了别的用户消息不算; 回复里还有进行中的工具或状态时 `pending: true` 并带目前的 `reply`
- `CloudMessage` 是 `{id, role: "user" | "assistant", text, tools?: [{name, status, summary?}], created_at?}`
- BotArk 的 400 / 401 / 403 / 404 / 409 / 429 原样透传, 错误 code 为 `cloud_agent`; 其余 502; 单次出网 20 秒超时

## hxoa cloud

```
hxoa cloud gateways
hxoa cloud agents [-g 网关]
hxoa cloud sessions <账号>
hxoa cloud new <Agent|账号> [--title T] [--workspace] [--no-init] [--wait 秒] [消息]
hxoa cloud send <目标> <消息> [--wait 秒]       消息为 - 时读 stdin
hxoa cloud reply <目标> <message_id> [--wait 秒]
hxoa cloud log <目标> [-n 条]
hxoa cloud stop <目标>
```

- 目标是 Agent id (发到它当前会话), 或 `<账号>/<会话>`
- 默认只打印文本; `--json` 打印原始 JSON
- `--wait` 超过 50 秒时客户端循环调 `reply`, 等到回复或超时; 超时退出码 5 并打印 message_id, 之后用 `reply` 续等

## A2A

实现 A2A 协议 0.3 的 JSON-RPC 传输, 一个云 Agent 一个端点:

| 方法 路径 | 说明 |
| --- | --- |
| `GET /a2a/{gw}/{agent}/.well-known/agent-card.json` | Agent Card: `name`, `description`, `url` (下面的端点), `protocolVersion: "0.3.0"`, `capabilities: {streaming: true}`, `defaultInputModes/defaultOutputModes: ["text/plain"]`, `skills: [{id: "chat", name: "对话"}]`, `securitySchemes: {bearer: {type: "http", scheme: "bearer"}}` |
| `POST /a2a/{gw}/{agent}` | JSON-RPC 2.0 |

- 鉴权同 Agent 接口 (hxoa 令牌)
- `message/send`: `params.message.parts` 里的 text 拼成正文; 没有 `contextId` 时新建会话 (带初始化提示词, 同 `POST /v1/cloud/sessions`), 有就发到那个会话; `configuration.blocking` 为 true 时等到回复 (最多 50 秒, 没等到返回 `working` 的 Task); 结果是 Task
- `message/stream`: 同上, 以 SSE 返回: 先一个 Task, 之后每次回复变化一个 `status-update` (`state: working`, 带目前的回复), 最后一个带 `artifact-update` 和 `final: true` 的 `completed` (或 `failed`); 最长等 30 分钟, 到时还没回复就以 `working` 的 `final: true` 结束, 之后用 `tasks/get` 续查; 等待中约每 15 秒一行 SSE 注释保活
- `tasks/get`: `{id}` → Task; `tasks/cancel`: `{id}` → 转 stop, 成功后 `canceled`
- 映射: `contextId` = BotArk 会话 id, Task `id` = 发出那条的 message_id, 账号取 Agent 的 `activeAccountId`; hxoad 在内存记 task → (账号, 会话), 最多 1000 条, 重启后 `tasks/get` 回 `-32001 TaskNotFound`
- Task 状态: 等回复 `working`, 有回复且不再 pending `completed` (回复放 `artifacts[0].parts` 与 `status.message`), BotArk 报错 `failed`, stop 后 `canceled`
- 错误码: 参数 `-32602`, 方法不存在 `-32601`, 任务不存在 `-32001`, 不支持取消 `-32002`, 上游错误 `-32603` 并在 `data` 带 BotArk 的状态码

## 用量

- 不常驻, 不轮询, 不挂长连接; 只在调用方要求等回复时每 3 秒取一次会话消息
- 一次发送是 1 到 2 次出网 (发, 必要时先取 bots 找账号)
