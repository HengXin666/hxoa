// Dev-only GET /api/activity fixture: 11 sessions in 3 workspaces covering every state; kept outside src/.
import type { Activity, ActPhase, AgentActivity } from "../src/lib/api";
import { DIAGRAM, mainPlan, pendingSpec } from "./activity-plan";
import { fixtureSteps } from "./activity-steps";
import { monitorLanes } from "./activity-monitor";
import { placeLanes } from "./activity-tree";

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
// hxoad's view of each workspace root's `git remote -v`: GitHub, a second remote behind +N, a non-GitHub host
const gh = (name: string, repo: string) => ({ name, url: `git@github.com:${repo}.git`, host: "github.com", path: repo, repo, web: `https://github.com/${repo}` });
const REMOTES: Activity["remotes"] = {
  hxoa: [gh("origin", "HengXin666/hxoa"), gh("fork", "lolioa/hxoa"), { name: "vps", url: "ssh://git@vps.lolioa.com/srv/git/hxoa.git", host: "vps.lolioa.com", path: "srv/git/hxoa" }],
  "HX-Home": [gh("origin", "HengXin666/HX-Home")],
  "HX-AIOA": [{ name: "origin", url: "https://gitea.lolioa.com/hx/HX-AIOA.git", host: "gitea.lolioa.com", path: "hx/HX-AIOA" }],
};

export function activityFixture(anchor = Date.now(), clock = Date.now()): Activity {
  const now = anchor;
  const agents: AgentActivity[] = [];
  type LaneIn = Omit<AgentActivity, "ckpts" | "fails" | "attention" | "links" | "phases" | "reviews" | "reworks" | "steps"> &
    Partial<Pick<AgentActivity, "links" | "phases" | "reviews" | "reworks" | "steps">>;
  const lane = (a: LaneIn) => agents.push({ ckpts: 0, fails: 0, attention: [], links: [], phases: [], reviews: 0, reworks: 0, steps: [], ...a });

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

  // phases per lane: [phase, from minutes ago, to minutes ago, detail, fails?, hint?]
  type P = [ActPhase["phase"], number, number, string, number?, boolean?];
  const phases = (list: P[]): ActPhase[] =>
    list.map(([phase, from, to, detail, fail, hint]) => ({
      phase,
      start: iso(now, from),
      end: iso(now, to),
      n: Math.max(1, Math.round((from - to) * 1.7)),
      detail,
      ...(fail ? { fail } : {}),
      ...(hint ? { hint } : {}),
    }));
  const PH: Record<string, { phases: ActPhase[]; reviews?: number; reworks?: number }> = {
    "t1:panel-ui": {
      phases: phases([
        ["read", 24, 18.5, "web/ui/src/pages/Dashboard.tsx"],
        ["code", 18, 7.2, "web/ui/src/components/activity/ParallelTimeline.tsx"],
        ["verify", 7.05, 0.3, "npm run build && node shoot.mjs /tmp/a.png", 1],
      ]),
    },
    "t1:go-api": {
      phases: phases([
        ["read", 27, 21, "internal/server/activity.go"],
        ["code", 21, 12.5, "internal/server/activity_phase.go"],
        ["verify", 12, 10.4, "go test ./internal/server/...", 1],
        ["code", 10, 1, "internal/server/activity_phase.go"],
        ["verify", 0.7, 0.15, "go test ./internal/server/... -run Activity -count=1"],
      ]),
    },
    "t2:": {
      phases: phases([
        ["read", 23, 19, "docs/PROTOCOL.md"],
        ["code", 19, 9.5, "internal/proto/activity.go"],
        ["blocked", 8.2, 8.2, "等你确认: phases 字段名要不要跟 observe 的 stage 统一", 0, true],
      ]),
    },
    "t1:docs": {
      phases: phases([
        ["read", 15, 9, "wiki/hxoa/index.md"],
        ["code", 9, 0.5, "wiki/hxoa/observe/activity-lanes.md"],
      ]),
    },
    "t3:reviewer": {
      phases: phases([
        ["read", 70, 66, "notes/review-1204.md"],
        ["review", 66, 48, "盲审 hxoa#41 第 1 轮", 0, true],
      ]),
      reviews: 1,
    },
  };
  for (const a of agents) Object.assign(a, PH[a.id] ?? {});

  // the orchestrator: two blind-review rounds sent it back twice, now waiting on CI
  lane({
    id: "t1:",
    ws: "hxoa",
    home: false,
    tok: "t1",
    label: "hark",
    agent: "",
    state: "working",
    current: { op: "exec", target: "gh pr checks 41 --watch", since: iso(now, 5.5) },
    ops: 214,
    writes: 31,
    files: ["internal/server/activity_phase.go"],
    repos: ["infra/hxoa"],
    started: iso(now, 118),
    last: iso(now, 0.4),
    recent: [],
    spark: Array.from({ length: 30 }, (_, i) => (i > 22 ? 1 : 0)),
    links: [
      {
        repo: "HengXin666/hxoa",
        num: 41,
        kind: "pr",
        title: "实时活动阶段泳道",
        state: "open",
        url: "https://github.com/HengXin666/hxoa/pull/41",
        at: iso(now, 6),
      },
    ],
    phases: phases([
      ["read", 118, 109, "issue #37, internal/server/events_flow.go", 0, true],
      ["code", 109, 93, "internal/server/activity_phase.go"],
      ["verify", 93, 89, "go test ./..."],
      ["ship", 89, 86, "gh pr create --title ... --body 'Closes #37'"],
      ["review", 86, 61, "盲审 第 1 轮", 0, true],
      ["rework", 60, 44, "internal/server/activity_phase.go"],
      ["verify", 44, 40, "go test ./...", 1],
      ["ship", 40, 37, "git push"],
      ["review", 37, 21, "盲审 第 2 轮", 0, true],
      ["rework", 20, 10, "web/ui/src/components/activity/PhaseLanes.tsx"],
      ["verify", 10, 6.5, "npm run build"],
      ["ship", 6, 0.4, "gh pr checks 41 --watch"],
    ]),
    reviews: 2,
    reworks: 2,
  });

  // pushed, then went silent with nothing running
  lane({
    id: "t4:",
    ws: "hxoa",
    home: false,
    tok: "t4",
    label: "claude",
    agent: "",
    state: "idle",
    ops: 58,
    writes: 9,
    files: ["internal/wsync/scan.go"],
    repos: ["infra/hxoa"],
    started: iso(now, 52),
    last: iso(now, 14),
    recent: [],
    spark: Array.from({ length: 30 }, (_, i) => (i < 16 ? 2 : 0)),
    links: [
      {
        repo: "HengXin666/hxoa",
        num: 39,
        kind: "pr",
        title: "wsync 冲突重放",
        state: "open",
        url: "https://github.com/HengXin666/hxoa/pull/39",
        at: iso(now, 15),
      },
    ],
    phases: phases([
      ["read", 52, 45, "docs/SYNC.md"],
      ["code", 45, 22, "internal/wsync/scan.go"],
      ["verify", 22, 17, "go test ./internal/wsync/..."],
      ["ship", 16.5, 14, "git push -u origin fix/39-wsync-replay"],
    ]),
  });

  // two more quiet-ish lanes so the overview shows a realistic spread
  const small = (
    id: string,
    agent: string,
    tok: string,
    ws: string,
    home: boolean,
    state: AgentActivity["state"],
    last: number,
    ph: Parameters<typeof phases>[0],
  ) =>
    lane({
      id,
      ws,
      home,
      tok,
      label: tok === "t5" ? "codex" : "hark",
      agent,
      state,
      ops: 40,
      writes: 4,
      files: [],
      repos: [],
      started: iso(now, ph[0][1]),
      last: iso(now, last),
      recent: [],
      spark: Array.from({ length: 30 }, (_, i) => (i > 20 ? 1 : 0)),
      phases: phases(ph),
    });
  small("t5:", "", "t5", "HX-Home", true, "working", 0.5, [
    ["read", 34, 26, "wiki/hxoa/observe/activity-phases.md"],
    ["code", 26, 0, "wiki/hxoa/observe/todo-plan.md"],
  ]);
  small("t2:ci", "ci", "t2", "hxoa", false, "idle", 6, [
    ["verify", 21, 9, "go test ./...", 1],
    ["rework", 9, 6, "internal/server/pstack_gate.go"],
  ]);

  for (const a of agents) a.steps = fixtureSteps(now, a);
  const main = agents.find((a) => a.id === "t1:")!;
  Object.assign(main, mainPlan(now));
  main.links.unshift({
    repo: "HengXin666/hxoa",
    num: 45,
    kind: "issue",
    title: "v2.18.0 计划随用户输入修订, 详情页对照计划和实际",
    state: "open",
    url: "https://github.com/HengXin666/hxoa/issues/45",
    at: iso(now, 112),
    diagram: DIAGRAM,
  });
  const api = agents.find((a) => a.id === "t1:go-api")!;
  api.spec = pendingSpec(now, api);

  placeLanes(now, agents);
  monitorLanes(now, agents);
  const rank = { working: 0, idle: 1, quiet: 2 };
  agents.sort((a, b) => rank[a.state] - rank[b.state] || Date.parse(b.last) - Date.parse(a.last));
  return { now: new Date(clock).toISOString(), agents, remotes: REMOTES };
}
