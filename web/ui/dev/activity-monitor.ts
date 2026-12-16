// Dev-only: real CI rollups, finished, revived, dismissed and archived lanes, and an in-memory stand-in for hxoad's monitor state.
import type { ActCI, ActFate, ActMonitor, ActStep, Activity, AgentActivity } from "../src/lib/api";

const MIN = 60_000;
const iso = (now: number, m: number) => new Date(now - m * MIN).toISOString();
const ROOT = "/home/dev/code/";

/** Owner decisions made through the mock routes, kept while the dev server runs. */
export const mockMon = { hidden: new Map<string, number>(), restored: new Map<string, number>(), done_hide_min: 30, idle_archive_min: 360 };

const ci = (repo: string, num: number, state: ActCI["state"], pass: number, fail: number, pending: number, extra: Partial<ActCI> = {}): ActCI => ({
  repo,
  num,
  state,
  pass,
  fail,
  pending,
  skip: 0,
  url: fail ? `https://github.com/${repo}/actions/runs/1203${num}` : `https://github.com/${repo}/pull/${num}/checks`,
  at: new Date().toISOString(),
  ...extra,
});

const pr = (now: number, repo: string, num: number, title: string, state: "open" | "merged", m: number) => ({
  repo,
  num,
  kind: "pr" as const,
  title,
  state,
  url: `https://github.com/${repo}/pull/${num}`,
  at: iso(now, m),
});

const done = (now: number, titles: string[], from: number): ActStep[] =>
  titles.map((title, i) => ({ id: String(i + 1), title, state: "done", src: "plan", start: iso(now, from - i * 8), end: iso(now, from - i * 8 - 6) }));

function clone(now: number, src: AgentActivity, o: Partial<AgentActivity> & { id: string }): AgentActivity {
  return {
    ...src,
    current: undefined,
    attention: [],
    fails: 0,
    spec: undefined,
    ckpt: undefined,
    recent: [],
    spark: Array(30).fill(0),
    state: "quiet",
    started: iso(now, 90),
    ...o,
  };
}

export function monitorLanes(now: number, agents: AgentActivity[]) {
  const by = (id: string) => agents.find((a) => a.id === id)!;
  const main = by("t1:@a1f3c09e");
  const codex = by("t2:");
  const aioa = by("t4:@3b8f0a44");
  const home = by("t3:@9d4a2f61");

  main.links.splice(1, 0, pr(now, "HengXin666/hxoa", 46, "v2.18.0: 计划随用户输入修订", "open", 20));
  main.ci = ci("HengXin666/hxoa", 46, "pass", 6, 0, 0);
  by("t2:ci").links = [pr(now, "HengXin666/hxoa", 49, "pstack 闸门读 exec --stdin", "open", 9)];
  by("t2:ci").ci = ci("HengXin666/hxoa", 49, "fail", 4, 1, 0);
  aioa.ci = ci("HengXin666/HX-AIOA", 412, "pending", 3, 0, 2);
  by("t4:@5e21d3c8").ci = aioa.ci;
  home.links = [pr(now, "HengXin666/HX-Home", 48, "wiki: 实时活动树", "open", 5)];
  home.ci = ci("HengXin666/HX-Home", 48, "pending", 0, 0, 0, { inferred: true });

  const fate = (status: ActFate["status"], why: string, m: number, hidden?: boolean): ActFate => ({ status, why, at: iso(now, m), hidden });
  agents.push(
    clone(now, main, {
      id: "t1:@d4e8a2b0",
      session: "d4e8a2b0",
      agent: "",
      last: iso(now, 12),
      links: [pr(now, "HengXin666/hxoa", 47, "ci-version.sh 同步客户端版本", "merged", 14)],
      ci: ci("HengXin666/hxoa", 47, "pass", 7, 0, 0),
      steps: done(now, ["读 ci-version.sh", "补客户端版本号", "推 PR #47"], 40),
      fate: fate("done", "merged", 12),
    }),
    clone(now, aioa, {
      id: "t4:@b7a1e3f9",
      session: "b7a1e3f9",
      branch: "fix/409-badge",
      last: iso(now, 8),
      links: [],
      ci: undefined,
      steps: done(now, ["复现角标不清零", "已读回执清零", "单测"], 50),
      fate: fate("done", "plan", 8),
    }),
    clone(now, home, {
      id: "t3:@2c6f9e04",
      session: "2c6f9e04",
      last: iso(now, 21),
      links: [],
      ci: undefined,
      steps: [],
      ckpt: { phase: "review", decision: "wiki 架构图核对完", at: iso(now, 21) },
      fate: fate("done", "bye", 21),
    }),
    // gone from the overview
    clone(now, main, {
      id: "t1:scratch@a1f3c09e",
      agent: "scratch",
      last: iso(now, 55),
      links: [],
      ci: undefined,
      steps: [],
      ckpt: { phase: "read", decision: "试一下 utls 指纹", at: iso(now, 55) },
    }),
    clone(now, codex, {
      id: "t2:bench",
      agent: "bench",
      last: iso(now, 7 * 60),
      links: [],
      ci: undefined,
      steps: [],
      ckpt: { phase: "verify", decision: "压测 exec 管道", at: iso(now, 7 * 60) },
      fate: fate("archived", "idle", 7 * 60),
    }),
    clone(now, aioa, {
      id: "t4:@1f0c55aa",
      session: "1f0c55aa",
      last: iso(now, 95),
      links: [pr(now, "HengXin666/HX-AIOA", 405, "会话列表排序", "merged", 96)],
      ci: ci("HengXin666/HX-AIOA", 405, "pass", 5, 0, 0),
      steps: done(now, ["排序规则", "接口和测试"], 130),
      fate: fate("done", "merged", 95, true),
    }),
    ...["", "lint"].map((agent, i) =>
      clone(now, aioa, {
        id: `t6:${agent}@77aa0b1${i}`,
        tok: "t6",
        label: "gemini",
        agent,
        session: `77aa0b1${i}`,
        space: "HX-AIOA",
        root: ROOT + "HX-AIOA",
        client: "2.19.0",
        last: iso(now, 40 + i * 6),
        links: [],
        ci: undefined,
        steps: [],
        ckpt: { phase: "read", decision: i ? "跑 ktlint" : "读 Android 通知模块", at: iso(now, 40 + i * 6) },
      }),
    ),
  );
  if (!mockMon.hidden.size && !mockMon.restored.size) {
    mockMon.hidden.set("lane:t1:scratch@a1f3c09e", now - 50 * MIN);
    mockMon.hidden.set("conn:t6", now - 30 * MIN);
    mockMon.hidden.set("lane:t2:", now - 20 * MIN);
  }
}

/** Lays the mock owner decisions over the fixture's fates, the way hxoad does. */
export function applyMonitor(act: Activity): Activity {
  const space = (a: AgentActivity) => a.space || a.ws;
  for (const a of act.agents) {
    const restored = mockMon.restored.get(a.id) ?? 0;
    if (restored && a.fate && a.fate.status !== "active") a.fate = { status: "active", at: new Date(restored).toISOString() };
    for (const k of [`lane:${a.id}`, `conn:${a.tok}`, `space:${space(a)}`]) {
      const at = mockMon.hidden.get(k);
      if (!at || at <= restored) continue;
      if (Date.parse(a.last) > at) {
        a.fate = { ...(a.fate ?? { status: "active", at: a.last }), revived: true };
        continue;
      }
      a.fate = { status: "dismissed", why: k.split(":")[0], at: new Date(at).toISOString() };
      break;
    }
    a.fate ??= { status: "active", at: a.last };
  }
  const monitor: ActMonitor = {
    hidden: [...mockMon.hidden].filter(([k]) => !k.startsWith("lane:")).map(([key, at]) => ({ key, at: new Date(at).toISOString() })),
    done_hide_min: mockMon.done_hide_min,
    idle_archive_min: mockMon.idle_archive_min,
  };
  return { ...act, monitor };
}

/** POST /api/activity/{hide,restore,clear-done} and PUT /api/activity/settings. */
export function monitorRoute(path: string, body: any, current: () => Activity): unknown {
  const now = Date.now();
  if (path === "hide") for (const k of body.keys) mockMon.hidden.set(k, now);
  if (path === "restore")
    for (const k of body.keys) {
      mockMon.hidden.delete(k);
      if (k.startsWith("lane:")) mockMon.restored.set(k.slice(5), now);
    }
  if (path === "clear-done") for (const a of current().agents) if (a.fate?.status === "done" && !a.fate.hidden) mockMon.hidden.set(`lane:${a.id}`, now);
  if (path === "settings") Object.assign(mockMon, { done_hide_min: body.done_hide_min, idle_archive_min: body.idle_archive_min });
  return { ok: true };
}
