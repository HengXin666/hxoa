// Dev-only GET /api/activity fixture: 5 agents in 2 workspaces covering every state; kept outside src/.
import type { Activity, AgentActivity } from "../src/lib/api";

type Rec = AgentActivity["recent"][number];
const MIN = 60_000;

/** Deterministic pseudo-random so screenshots are stable. */
function rng(seed: number) {
  let s = seed;
  return () => (s = (s * 1103515245 + 12345) % 2147483648) / 2147483648;
}

/** Builds `recent` (newest first) and `spark` from a script of [minutesAgo, op, act, target, durMs?, ok?]. */
function history(now: number, script: [number, string, string, string, number?, boolean?][]) {
  const recent: Rec[] = script
    .map(([m, op, act, target, dur, ok], i) => ({
      id: Math.round(now / 1000) * 100 + i,
      at: new Date(now - m * MIN).toISOString(),
      op,
      ...(act ? { act } : {}),
      target,
      ...(dur != null ? { dur, ok: ok ?? true } : {}),
    }))
    .sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
    .slice(0, 40);
  return recent;
}

function spark(now: number, recent: Rec[], seed: number, busy: [number, number][]) {
  const r = rng(seed);
  const out = Array.from({ length: 30 }, () => 0);
  for (const x of recent) {
    const i = 29 - Math.floor((now - Date.parse(x.at)) / MIN);
    if (i >= 0 && i < 30) out[i]++;
  }
  // background reads that fell out of `recent`
  for (const [from, to] of busy) for (let m = to; m <= from; m++) if (29 - m >= 0) out[29 - m] += Math.floor(r() * 4);
  return out;
}

const iso = (now: number, m: number) => new Date(now - m * MIN).toISOString();

/** Times are laid out relative to `anchor`; `now` is the server clock, so timers advance between polls. */
export function activityFixture(anchor = Date.now(), clock = Date.now()): Activity {
  const now = anchor;
  const agents: AgentActivity[] = [];
  const lane = (a: Omit<AgentActivity, "ckpts" | "fails" | "attention" | "links"> & Partial<Pick<AgentActivity, "links">>) =>
    agents.push({ ckpts: 0, fails: 0, attention: [], links: [], ...a });

  const uiRecent = history(now, [
    [0.3, "ckpt", "", "[hxoa-panel-ui] lane 卡片和并行时间轴写完, 开始 build"],
    [0.6, "write", "", "web/ui/src/components/activity/ParallelTimeline.tsx"],
    [1.1, "write", "", "web/ui/src/components/activity/AgentLane.tsx"],
    [2.4, "exec", "", "npm run check", 18_400, true],
    [3.2, "read", "", "web/ui/src/pages/Dashboard.tsx"],
    [4.0, "write", "", "web/ui/src/lib/api.ts"],
    [5.5, "exec", "", "npm run check", 9_800, false],
    [6.8, "grep", "", "useInterval web/ui/src"],
    [9.1, "write", "", "web/ui/src/components/activity/Timeline.tsx"],
    [11.0, "write", "", "web/ui/src/components/activity/PlanProgress.tsx"],
    [12.5, "ckpt", "", "[hxoa-panel-ui] 组件拆分定了, 先写 types"],
    [14.0, "read", "", "web/ui/src/components/observe/ObserveView.tsx"],
    [15.2, "read", "", "web/ui/src/components/NetworkView.tsx"],
    [17.0, "exec", "", "git switch -c feat/activity-ui", 420, true],
    [19.5, "cat", "", "/tmp/activity-contract.md"],
  ]);
  lane({
    id: "t1:panel-ui",
    ws: "hxoa",
    home: false,
    tok: "t1",
    label: "hark",
    agent: "panel-ui",
    state: "working",
    current: { op: "exec", target: "npm run build && node shoot.mjs /tmp/a.png http://127.0.0.1:5173/activity", since: iso(now, 7.05) },
    plan: {
      steps: ["读契约和现有面板风格", "加 Activity 类型和轮询", "lane 卡片组件", "并行时间轴与汇总条", "dev mock 和截图", "提交并推送"],
      done: 3,
      at: iso(now, 13),
    },
    ckpt: { phase: "impl", decision: "[hxoa-panel-ui] lane 卡片和并行时间轴写完, 开始 build", at: iso(now, 0.3) },
    ops: 214,
    writes: 37,
    files: [
      "web/ui/src/components/activity/ParallelTimeline.tsx",
      "web/ui/src/components/activity/AgentLane.tsx",
      "web/ui/src/lib/api.ts",
      "web/ui/src/components/activity/Timeline.tsx",
      "web/ui/src/components/activity/PlanProgress.tsx",
      "web/ui/src/components/activity/NowDoing.tsx",
      "web/ui/src/components/activity/Sparkline.tsx",
      "web/ui/src/pages/Dashboard.tsx",
      "web/ui/vite.config.ts",
      "web/ui/dev/activity-fixture.ts",
    ],
    repos: ["AI/hxoa"],
    started: iso(now, 42),
    last: iso(now, 0.3),
    recent: uiRecent,
    spark: spark(now, uiRecent, 7, [
      [28, 20],
      [16, 2],
    ]),
  });

  const goRecent = history(now, [
    [0.15, "write", "", "internal/server/activity.go"],
    [0.9, "exec", "", "go vet ./...", 3_100, true],
    [1.6, "write", "", "internal/server/activity_test.go"],
    [3.0, "read", "", "internal/server/events.go"],
    [4.5, "ckpt", "", "[hxoa-activity-api] 注册表 key=(tok, agent), 启动回放两天 jsonl"],
    [6.0, "read", "", "internal/server/admin.go"],
    [7.5, "gate", "", ".hxoa/checks.yml: go test", 21_000, true],
    [8.0, "git", "commit", "feat(server): Event 记 agent"],
    [10.2, "write", "", "internal/server/events.go"],
  ]);
  lane({
    id: "t1:go-api",
    ws: "hxoa",
    home: false,
    tok: "t1",
    label: "hark",
    agent: "go-api",
    state: "working",
    current: { op: "exec", target: "go test ./internal/server/... -run Activity -count=1", since: iso(now, 0.7) },
    plan: { steps: ["Event 加 agent 字段", "ckpt plan / --step", "内存注册表与回放", "GET /api/activity", "admin 接口", "测试"], done: 2, at: iso(now, 25) },
    ckpt: { phase: "plan", decision: "[hxoa-activity-api] 注册表 key=(tok, agent), 启动回放两天 jsonl", at: iso(now, 4.5) },
    ops: 96,
    writes: 14,
    files: ["internal/server/activity.go", "internal/server/activity_test.go", "internal/server/events.go", "cmd/hxoa/main.go"],
    repos: ["AI/hxoa"],
    started: iso(now, 27),
    last: iso(now, 0.15),
    recent: goRecent,
    spark: spark(now, goRecent, 11, [[26, 11]]),
  });

  const codexRecent = history(now, [
    [8.2, "ckpt", "", "README 的并行说明改完, 等用户看"],
    [9.0, "write", "", "README.md"],
    [10.5, "exec", "", "markdownlint README.md", 1_200, true],
    [12.0, "read", "", "docs/agents.md"],
    [21.0, "read", "", "README.md"],
  ]);
  lane({
    id: "t2:",
    ws: "hxoa",
    home: false,
    tok: "t2",
    label: "codex",
    agent: "",
    state: "idle",
    ckpt: { phase: "verify", decision: "README 的并行说明改完", result: "等用户看", at: iso(now, 8.2) },
    ops: 31,
    writes: 3,
    files: ["README.md"],
    repos: ["AI/hxoa"],
    started: iso(now, 23),
    last: iso(now, 8.2),
    recent: codexRecent,
    spark: spark(now, codexRecent, 3, [[22, 19]]),
  });

  const docsRecent = history(now, [
    [0.5, "ckpt", "", "[home-docs] 架构说明里补了活动注册表一节"],
    [0.8, "git", "push", "origin main"],
    [1.0, "git", "commit", "docs: hxoa 实时活动契约"],
    [1.4, "write", "", "docs/hxoa/activity.md"],
    [2.2, "write", "", "docs/hxoa/README.md"],
    [5.0, "read", "", "docs/hxoa/architecture.md"],
  ]);
  lane({
    id: "t1:docs",
    ws: "HX-Home",
    home: true,
    tok: "t1",
    label: "hark",
    agent: "docs",
    state: "working",
    plan: { steps: ["读现有架构说明", "写活动契约", "更新索引", "提交推送", "回报"], done: 5, at: iso(now, 15) },
    ckpt: { phase: "done", decision: "[home-docs] 架构说明里补了活动注册表一节", at: iso(now, 0.5) },
    ops: 58,
    writes: 6,
    files: ["docs/hxoa/activity.md", "docs/hxoa/README.md"],
    repos: ["HX-Home"],
    started: iso(now, 15),
    last: iso(now, 0.5),
    recent: docsRecent,
    spark: spark(now, docsRecent, 5, [[14, 6]]),
  });

  const revRecent = history(now, [
    [48, "ckpt", "", "review 通过, 两处命名建议已记"],
    [52, "read", "", "notes/ledger.md"],
    [55, "write", "", "notes/review-1204.md"],
  ]);
  lane({
    id: "t3:reviewer",
    ws: "HX-Home",
    home: true,
    tok: "t3",
    label: "aegis",
    agent: "reviewer",
    state: "quiet",
    ckpt: { phase: "review", decision: "review 通过, 两处命名建议已记", at: iso(now, 48) },
    ops: 12,
    writes: 1,
    files: ["notes/review-1204.md"],
    repos: ["HX-Home"],
    started: iso(now, 70),
    last: iso(now, 48),
    recent: revRecent,
    spark: Array.from({ length: 30 }, () => 0),
  });

  const rank = { working: 0, idle: 1, quiet: 2 };
  agents.sort((a, b) => rank[a.state] - rank[b.state] || Date.parse(b.last) - Date.parse(a.last));
  return { now: new Date(clock).toISOString(), agents };
}
