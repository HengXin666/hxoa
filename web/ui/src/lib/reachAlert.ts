// Debounces public reachability probes into up/down transitions for the disconnect alert.
import type { ReachBrief } from "@/lib/api";

/** Consecutive failed probes before the link counts as down; hxoad probes once a minute. */
export const DOWN_AFTER = 2;

export type ReachWatch = { at: string; fails: number; down: boolean; since?: string };
export type ReachEvent = "down" | "up" | null;

export const initialWatch: ReachWatch = { at: "", fails: 0, down: false };

/**
 * Feeds the newest probe; each probe counts once, keyed by its time. A failure streak that began
 * before the page loaded counts from the server's down_since, so a reload does not restart it.
 */
export function stepReach(w: ReachWatch, reach: ReachBrief | null | undefined, publicUrl: string): [ReachWatch, ReachEvent] {
  const last = reach?.last;
  if (!publicUrl || !last) return [initialWatch, null];
  if (last.at === w.at) return [w, null];
  if (last.ok) return [{ at: last.at, fails: 0, down: false }, w.down ? "up" : null];
  const since = reach?.down_since || w.since || last.at;
  const streak = Date.parse(last.at) - Date.parse(since) >= 50_000 ? DOWN_AFTER : 0;
  const fails = Math.max(w.fails + 1, streak);
  const down = fails >= DOWN_AFTER;
  return [{ at: last.at, fails, down, since }, down && !w.down ? "down" : null];
}
