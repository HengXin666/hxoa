// Dev-only: observe sessions with removals and auto cleanup, and an in-memory stand-in for hxoad's observe monitor.
import type { Episode, ObsMonitor, Outcome, Session } from "../src/components/observe/model";

const MIN = 60_000;
const iso = (now: number, m: number) => new Date(now - m * MIN).toISOString();

export const obsMon = { hidden: new Map<string, number>(), restored: new Map<string, number>(), hide_min: 24 * 60, retain_days: 30 };

const ep = (now: number, title: string, from: number, to: number, outcome: Outcome, problems = 0, commits = 0): Episode => ({
  from: 0,
  to: 0,
  start: iso(now, from),
  end: iso(now, to),
  title,
  repos: [],
  counts: {},
  steps: [],
  commits: Array.from({ length: commits }, (_, i) => `c0ffee${i}`),
  outcome,
  problems: Array.from({ length: problems }, () => ({ kind: "loop", at: iso(now, to) })),
});

function sess(now: number, tok: string, label: string, ws: string[], from: number, to: number, eps: Episode[]): Session {
  return {
    id: `${tok}-${Math.floor((now - from * MIN) / 1000)}`,
    tok,
    label,
    start: iso(now, from),
    end: iso(now, to),
    workspaces: ws,
    counts: {},
    chains: [],
    verdict: "ok",
    repos: [],
    cells: {},
    skills: [],
    ckpts: [],
    episodes: eps,
    active: to < 5,
  } as unknown as Session;
}

let seed: Session[] | null = null;

function sessions(now: number): Session[] {
  seed ??= [
    sess(now, "t1", "claude-main", ["hxoa"], 95, 1, [ep(now, "观测页支持部分移除", 95, 40, "committed", 0, 2), ep(now, "截图和 wiki", 38, 1, "verified")]),
    sess(now, "t2", "codex", ["hxoa"], 70, 3, [ep(now, "pstack 闸门读 exec --stdin", 70, 3, "unverified", 1)]),
    sess(now, "t4", "aioa-worker", ["HX-AIOA"], 300, 180, [ep(now, "event-gate 调度", 300, 220, "shipped", 0, 3), ep(now, "补测试", 215, 180, "committed", 0, 1)]),
    sess(now, "t3", "home-sync", ["HX-Home"], 400, 330, [ep(now, "wiki 同步", 400, 330, "committed", 0, 1)]),
    sess(now, "t5", "review-bot", ["hxoa", "HX-Home"], 2000, 1800, [ep(now, "复查 PR #49", 2000, 1800, "read_only")]),
    sess(now, "t4", "aioa-worker", ["HX-AIOA"], 3000, 2900, [ep(now, "老任务", 3000, 2900, "committed", 2, 1)]),
    sess(now, "t6", "scratch", ["sandbox"], 3200, 3100, [ep(now, "试验", 3200, 3100, "read_only")]),
  ];
  return seed.map((s) => ({ ...s, fate: fate(s, now) }));
}

function fate(s: Session, now: number): Session["fate"] {
  const restored = obsMon.restored.get(`obs:${s.id}`) ?? 0;
  const end = new Date(s.end).getTime();
  const since = Math.max(end, restored);
  for (const k of [`obs:${s.id}`, `oconn:${s.tok}`, ...s.workspaces.map((w) => `ospace:${w}`)]) {
    const at = obsMon.hidden.get(k);
    if (at && at > restored && end <= at) return { status: "dismissed", why: k.split(":")[0], at: new Date(at).toISOString() };
  }
  if (!s.active && now - since > obsMon.hide_min * MIN) return { status: "archived", why: "idle", at: new Date(since).toISOString() };
  return { status: "active", at: new Date(since).toISOString() };
}

export function observeFixture(now: number) {
  const monitor: ObsMonitor = {
    hidden: [...obsMon.hidden].filter(([k]) => !k.startsWith("obs:")).map(([key, at]) => ({ key, at: new Date(at).toISOString() })),
    hide_min: obsMon.hide_min,
    retain_days: obsMon.retain_days,
  };
  return { dir: "/home/dev/.local/state/hxoa/events", sessions: sessions(now), baseline: {}, monitor };
}

/** Handles hide / restore when every key is an observe key; null hands the request to the activity mock. */
export function observeMonitorRoute(path: string, body: { keys?: string[]; hide_min?: number; retain_days?: number }) {
  const now = Date.now();
  if (path === "settings") {
    obsMon.hide_min = body.hide_min ?? obsMon.hide_min;
    obsMon.retain_days = body.retain_days ?? obsMon.retain_days;
    return { ok: true, pruned: 0 };
  }
  const keys = body.keys ?? [];
  if (!keys.length || !keys.every((k) => /^(obs|oconn|ospace):/.test(k))) return null;
  for (const k of keys) {
    if (path === "hide") obsMon.hidden.set(k, now);
    else {
      obsMon.hidden.delete(k);
      if (k.startsWith("obs:")) obsMon.restored.set(k, now);
    }
  }
  return { ok: true };
}
