// The overview's tree: workspace > connection (token) > session, each level rolled up, rows ordered so what needs the owner comes first.
import * as React from "react";
import type { ActStep, AgentActivity } from "@/lib/api";
import { ATTN, openAttention, type Seen } from "./model";
import { current, silence } from "./phases";

/** What a session row says first: 等你 and 阻塞 need the owner, CI waits on GitHub, 无信号 went silent. */
export type Live = "wait" | "fail" | "ci" | "doing" | "done" | "quiet";

export const LIVE: Record<Live, { label: string; dot: string; text: string; hint: string }> = {
  wait: { label: "等你", dot: "bg-rose-500", text: "text-rose-700 dark:text-rose-300", hint: "检查点说在等你确认" },
  fail: { label: "阻塞", dot: "bg-destructive", text: "text-destructive", hint: "命令或提交检查失败, 被拒, 或步骤卡住, 还没处理" },
  ci: { label: "CI", dot: "bg-blue-500", text: "text-blue-700 dark:text-blue-300", hint: "PR 的 GitHub 检查还在跑, 或推送后在等合并" },
  doing: { label: "在做", dot: "bg-success", text: "text-success", hint: "在跑命令, 或 10 分钟内有操作" },
  done: { label: "完成", dot: "bg-sky-500", text: "text-sky-700 dark:text-sky-300", hint: "计划全部完成, PR 已合并, issue 已关闭或连接已登出" },
  quiet: { label: "无信号", dot: "bg-muted-foreground/50", text: "text-muted-foreground", hint: "10 分钟以上没有操作, 也没有在跑的命令" },
};

const RANK: Record<Live, number> = { wait: 0, fail: 1, ci: 2, doing: 3, done: 4, quiet: 5 };

export const shown = (s: ActStep) => s.state !== "dropped" && s.src !== "loose";

/** In the overview: active, or done and not yet past the hide threshold; the rest is in the 已移除 view. */
export const visible = (a: AgentActivity) => !a.fate || a.fate.status === "active" || (a.fate.status === "done" && !a.fate.hidden);

/** Real checks of a PR still open, failing or running; inferred ones only stand in for the phase. */
const realCI = (a: AgentActivity) => (a.ci && !a.ci.inferred ? a.ci : undefined);

export function live(a: AgentActivity, seen: Seen | undefined, now: number): Live {
  if (a.fate?.status === "done") return "done";
  const ph = current(a)?.phase;
  if (ph === "blocked") return "wait";
  const open = openAttention(a, seen).some((x) => ATTN[x.kind].tone === "destructive" || x.kind === "stalled");
  const ci = realCI(a);
  const prOpen = a.links?.some((l) => l.kind === "pr" && l.num === a.ci?.num && l.state === "open");
  if (open || a.steps?.some((s) => s.state === "blocked") || (ci?.state === "fail" && prOpen)) return "fail";
  if (ci?.state === "pending" && prOpen) return "ci";
  // pushed and waiting on CI is silent on purpose, until the lane goes quiet
  if (!ci && (ph === "ship" || ph === "merge") && a.state !== "quiet") return "ci";
  const steps = (a.steps ?? []).filter(shown);
  if (!a.current && steps.length > 0 && steps.every((s) => s.state === "done")) return "done";
  if (silence(a, now) > 0) return "quiet";
  return "doing";
}

/** Needs the owner: waiting on them, failing, or a user message the plan has not taken in yet. */
export const needsYou = (l: Live, a: AgentActivity) => l === "wait" || l === "fail" || !!a.spec?.pending;

export type Row = { a: AgentActivity; live: Live; kids: Row[]; group?: LinkGroup };
export type Rollup = { sessions: number; doing: number; wait: number; fail: number; quiet: number; need: number; done: number };
export type Conn = { key: string; tok: string; label: string; client?: string; pstack?: string; attach: boolean; rows: Row[]; sum: Rollup };
/** done: finished sessions shown folded at the bottom of the workspace until they auto-hide. */
export type Space = { key: string; name: string; root?: string; home: boolean; conns: Conn[]; done: Row[]; sum: Rollup };

/** Sessions sharing an open issue or pull request, or a work branch, are one group wherever they run. */
export type LinkGroup = { key: string; label: string; ids: string[] };

export const spaceOf = (a: AgentActivity) => a.space || a.ws;
const sessOf = (a: AgentActivity) => a.session ?? "";

function linkKeys(a: AgentActivity): [string, string][] {
  const out: [string, string][] = (a.links ?? []).filter((l) => l.state !== "closed" && l.state !== "merged").map((l) => [`${l.repo}#${l.num}`, `#${l.num}`]);
  if (a.branch && !/^(main|master)$/.test(a.branch)) out.push([`br:${spaceOf(a)}:${a.branch}`, a.branch]);
  return out;
}

export function linkGroups(agents: AgentActivity[]): Map<string, LinkGroup> {
  const by = new Map<string, LinkGroup>();
  for (const a of agents)
    for (const [key, label] of linkKeys(a)) {
      const g = by.get(key) ?? { key, label, ids: [] };
      g.ids.push(a.id);
      by.set(key, g);
    }
  const out = new Map<string, LinkGroup>();
  for (const a of agents) {
    const g = linkKeys(a)
      .map(([k]) => by.get(k)!)
      .find((x) => x.ids.length > 1);
    if (g) out.set(a.id, g);
  }
  return out;
}

const empty = (): Rollup => ({ sessions: 0, doing: 0, wait: 0, fail: 0, quiet: 0, need: 0, done: 0 });

function add(sum: Rollup, r: Row) {
  sum.sessions++;
  if (r.live === "doing" || r.live === "ci") sum.doing++;
  if (r.live === "wait") sum.wait++;
  if (r.live === "fail") sum.fail++;
  if (r.live === "quiet") sum.quiet++;
  if (needsYou(r.live, r.a)) sum.need++;
}

const worst = (rows: Row[]) => Math.min(99, ...rows.map((r) => Math.min(RANK[r.live], ...r.kids.map((k) => RANK[k.live]))));

/** Rank first, newest signal next; then each linked session is pulled up under the first of its group. */
function order(rows: Row[]): Row[] {
  const sorted = [...rows].sort((x, y) => worst([x]) - worst([y]) || Date.parse(y.a.last) - Date.parse(x.a.last));
  const out: Row[] = [];
  for (const r of sorted) {
    if (out.includes(r)) continue;
    out.push(r);
    if (r.group) for (const m of sorted) if (m !== r && m.group?.key === r.group.key && !out.includes(m)) out.push(m);
  }
  return out;
}

/** need: keep only sessions that need the owner, and the levels above them. */
export function buildTree(all: AgentActivity[], seen: Record<string, Seen>, now: number, need = false): Space[] {
  const shownLanes = all.filter(visible);
  const agents = shownLanes.filter((a) => a.fate?.status !== "done");
  const groups = linkGroups(agents);
  const row = (a: AgentActivity): Row => ({ a, live: live(a, seen[a.id], now), kids: [], group: groups.get(a.id) });
  const spaces = new Map<string, Space>();
  for (const a of shownLanes) {
    const name = spaceOf(a);
    const sp = spaces.get(name) ?? { key: `ws:${name}`, name, root: a.root, home: spaceOf(a) === a.ws && a.home, conns: [], done: [], sum: empty() };
    spaces.set(name, sp);
    if (a.fate?.status === "done") {
      if (!need) sp.done.push(row(a));
      continue;
    }
    let c = sp.conns.find((x) => x.tok === a.tok);
    if (!c) {
      c = { key: `conn:${name}/${a.tok}`, tok: a.tok, label: a.label, attach: false, rows: [], sum: empty() };
      sp.conns.push(c);
    }
    c.client ||= a.client;
    c.pstack ||= a.pstack;
    c.attach ||= !!a.attach;
  }
  for (const sp of spaces.values())
    for (const c of sp.conns) {
      const mine = agents.filter((a) => spaceOf(a) === sp.name && a.tok === c.tok);
      const mains = new Map(mine.filter((a) => !a.agent).map((a) => [sessOf(a), row(a)]));
      const rows: Row[] = [...mains.values()];
      for (const a of mine.filter((x) => x.agent)) {
        const parent = mains.get(sessOf(a));
        if (parent) parent.kids.push(row(a));
        else rows.push(row(a));
      }
      for (const r of rows) r.kids = order(r.kids);
      const keep = (r: Row) => !need || needsYou(r.live, r.a) || r.kids.some((k) => needsYou(k.live, k.a));
      c.rows = order(rows.filter(keep));
      for (const r of c.rows) for (const x of [r, ...r.kids]) add(c.sum, x);
      for (const k of Object.keys(c.sum) as (keyof Rollup)[]) sp.sum[k] += c.sum[k];
    }
  const rank = <T extends { conns?: Conn[]; rows?: Row[] }>(x: T) => worst(x.rows ?? (x.conns ?? []).flatMap((c) => c.rows));
  for (const sp of spaces.values()) {
    sp.done.sort((x, y) => Date.parse(y.a.last) - Date.parse(x.a.last));
    sp.sum.done = sp.done.length;
  }
  return [...spaces.values()]
    .map((sp) => ({ ...sp, conns: sp.conns.filter((c) => c.rows.length).sort((x, y) => rank(x) - rank(y) || x.label.localeCompare(y.label)) }))
    .filter((sp) => sp.conns.length || sp.done.length)
    .sort((x, y) => rank(x) - rank(y) || x.name.localeCompare(y.name));
}

const FOLD = "hxoa.activity.fold";

/** Folded workspace and connection keys, kept across visits and tabs. */
export function useFold() {
  const [fold, setFold] = React.useState<Set<string>>(() => {
    try {
      return new Set(JSON.parse(localStorage.getItem(FOLD) ?? "[]") as string[]);
    } catch {
      return new Set();
    }
  });
  const toggle = React.useCallback((key: string) => {
    setFold((prev) => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      localStorage.setItem(FOLD, JSON.stringify([...next]));
      return next;
    });
  }, []);
  return { fold, toggle };
}

export const PSTACK: Record<string, string> = { enforce: "强制", hint: "提示", off: "关" };

/** Short name for a session: its sub-agent, else its session id, else the token's own lane. */
export const sessName = (a: AgentActivity) => a.agent || (a.session ? `#${a.session.slice(0, 4)}` : "主会话");
