// What a session is doing, in its own plan's words: the current item, the one before it and the one after.
import type { ActStep, AgentActivity } from "@/lib/api";
import { stepTitle } from "./steps";
import { shown } from "./tree";

export type Headline = {
  /** what the row says the session is doing */
  title?: string;
  /** "#id k/n" of a structured plan */
  pos?: string;
  planned: boolean;
  prev?: { title: string; note?: string };
  next?: string;
};

const cut = (s: string | undefined, n: number) => (s && s.length > n ? s.slice(0, n - 1) + "…" : s);

function lastIndex<T>(xs: T[], f: (x: T) => boolean) {
  for (let i = xs.length - 1; i >= 0; i--) if (f(xs[i])) return i;
  return -1;
}

export function headline(a: AgentActivity): Headline {
  const steps = (a.steps ?? []).filter(shown);
  const plan = steps.filter((s) => s.src === "plan");
  if (plan.length) {
    let i = plan.findIndex((s) => s.state === "current" || s.state === "blocked");
    if (i < 0) i = lastIndex(plan, (s) => s.state === "done");
    const cur: ActStep | undefined = plan[i];
    const before = plan.slice(0, Math.max(i, 0));
    const prev = before[lastIndex(before, (s) => s.state === "done")];
    const next = plan.slice(i + 1).find((s) => s.state === "pending" || s.state === "current");
    return {
      title: cur ? stepTitle(cur) : next?.title,
      pos: cur?.id ? "#" + cur.id : undefined,
      planned: true,
      prev: prev && { title: stepTitle(prev), note: cut(prev.note, 40) },
      next: next && next !== cur ? stepTitle(next) : undefined,
    };
  }
  // no structured plan: the newest checkpoint says what it is on
  const ck = steps.filter((s) => s.src === "ckpt");
  const prev = ck.at(-1);
  // without a checkpoint only the phase is known; its raw command stays in the 当前步 column
  const cur = steps.find((s) => s.state === "current" || s.state === "blocked") ?? steps.at(-1);
  return {
    title: cut(a.ckpt?.decision, 60) ?? (cur ? stepTitle(cur) : undefined),
    planned: false,
    prev: prev && { title: stepTitle(prev), note: cut(prev.note, 40) },
  };
}
