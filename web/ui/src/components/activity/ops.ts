// Maps raw event ops onto the six kinds the activity view colors by.
import type { AgentActivity } from "@/lib/api";

export type OpKind = "read" | "exec" | "write" | "commit" | "ckpt" | "gate" | "other";

const KINDS: [OpKind, RegExp][] = [
  ["ckpt", /^(ckpt|checkpoint|plan)/],
  ["gate", /(gate|check|verify)/],
  ["commit", /^(commit|git|push-git|merge)/],
  ["exec", /^(exec|job|run)/],
  ["write", /^(write|push|edit|new|rm|mv|mkdir|replace|patch|put|del)/],
  ["read", /^(read|cat|ls|grep|stat|pull|lines|get|find)/],
];

export function opKind(op: string, act?: string): OpKind {
  const o = op.toLowerCase();
  if (o === "git" && act) {
    if (/^(commit|push|merge|rebase)/.test(act)) return "commit";
    return "read";
  }
  for (const [k, re] of KINDS) if (re.test(o)) return k;
  return "other";
}

/** Text color, soft background and solid fill per kind, tuned for both themes. */
export const KIND_STYLE: Record<OpKind, { label: string; text: string; soft: string; fill: string }> = {
  read: { label: "读", text: "text-sky-700 dark:text-sky-300", soft: "bg-sky-500/10 ring-sky-500/25", fill: "bg-sky-500" },
  exec: { label: "执行", text: "text-violet-700 dark:text-violet-300", soft: "bg-violet-500/10 ring-violet-500/25", fill: "bg-violet-500" },
  write: { label: "写", text: "text-amber-700 dark:text-amber-300", soft: "bg-amber-500/10 ring-amber-500/25", fill: "bg-amber-500" },
  commit: { label: "提交", text: "text-emerald-700 dark:text-emerald-300", soft: "bg-emerald-500/10 ring-emerald-500/25", fill: "bg-emerald-500" },
  ckpt: { label: "检查点", text: "text-pink-700 dark:text-pink-300", soft: "bg-pink-500/10 ring-pink-500/25", fill: "bg-pink-500" },
  gate: { label: "门禁", text: "text-rose-700 dark:text-rose-300", soft: "bg-rose-500/10 ring-rose-500/25", fill: "bg-rose-500" },
  other: { label: "其他", text: "text-muted-foreground", soft: "bg-muted ring-border", fill: "bg-muted-foreground/60" },
};

export const KIND_ORDER: OpKind[] = ["read", "exec", "write", "commit", "ckpt", "gate"];

/** label/agent, or just label for the token's own unnamed agent. */
export const agentName = (a: Pick<AgentActivity, "label" | "agent">) => (a.agent ? `${a.label}/${a.agent}` : a.label);

// hues that stay clear of the red, amber and green the states and failures use
const HUES = [250, 160, 285, 195, 220, 130, 300, 175];

const taken = new Map<string, number>();

const dist = (a: number, b: number) => Math.min(Math.abs(a - b), 360 - Math.abs(a - b));

/**
 * A stable hue per agent id so the same agent keeps its color across the strip and the lanes.
 * Ids that hash onto a hue already in use get the free hue furthest from the used ones, so two agents never share a color.
 */
export function agentHue(id: string): number {
  const known = taken.get(id);
  if (known !== undefined) return known;
  let h = 0;
  for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) >>> 0;
  const used = [...taken.values()];
  let hue = HUES[h % HUES.length];
  if (used.includes(hue)) {
    const free = HUES.filter((x) => !used.includes(x));
    const pool = free.length ? free : HUES;
    hue = pool.reduce((best, x) => (Math.min(...used.map((u) => dist(u, x))) > Math.min(...used.map((u) => dist(u, best))) ? x : best), pool[0]);
  }
  taken.set(id, hue);
  return hue;
}
