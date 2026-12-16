// Dev-only todo steps for the activity fixture: per-lane steps with stats shaped like hxoad's.
import type { ActPhase, ActStep, AgentActivity, StepStats } from "../src/lib/api";

const iso = (now: number, m: number) => new Date(now - m * 60_000).toISOString();

export type Spec = {
  write?: string[];
  read?: number;
  cmd?: number;
  test?: [string, number, number?][];
  build?: [string, number, number?][];
  commit?: number;
  rework?: number;
};

/** Stats shaped like hxoad's StepStats, from a short spec. */
export function stats(x: Spec): StepStats {
  const n: Record<string, number> = {};
  const top: NonNullable<StepStats["top"]> = {};
  if (x.write?.length) {
    n.write = x.write.length + 2;
    top.write = x.write.map((v, i) => ({ v, n: i === 0 ? 3 : 1 }));
  }
  if (x.read) {
    n.read = x.read + 3;
    top.read = Array.from({ length: Math.min(x.read, 12) }, (_, i) => ({
      v:
        ["AGENTS.md", "README.md", "internal/server/activity.go", "internal/server/events.go", "docs/PROTOCOL.md", "web/ui/src/lib/api.ts"][i % 6] +
        (i >= 6 ? `#${i}` : ""),
      n: 1 + (i % 3),
    }));
  }
  const checks = [...(x.test ?? []), ...(x.build ?? [])];
  for (const [k, list] of [
    ["test", x.test],
    ["build", x.build],
  ] as const) {
    if (!list?.length) continue;
    n[k] = list.reduce((t, [, c]) => t + c, 0);
    const f = list.reduce((t, [, , fl]) => t + (fl ?? 0), 0);
    if (f) n[`${k}_fail`] = f;
    top[k] = list.map(([v, c, fl]) => ({ v, n: c, ...(fl ? { fail: fl } : {}) }));
  }
  const cmds = (x.cmd ?? 0) + checks.reduce((t, [, c]) => t + c, 0);
  if (cmds) {
    n.cmd = cmds;
    top.cmd = [
      ...checks.map(([v, c, fl]) => ({ v: `nice -n 19 ionice -c3 ${v}`, n: c, ...(fl ? { fail: fl } : {}) })),
      { v: "git status --short", n: 2 },
      { v: "rg -n stepStats internal/", n: 1 },
    ];
  }
  if (x.commit) n.commit = x.commit;
  if (x.rework) n.rework = x.rework;
  return { n, top };
}

/** Mirrors hxoad's step summary. */
export function summary(st: StepStats): string {
  const top = st.top ?? {};
  const parts: string[] = [];
  const w = top.write ?? [];
  if (w.length) {
    const dirs = w.map((x) => x.v.split("/").slice(0, -1));
    let common = dirs[0];
    for (const d of dirs) common = common.slice(0, common.findIndex((p, i) => d[i] !== p) === -1 ? common.length : common.findIndex((p, i) => d[i] !== p));
    parts.push(`改 ${w.length} 个文件${common.length ? ` (${common.slice(-2).join("/")}/)` : ""}`);
  }
  for (const k of ["test", "build"])
    for (const x of (top[k] ?? []).slice(0, 2)) parts.push(`${x.v}${x.n > 1 ? ` ×${x.n}` : ""}${x.fail ? ` (${x.fail} 失败)` : ""}`);
  if (!parts.length) {
    if (top.read?.length) parts.push(`读 ${top.read.length} 个文件`);
    if (st.n.cmd) parts.push(`跑 ${st.n.cmd} 条命令`);
  }
  if (st.n.rework) parts.push(`返工 ${st.n.rework} 次`);
  if (st.n.commit) parts.push(`提交 ${st.n.commit} 次`);
  return parts.join(", ");
}

/** The lane's steps: a scripted todo for the lanes with checkpoints, its phases for the rest. */
export function fixtureSteps(now: number, lane: AgentActivity): ActStep[] {
  // [title, state, from minutes ago, to minutes ago (current: unused), phase, spec, note]
  type S = [string, ActStep["state"], number, number, ActPhase["phase"] | "", Spec, string?, ActStep["src"]?];
  const mk = (list: S[]): ActStep[] =>
    list.map(([title, state, from, to, phase, spec, note, src]) => {
      if (state === "pending") return { title, state, src: "plan" };
      const st = stats(spec);
      return {
        title,
        state,
        src: src ?? (state === "current" ? "plan" : "ckpt"),
        ...(phase ? { phase } : {}),
        start: iso(now, from),
        ...(state === "done" ? { end: iso(now, to) } : {}),
        ...(Object.keys(st.n).length ? { stats: st, summary: summary(st) } : {}),
        ...(note ? { note } : {}),
      };
    });
  const pend = (titles: string[]): S[] => titles.map((t) => [t, "pending", 0, 0, "", {}]);
  const STEPS: Record<string, () => ActStep[]> = {
    "t1:": () =>
      mk([
        ["mode: feature", "done", 118, 112, "read", { read: 9, cmd: 3 }, "feature"],
        ["Trace the affected subsystem", "done", 112, 104, "read", { read: 14, cmd: 6 }, "activity.go / events_hook.go 是唯一入口"],
        ["architect for the shape", "done", 104, 99, "read", { read: 4 }, "StepStats = n map + top 列表"],
        ["Write the throughput checkpoint as four todo items", "done", 99, 97, "read", { cmd: 1 }, "单 owner, 无扇出"],
        [
          "Delegate code-writing to a subagent",
          "done",
          97,
          60,
          "code",
          {
            write: [
              "internal/server/activity_steps.go",
              "internal/server/activity.go",
              "internal/server/activity_feed.go",
              "internal/server/events.go",
              "internal/server/events_hook.go",
              "internal/server/activity_steps_test.go",
            ],
            read: 8,
            cmd: 9,
            test: [["go test ./internal/server/...", 3, 1]],
            rework: 1,
          },
          "服务端 laneSteps 写完, go test 通过",
        ],
        [
          "Verify on the matching surface",
          "done",
          60,
          40,
          "verify",
          {
            write: ["web/ui/src/components/activity/TodoLanes.tsx", "web/ui/src/components/activity/StepFlow.tsx"],
            cmd: 4,
            build: [["npm run build", 2, 1]],
            test: [["node shoot.mjs --screenshot", 4]],
          },
          "亮暗截图核对",
        ],
        ["Rebase into small, ordered commits", "done", 40, 34, "ship", { cmd: 5, commit: 3 }, "3 个提交"],
        ["If the design is contested, interrogate before shipping", "done", 34, 21, "review", { read: 6, cmd: 2 }, "盲审通过, 改了 1 处命名"],
        ["Run Opening a PR", "current", 21, 0, "ship", { cmd: 6 }, "gh pr checks 41 --watch"],
      ]),
    "t1:go-api": () =>
      mk([
        [
          "Event 加 agent 字段",
          "done",
          27,
          21,
          "code",
          { write: ["internal/server/events.go"], read: 5, cmd: 2, test: [["go test ./internal/server/...", 1]] },
          "Event.Agent",
        ],
        [
          "ckpt plan / --step",
          "done",
          21,
          12.5,
          "code",
          { write: ["cmd/hxoa/ckpt.go", "internal/proto/activity.go"], read: 3, cmd: 3, build: [["go vet ./...", 1]] },
          "plan 按 ; 分步",
        ],
        [
          "内存注册表与回放",
          "current",
          12.5,
          0,
          "verify",
          {
            write: ["internal/server/activity.go", "internal/server/activity_feed.go", "internal/server/activity_test.go"],
            read: 4,
            cmd: 5,
            test: [["go test ./internal/server/...", 3, 1]],
          },
        ],
        ...pend(["GET /api/activity", "admin 接口", "测试"]),
      ]),
    "t1:panel-ui": () =>
      mk([
        ["读契约和现有面板风格", "done", 42, 33, "read", { read: 12, cmd: 2 }],
        [
          "加 Activity 类型和轮询",
          "done",
          33,
          24,
          "code",
          { write: ["web/ui/src/lib/api.ts", "web/ui/src/components/activity/useActivity.ts"], read: 3, cmd: 1, build: [["npm run check", 1]] },
        ],
        [
          "lane 卡片组件",
          "done",
          24,
          13,
          "code",
          {
            write: [
              "web/ui/src/components/activity/AgentCard.tsx",
              "web/ui/src/components/activity/NowDoing.tsx",
              "web/ui/src/components/activity/Timeline.tsx",
            ],
            read: 4,
            cmd: 2,
            build: [["npm run check", 2, 1]],
          },
        ],
        [
          "并行时间轴与汇总条",
          "current",
          13,
          0,
          "verify",
          {
            write: ["web/ui/src/components/activity/ParallelTimeline.tsx", "web/ui/src/components/activity/AgentLane.tsx"],
            read: 2,
            cmd: 3,
            build: [["npm run build", 2, 1]],
          },
        ],
        ...pend(["dev mock 和截图", "提交并推送"]),
      ]),
    "t1:docs": () =>
      mk([
        ["读现有架构说明", "done", 15, 12, "read", { read: 6 }],
        ["写活动契约", "done", 12, 6, "code", { write: ["docs/hxoa/activity.md"], read: 2 }],
        ["更新索引", "done", 6, 2.5, "code", { write: ["docs/hxoa/README.md", "wiki/index.md"] }],
        ["提交推送", "done", 2.5, 1, "ship", { cmd: 3, commit: 1 }],
        ["回报", "done", 1, 0.5, "read", { cmd: 1 }],
      ]),
  };
  /** Lanes without checkpoints show their phases, as hxoad does. */
  const phaseSteps = (a: AgentActivity): ActStep[] =>
    a.phases.map((p, i) => {
      const last = i === a.phases.length - 1 && (a.state === "working" || p.phase === "blocked");
      const spec: Spec =
        p.phase === "code"
          ? { write: [p.detail ?? "a.go", "internal/proto/proto.go"], read: 2, cmd: 2 }
          : p.phase === "verify"
            ? { cmd: 1, test: [[p.detail ?? "go test ./...", 2, p.fail]] }
            : p.phase === "ship"
              ? { cmd: 3 }
              : { read: Math.max(2, p.n) };
      const st = p.phase === "blocked" ? undefined : stats(spec);
      return {
        state: last ? "current" : "done",
        src: "phase",
        phase: p.phase,
        note: p.detail,
        start: p.start,
        ...(last ? {} : { end: p.end }),
        ...(st ? { stats: st, summary: summary(st) } : {}),
      };
    });
  return STEPS[lane.id]?.() ?? phaseSteps(lane);
}
