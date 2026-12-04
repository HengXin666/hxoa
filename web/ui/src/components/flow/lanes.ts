// Live lanes: each session's latest task as a path through the stages, plus the diagram geometry.
import type { Session, Stage } from "@/components/observe/model";
import { IDX } from "./stages";

export interface Lane {
  id: string;
  label: string;
  color: number;
  stages: Stage[];
  edges: [Stage, Stage][];
  at: Stage;
  active: boolean;
  title: string;
  since: string;
  end: string;
}

export const PALETTE = ["#2563eb", "#db2777", "#16a34a", "#ea580c", "#7c3aed", "#0891b2", "#ca8a04", "#dc2626"];
export const MAX_LANES = PALETTE.length;

function hash(s: string) {
  let h = 0;
  for (const c of s) h = (h * 31 + c.charCodeAt(0)) | 0;
  return Math.abs(h);
}

// Sessions that have a task with steps: online first, then the most recent.
export function drawable(ss: Session[]) {
  return ss
    .map((s) => ({ s, ep: [...s.episodes].reverse().find((e) => e.steps.length > 0) }))
    .filter((x) => x.ep)
    .sort((a, b) => Number(b.s.active) - Number(a.s.active) || b.ep!.end.localeCompare(a.ep!.end));
}

// Latest task of each session as a lane; with pick, only the picked sessions.
export function lanes(ss: Session[], pick?: Set<string>): { lanes: Lane[]; hidden: number } {
  const all = drawable(ss).filter((x) => !pick?.size || pick.has(x.s.id));
  const shown = all.slice(0, MAX_LANES).sort((a, b) => a.s.start.localeCompare(b.s.start));
  const used = new Set<number>();
  const out = shown.map(({ s, ep }) => {
    let c = hash(s.id) % PALETTE.length;
    while (used.has(c)) c = (c + 1) % PALETTE.length;
    used.add(c);
    const stages: Stage[] = [];
    for (const st of ep!.steps) if (stages.at(-1) !== st.stage) stages.push(st.stage);
    if (stages[0] !== "entry" && s.flow?.steps.some((x) => x.stage === "entry")) stages.unshift("entry");
    const edges = new Map<string, [Stage, Stage]>();
    for (let i = 1; i < stages.length; i++) {
      const k = stages[i - 1] + ">" + stages[i];
      edges.delete(k);
      edges.set(k, [stages[i - 1], stages[i]]);
    }
    return {
      id: s.id,
      label: s.label,
      color: c,
      stages,
      edges: [...edges.values()],
      at: stages.at(-1)!,
      active: s.active,
      title: ep!.title,
      since: ep!.start,
      end: ep!.end,
    };
  });
  return { lanes: out, hidden: all.length - shown.length };
}

export const W = 1000,
  Y = 0,
  NW = 92,
  NH = 52;
export const xOf = (i: number) => 54 + i * 148;

// Lane k of n gets its own vertical offset on straight edges and its own arc height.
function arc(i: number, j: number, k: number) {
  return (j > i ? 26 : 24) + 14 * Math.abs(j - i) + k * 5;
}

export function edgePath(a: Stage, b: Stage, k: number, n: number): string {
  const i = IDX[a],
    j = IDX[b];
  const o = (k - (n - 1) / 2) * Math.min(5, 34 / n);
  const x1 = xOf(i),
    x2 = xOf(j);
  if (j === i + 1) return `M ${x1 + NW / 2} ${Y + o} L ${x2 - NW / 2 - 5} ${Y + o}`;
  const h = arc(i, j, k);
  if (j > i) {
    const top = Y - NH / 2;
    return `M ${x1 + o} ${top} C ${x1 + o} ${top - h}, ${x2 + o} ${top - h}, ${x2 + o} ${top - 5}`;
  }
  const bot = Y + NH / 2;
  return `M ${x1 + o} ${bot} C ${x1 + o} ${bot + h}, ${x2 + o} ${bot + h}, ${x2 + o} ${bot + 5}`;
}

// Vertical extent of the drawing, so the diagram has no empty band above or below.
export function bounds(ls: Lane[]): [number, number] {
  let lo = Y - NH / 2 - 14,
    hi = Y + NH / 2 + 14;
  ls.forEach((l, k) =>
    l.edges.forEach(([a, b]) => {
      const i = IDX[a],
        j = IDX[b];
      if (j === i + 1) return;
      const peak = 0.75 * arc(i, j, k) + 10;
      if (j > i) lo = Math.min(lo, Y - NH / 2 - peak);
      else hi = Math.max(hi, Y + NH / 2 + peak);
    }),
  );
  return [lo, hi - lo];
}
