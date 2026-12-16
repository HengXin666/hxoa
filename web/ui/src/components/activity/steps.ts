// Todo steps: titles, durations and the stats kinds a step can carry.
import { FileInput, FilePen, FlaskConical, GitCommitHorizontal, Hammer, RotateCcw, SquareTerminal, type LucideIcon } from "lucide-react";
import type { ActStep, AgentActivity } from "@/lib/api";
import { PHASE } from "./phases";
import { ms } from "./time";

/** Known stat kinds in display order; a kind the server adds later shows under its own name. */
export const STAT: { key: string; label: string; icon: LucideIcon; unit: string }[] = [
  { key: "write", label: "写文件", icon: FilePen, unit: "个文件" },
  { key: "test", label: "测试", icon: FlaskConical, unit: "次" },
  { key: "build", label: "构建/检查", icon: Hammer, unit: "次" },
  { key: "cmd", label: "命令", icon: SquareTerminal, unit: "条" },
  { key: "read", label: "读文件", icon: FileInput, unit: "个文件" },
  { key: "commit", label: "提交", icon: GitCommitHorizontal, unit: "次" },
  { key: "rework", label: "返工", icon: RotateCcw, unit: "次" },
];

/** Stat kinds present on a step, known ones first; *_fail counts ride on their kind. */
export function statKinds(
  s: ActStep,
): { key: string; label: string; icon?: LucideIcon; n: number; fail: number; items: { v: string; n: number; fail?: number }[] }[] {
  const n = s.stats?.n ?? {};
  const top = s.stats?.top ?? {};
  const keys = Object.keys(n).filter((k) => !k.endsWith("_fail"));
  const known = STAT.filter((x) => keys.includes(x.key));
  const extra = keys.filter((k) => !STAT.some((x) => x.key === k)).sort();
  return [...known, ...extra.map((key) => ({ key, label: key, icon: undefined }))].map((x) => {
    const items = top[x.key] ?? [];
    // writes and reads count distinct files, everything else counts runs
    const count = x.key === "write" || x.key === "read" ? items.length || n[x.key] : n[x.key];
    return { key: x.key, label: x.label, icon: x.icon, n: count, fail: n[`${x.key}_fail`] ?? 0, items };
  });
}

export const stepTitle = (s: ActStep) => s.title || (s.phase ? PHASE[s.phase].label : "进行中");

/** How long a step took, or has taken so far when it is the current one. */
export function stepDur(s: ActStep, now: number): number {
  if (!s.start) return 0;
  const end = s.state === "current" || !s.end ? now : ms(s.end);
  return Math.max(0, end - ms(s.start));
}

export const curIndex = (a: AgentActivity) => a.steps.findIndex((s) => s.state === "current");

/** The step to show when the owner picked none: the current one, else the last done one. */
export function defaultStep(a: AgentActivity): number {
  const c = curIndex(a);
  if (c >= 0) return c;
  for (let i = a.steps.length - 1; i >= 0; i--) if (a.steps[i].state === "done") return i;
  return 0;
}

export const stepFails = (s: ActStep) => Object.entries(s.stats?.n ?? {}).reduce((t, [k, v]) => (k.endsWith("_fail") && k !== "cmd_fail" ? t + v : t), 0);
