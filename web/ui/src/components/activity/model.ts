// What the owner reads off a lane: its status in words, why it needs a look, and what changed since they last looked.
import * as React from "react";
import type { AgentActivity, Attn, AttnKind } from "@/lib/api";
import { hrefOf } from "@/lib/routes";
import { ms } from "./time";

export type Status = "doing" | "waiting" | "idle" | "done";

type Tone = "success" | "warning" | "muted" | "info" | "destructive";

export const STATUS: Record<Status, { label: string; tone: Tone; hint: string }> = {
  doing: { label: "在做", tone: "success", hint: "在跑命令, 或 2 分钟内有操作" },
  waiting: { label: "等待", tone: "warning", hint: "2 到 30 分钟没有操作" },
  idle: { label: "空闲", tone: "muted", hint: "超过 30 分钟没有操作" },
  done: { label: "已结束", tone: "info", hint: "计划全部完成, 没有在跑的命令" },
};

export function status(a: AgentActivity): Status {
  if (a.state === "working") return "doing";
  if (a.plan && a.plan.steps.length > 0 && a.plan.done >= a.plan.steps.length) return "done";
  return a.state === "idle" ? "waiting" : "idle";
}

/** event: raised by one outcome, so viewing the lane acknowledges it; otherwise it lasts while the state does. */
export const ATTN: Record<AttnKind, { label: string; event: boolean; tone: Tone }> = {
  exec_failed: { label: "命令失败", event: true, tone: "destructive" },
  gate_failed: { label: "提交检查未过", event: true, tone: "destructive" },
  skip_check: { label: "跳过了提交检查", event: true, tone: "warning" },
  denied: { label: "被 pstack 拒绝", event: true, tone: "destructive" },
  long_exec: { label: "命令跑得太久", event: false, tone: "warning" },
  stalled: { label: "计划停住了", event: false, tone: "warning" },
};

/** What the owner saw of a lane the last time they looked at it; ack is when they last acknowledged its failures. */
export type Seen = { at: number; ack: number; started: string; ckpts: number; fails: number; writes: number };
type SeenMap = Record<string, Seen>;

const KEY = "hxoa.activity.seen";

function load(): SeenMap {
  try {
    return JSON.parse(localStorage.getItem(KEY) ?? "{}") as SeenMap;
  } catch {
    return {};
  }
}

/** A lane the owner has never looked at counts from its first op; a lane that restarted counts from zero. */
export function baseline(a: AgentActivity, s: Seen | undefined): Seen {
  if (!s || s.started !== a.started) return { at: 0, ack: 0, started: a.started, ckpts: 0, fails: 0, writes: 0 };
  return { ...s, ack: s.ack ?? 0 };
}

export function digest(a: AgentActivity, s: Seen | undefined) {
  const b = baseline(a, s);
  return { ckpts: Math.max(0, a.ckpts - b.ckpts), fails: Math.max(0, a.fails - b.fails), writes: Math.max(0, a.writes - b.writes) };
}

export const snapshot = (a: AgentActivity, now: number, ack: number): Seen => ({
  at: now,
  ack,
  started: a.started,
  ckpts: a.ckpts,
  fails: a.fails,
  writes: a.writes,
});

/** Open reasons the owner has not acknowledged: event reasons from before their last look are hidden. */
export function openAttention(a: AgentActivity, s: Seen | undefined): Attn[] {
  const ack = baseline(a, s).ack;
  return a.attention.filter((x) => !ATTN[x.kind].event || ms(x.at) > ack);
}

/** lastSeen per lane in localStorage, shared by every view and other tabs. */
export function useSeen() {
  const [seen, setSeen] = React.useState<SeenMap>(load);
  React.useEffect(() => {
    const on = (e: StorageEvent) => e.key === KEY && setSeen(load());
    window.addEventListener("storage", on);
    return () => window.removeEventListener("storage", on);
  }, []);
  /** ack false only moves the baseline (a first visit), leaving failures open. */
  const mark = React.useCallback((lanes: AgentActivity[], now: number, ack = true) => {
    setSeen((prev) => {
      const next = { ...prev };
      for (const a of lanes) next[a.id] = snapshot(a, now, ack ? now : baseline(a, prev[a.id]).ack);
      localStorage.setItem(KEY, JSON.stringify(next));
      return next;
    });
  }, []);
  return { seen, mark };
}

export const laneHref = (id: string, step?: number) => hrefOf({ kind: "activity", agent: id, step });

const SCROLL = "hxoa.activity.scroll";
const scroller = () => document.querySelector("main");

/** Remembers how far the overview was scrolled before a lane's page opens. */
export const saveScroll = () => sessionStorage.setItem(SCROLL, String(scroller()?.scrollTop ?? 0));

/** Puts the overview back where it was once its lanes have rendered; a detail page starts at the top. */
export function useScroll(page: "overview" | "detail", ready: boolean) {
  const done = React.useRef(false);
  React.useLayoutEffect(() => {
    if (!ready || done.current) return;
    done.current = true;
    const el = scroller();
    if (el) el.scrollTop = page === "overview" ? Number(sessionStorage.getItem(SCROLL)) || 0 : 0;
  }, [page, ready]);
}
