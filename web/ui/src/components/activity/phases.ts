// Phase names, colors and icons for the swimlanes, and the few derived facts the lanes show.
import { BookOpen, Code2, Eye, FlaskConical, GitMerge, GitPullRequestArrow, Hand, RotateCcw, type LucideIcon } from "lucide-react";
import type { ActPhase, AgentActivity, PhaseKind } from "@/lib/api";
import { ms } from "./time";

export const PHASE: Record<PhaseKind, { label: string; icon: LucideIcon; fill: string; text: string; soft: string }> = {
  read: { label: "阅读/规划", icon: BookOpen, fill: "bg-sky-500", text: "text-sky-700 dark:text-sky-300", soft: "bg-sky-500/12 ring-sky-500/30" },
  code: { label: "编码", icon: Code2, fill: "bg-amber-500", text: "text-amber-700 dark:text-amber-300", soft: "bg-amber-500/12 ring-amber-500/30" },
  verify: { label: "验证", icon: FlaskConical, fill: "bg-violet-500", text: "text-violet-700 dark:text-violet-300", soft: "bg-violet-500/12 ring-violet-500/30" },
  review: { label: "审查", icon: Eye, fill: "bg-fuchsia-500", text: "text-fuchsia-700 dark:text-fuchsia-300", soft: "bg-fuchsia-500/12 ring-fuchsia-500/30" },
  rework: { label: "返工", icon: RotateCcw, fill: "bg-orange-500", text: "text-orange-700 dark:text-orange-300", soft: "bg-orange-500/12 ring-orange-500/30" },
  ship: { label: "PR/CI", icon: GitPullRequestArrow, fill: "bg-blue-500", text: "text-blue-700 dark:text-blue-300", soft: "bg-blue-500/12 ring-blue-500/30" },
  merge: { label: "合并", icon: GitMerge, fill: "bg-emerald-500", text: "text-emerald-700 dark:text-emerald-300", soft: "bg-emerald-500/12 ring-emerald-500/30" },
  blocked: { label: "等你", icon: Hand, fill: "bg-rose-500", text: "text-rose-700 dark:text-rose-300", soft: "bg-rose-500/15 ring-rose-500/40" },
};

export const PHASE_ORDER: PhaseKind[] = ["read", "code", "verify", "review", "rework", "ship", "merge", "blocked"];

/** No signal this long with nothing running reads as stale; quiet after 30 minutes. */
export const STALE = 10 * 60_000;
export const QUIET = 30 * 60_000;

export const current = (a: AgentActivity): ActPhase | undefined => a.phases?.[a.phases.length - 1];

/** A phase still going stretches to now: it is the last one and the lane is working or blocked. */
export function phaseEnd(a: AgentActivity, p: ActPhase, now: number): number {
  const last = p === current(a);
  if (last && (a.state === "working" || p.phase === "blocked")) return now;
  return ms(p.end);
}

/** Minutes since the lane's last signal when nothing runs, else 0. Blocked lanes wait on purpose, so they are never stale. */
export function silence(a: AgentActivity, now: number): number {
  if (a.current || current(a)?.phase === "blocked") return 0;
  const d = now - ms(a.last);
  return d >= STALE ? d : 0;
}

/** 刚开始, 12m, 1h 05m: elapsed at minute steps, compact for the lane head. */
export function elapsed(d: number): string {
  const m = Math.floor(Math.max(0, d) / 60_000);
  if (m < 1) return "<1m";
  if (m < 60) return `${m}m`;
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, "0")}m`;
}

/** Sub-agents (`--as`) sit under their token's main lane when it is shown. */
export function nest(agents: AgentActivity[]): { a: AgentActivity; child: boolean; kids: AgentActivity[] }[] {
  const out: { a: AgentActivity; child: boolean; kids: AgentActivity[] }[] = [];
  const mains = new Map(agents.filter((a) => !a.agent).map((a) => [a.tok, a]));
  for (const a of agents) {
    if (a.agent && mains.has(a.tok)) continue;
    const kids = a.agent ? [] : agents.filter((k) => k.agent && k.tok === a.tok);
    out.push({ a, child: false, kids });
    for (const k of kids) out.push({ a: k, child: true, kids: [] });
  }
  return out;
}
