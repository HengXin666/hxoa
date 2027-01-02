// Dev fixture for a BotArk gateway's groups, accounts and quota (GET .../workspace, PUT .../groups).
const H = 3600;

type Quota = {
  id: string;
  label: string;
  used: number;
  limit: number;
  unit: string;
  percent: number;
  reset_at?: number;
};

const q = (id: string, label: string, used: number, limit: number, unit: string, resetIn?: number): Quota => ({
  id,
  label,
  used,
  limit,
  unit,
  percent: Math.round((used / limit) * 1000) / 10,
  reset_at: resetIn === undefined ? undefined : Math.floor(Date.now() / 1000) + resetIn,
});

function groups() {
  return [
    {
      id: "grp-main",
      name: "主力",
      agents: [
        {
          id: "ag-hark",
          name: "Hark",
          platform: "hark",
          account: "acc-hark-1",
          reconnect_session: "proj-7f3a",
          reconnectable: true,
          auto_reconnects: 2,
        },
        { id: "ag-grok", name: "Grok", platform: "grok", account: "acc-grok" },
        { id: "ag-dot", name: "Dot", platform: "dot", account: "acc-hark-2", reconnect_session: "proj-91c0", reconnectable: true },
      ],
      accounts: [
        {
          id: "acc-hark-1",
          name: "hark-main@example.com",
          platform: "hark",
          status: "active",
          locked_remote: false,
          quota: [q("msg", "消息", 1880, 2000, "条", 5 * H + 1200), q("tok", "Token", 9.4e6, 1e7, "tokens", 3 * 24 * H)],
        },
        {
          id: "acc-hark-2",
          name: "hark-spare@example.com",
          platform: "hark",
          status: "active",
          locked_remote: true,
          quota: [q("msg", "消息", 420, 2000, "条", 5 * H + 1200)],
        },
        {
          id: "acc-grok",
          name: "grok-team",
          platform: "grok",
          status: "limited",
          locked_remote: false,
          quota: [q("req", "请求", 97, 100, "次", 40 * 60), q("img", "图片", 12, 50, "张", 20 * H)],
        },
      ],
    },
    {
      id: "grp-lab",
      name: "实验",
      agents: [
        { id: "ag-mmai", name: "Mmai", platform: "mmai", account: "acc-mmai", reconnect_session: "proj-2b44", auto_reconnects: 1 },
        {
          id: "ag-hermes",
          name: "Hermes",
          platform: "hermes",
          account: "acc-hermes",
        },
      ],
      accounts: [
        {
          id: "acc-mmai",
          name: "mmai-lab",
          platform: "mmai",
          status: "active",
          locked_remote: false,
          quota: [q("credit", "积分", 310.5, 500, "credits", 6 * 24 * H)],
        },
        {
          id: "acc-hermes",
          name: "hermes-lab",
          platform: "hermes",
          status: "error",
          locked_remote: false,
          quota: [],
          quota_error: "GET https://hermes.example.com/v1/usage: 401 Unauthorized",
        },
      ],
    },
  ];
}

/** Returns a handler for one gateway's workspace; the allowlist persists for the dev session */
export function cloudWorkspace() {
  // null = all groups allowed; starts restricted to the main group
  let allow: string[] | null = ["grp-main"];
  let at = Math.floor(Date.now() / 1000) - 7 * 60;
  const body = () => ({
    ok: true,
    groups: groups().map((g) => ({
      ...g,
      allowed: allow === null || allow.includes(g.id),
    })),
    ungrouped: {
      id: "ungrouped",
      name: "未分组",
      allowed: true,
      agents: [],
      accounts: [
        {
          id: "acc-free",
          name: "trial@example.com",
          platform: "dot",
          status: "disabled",
          locked_remote: false,
          quota: [q("msg", "消息", 0, 50, "条")],
        },
      ],
    },
    quota_at: at,
  });
  return (method: string, path: "workspace" | "groups", query: string, payload: { groups?: string[] | null }) => {
    if (method === "PUT" && path === "groups") allow = payload.groups ?? null;
    if (query.includes("refresh=1")) at = Math.floor(Date.now() / 1000);
    return body();
  };
}

/** POST /api/cloud-agent/reconnect: Hark resends with its old token, Dot gets a new one, anything else fails */
export function cloudReconnect(body: { gateway?: string; account?: string; session?: string }) {
  const base = { ok: true, account: body.account, session: body.session, message_id: "msg-5521", task_id: "task-0c81" };
  if (body.account === "acc-hark-1") return { status: 200, body: { ...base, resume_of: "task-0b17", token_id: "tok-a1", reissued: false } };
  if (body.account === "acc-hark-2") return { status: 200, body: { ...base, token_id: "tok-b9", reissued: true } };
  return { status: 409, body: { ok: false, error: `会话 ${body.session ?? ""} 不是 hxoad 颁的令牌, 不能重接`, code: "not_reconnectable" } };
}
