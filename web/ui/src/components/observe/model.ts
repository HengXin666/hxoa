// Types and labels for the observability page, mirroring GET /api/observe.
import { api, type ActFate } from "@/lib/api";

export type CellState = "read" | "delivered" | "missed" | "late" | "none";

export interface ObsClass {
  kind: string;
  layer?: string;
  skill?: string;
  role?: string;
  scope?: string;
}

export interface ObsEvent {
  ts: string;
  tok: string;
  label: string;
  link?: string;
  ws: string;
  root: string;
  op: string;
  act?: string;
  via?: string;
  path?: string;
  real?: string;
  class?: ObsClass;
  repo?: { area: string; name: string; root: string };
  cmd?: string;
  code?: number;
  sha?: string;
  ok?: boolean;
  skipped?: boolean;
  failed?: string[];
  ckpt?: Ckpt;
}

export interface Ckpt {
  phase: string;
  decision: string;
  why?: string;
  evidence?: string;
  result?: string;
}

export interface Chain {
  repo: { area: string; name: string; root: string };
  first_write: string;
  path: string;
  layers: { layer: string; real: string; state: CellState; at?: string }[];
  ok: boolean;
}

export interface SkillUse {
  name: string;
  scope: string;
  skill_md?: string;
  order: "ok" | "late" | "none";
  files: { path: string; role: string; at: string }[];
}

export type Stage = "entry" | "playbook" | "design" | "build" | "verify" | "commit" | "ship";

export interface FlowStep {
  stage: Stage;
  start: string;
  end: string;
  n: number;
  detail?: string[];
  fail?: number;
}

export interface Flow {
  steps: FlowStep[];
  edges: Record<string, number>;
  flags?: string[];
}

export interface Session {
  id: string;
  tok: string;
  label: string;
  start: string;
  end: string;
  workspaces: string[];
  counts: Record<string, number>;
  chains: Chain[];
  verdict: "ok" | "missed" | "no_agents" | "read_only";
  repos: string[];
  cells: Record<string, CellState>;
  skills: SkillUse[];
  ckpts: (Ckpt & { at: string; ws: string })[];
  verified?: "ok" | "stale" | "none";
  pstack?: "off" | "hint" | "enforce"; // the connection's level now
  /** active: listed; dismissed (why obs | oconn | ospace) or archived (ended past hide_min): in 已移除 */
  fate?: ActFate;
  flow?: Flow;
  episodes: Episode[];
  active: boolean;
  events?: ObsEvent[];
}

export interface Problem {
  kind: string;
  at: string;
  detail?: string;
}

// One task of a session: events [from, to) of Session.events.
export interface Episode {
  from: number;
  to: number;
  start: string;
  end: string;
  title: string;
  playbook?: string;
  repos: string[];
  counts: Record<string, number>;
  steps: FlowStep[];
  commits?: string[];
  outcome: Outcome;
  problems: Problem[];
}

export type Outcome = "shipped" | "committed" | "verified" | "unverified" | "read_only";

export interface Baseline {
  cutoff?: string;
  locked?: boolean;
}

export const RANGES = {
  "1d": "24 小时",
  "7d": "7 天",
  "30d": "30 天",
} as const;
export type Range = keyof typeof RANGES;
const HOURS: Record<Range, number> = { "1d": 24, "7d": 168, "30d": 720 };

export interface Overview {
  dir: string;
  sessions: Session[];
  baseline: Baseline;
  monitor?: ObsMonitor;
}

/** Cleanup settings; hidden lists removed connections (oconn:<tok>) and workspaces (ospace:<name>). */
export interface ObsMonitor {
  hidden: { key: string; at: string }[];
  hide_min: number;
  retain_days: number;
}

export async function fetchSessions(range: Range): Promise<Overview> {
  return api("GET", `api/observe?since=${HOURS[range]}h`);
}

export async function setBaseline(action: "clear" | "show" | "lock" | "unlock"): Promise<Baseline> {
  return (
    await api<{ baseline: Baseline }>("POST", "api/observe/baseline", {
      action,
    })
  ).baseline;
}

export async function fetchSession(id: string): Promise<Session | null> {
  const start = Number(id.split("-").pop()) * 1000;
  const hours = Math.max(1, Math.ceil((Date.now() - start) / 3.6e6) + 1);
  const r = await api<{ sessions: Session[] }>("GET", `api/observe?since=${hours}h&session=${encodeURIComponent(id)}`);
  return r.sessions[0] ?? null;
}

export const COLUMNS = [
  { key: "home", label: "home 库", hint: "HX-Home 根目录 AGENTS.md" },
  { key: "area", label: "分区", hint: "HX-Home/<分区>/AGENTS.md" },
  { key: "repo", label: "仓库", hint: "仓库根目录 AGENTS.md" },
  { key: "sub", label: "子目录", hint: "写入路径上更深的 AGENTS.md" },
  {
    key: "rules",
    label: "rules",
    hint: ".agents/rules.md, 第一次写入前读才算",
  },
] as const;

export const CELL: Record<CellState, { label: string; dot: string; text: string }> = {
  read: { label: "读了", dot: "bg-success", text: "text-success" },
  delivered: {
    label: "登录时送达",
    dot: "bg-sky-500",
    text: "text-sky-600 dark:text-sky-400",
  },
  late: {
    label: "写入后才读",
    dot: "bg-amber-500",
    text: "text-amber-600 dark:text-amber-400",
  },
  missed: {
    label: "写之前没读",
    dot: "bg-destructive",
    text: "text-destructive",
  },
  none: {
    label: "不涉及",
    dot: "bg-muted-foreground/25",
    text: "text-muted-foreground",
  },
};

export const VERDICT: Record<
  Session["verdict"],
  {
    label: string;
    variant: "success" | "destructive" | "secondary" | "outline";
  }
> = {
  ok: { label: "按链读完", variant: "success" },
  missed: { label: "有漏读", variant: "destructive" },
  no_agents: { label: "没读 AGENTS.md", variant: "destructive" },
  read_only: { label: "只读", variant: "secondary" },
};

export const base = (p: string) => p.split("/").filter(Boolean).pop() ?? p;

export function clock(ts: string): string {
  return new Date(ts).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export function when(ts: string): string {
  const d = new Date(ts);
  const today = new Date().toDateString() === d.toDateString();
  return today
    ? clock(ts)
    : d.toLocaleString([], {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      });
}

export function span(a: string, b: string): string {
  const m = Math.round((new Date(b).getTime() - new Date(a).getTime()) / 60000);
  return m < 1 ? "<1 分钟" : m < 60 ? `${m} 分钟` : `${Math.floor(m / 60)} 小时 ${m % 60} 分`;
}

// Record-only rule: a verify checkpoint after the last write.
export const VERIFY: Record<string, { state: CellState; label: string }> = {
  ok: { state: "read", label: "最后一次写入后有 verify 存档点" },
  stale: { state: "late", label: "verify 之后又写了, 没再验证" },
  none: { state: "missed", label: "有写入, 没有 verify 存档点" },
  "": { state: "none", label: "没有写入" },
};

export const OUTCOME: Record<
  Outcome,
  {
    label: string;
    dot: "success" | "warning" | "destructive" | "info" | "muted";
    bar: string;
  }
> = {
  shipped: { label: "已推送", dot: "success", bar: "bg-success" },
  committed: { label: "已提交", dot: "success", bar: "bg-success/70" },
  verified: { label: "改完已验证", dot: "info", bar: "bg-info" },
  unverified: { label: "改完没验证", dot: "warning", bar: "bg-warning" },
  read_only: { label: "只读", dot: "muted", bar: "bg-muted-foreground/30" },
};

export const PROBLEM: Record<string, string> = {
  fail: "命令失败",
  commit_fail: "提交失败",
  gate: "提交检查未过",
  conflict: "写入冲突",
  reread: "反复读同一文件",
  loop: "重复跑同一命令",
  missed: "漏读 AGENTS.md",
  build_before_entry: "没进 pstack 就动手",
  no_playbook: "没选 playbook 就动手",
  commit_unverified: "改完没验证就提交",
  pstack: "pstack 门禁",
};

export const problemCount = (s: Session) => s.episodes.reduce((n, e) => n + e.problems.length, 0);
