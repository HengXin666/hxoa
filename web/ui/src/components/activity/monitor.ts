// The owner's say over what the overview watches: dismiss and restore lanes, connections and workspaces, and the auto thresholds.
import * as React from "react";
import { toast } from "sonner";
import { api, type AgentActivity } from "@/lib/api";
import { spaceOf } from "./tree";

/** Keys hxoad keeps dismissals under. */
export const laneKey = (a: AgentActivity) => `lane:${a.id}`;
export const connKey = (tok: string) => `conn:${tok}`;
export const spaceKey = (name: string) => `space:${name}`;

/** Why a lane left the overview, by ActFate.why. */
export const WHY: Record<string, string> = {
  lane: "手动移除",
  conn: "连接已移除",
  space: "工作区已移除",
  plan: "计划完成",
  merged: "PR 已合并",
  closed: "issue 已关闭",
  bye: "连接已登出",
  idle: "无信号归档",
};

export const whyOf = (a: AgentActivity) => {
  const f = a.fate;
  if (!f) return "";
  if (f.status === "archived") return WHY.idle;
  return WHY[f.why ?? ""] ?? "";
};

const post = (path: string, keys: string[]) => api("POST", `api/activity/${path}`, { keys });

export type Monitor = {
  sel: Set<string>;
  toggle: (key: string) => void;
  clearSel: () => void;
  hide: (keys: string[], what: string) => Promise<void>;
  restore: (keys: string[], what: string) => Promise<void>;
  clearDone: () => Promise<void>;
};

/** Every action re-polls at once through refresh, and a dismissal offers an undo. */
export function useMonitor(refresh: () => void): Monitor {
  const [sel, setSel] = React.useState<Set<string>>(new Set());
  const toggle = React.useCallback((key: string) => {
    setSel((prev) => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  }, []);
  const clearSel = React.useCallback(() => setSel(new Set()), []);
  const run = React.useCallback(
    async (fn: () => Promise<unknown>, ok: string, undo?: () => Promise<unknown>) => {
      try {
        await fn();
        refresh();
        toast.success(ok, undo ? { action: { label: "撤销", onClick: () => void undo().then(refresh) } } : undefined);
      } catch (e) {
        toast.error((e as Error).message);
      }
    },
    [refresh],
  );
  const hide = React.useCallback(
    async (keys: string[], what: string) => {
      setSel((prev) => new Set([...prev].filter((k) => !keys.includes(k))));
      await run(
        () => post("hide", keys),
        `已移除监控: ${what}`,
        () => post("restore", keys),
      );
    },
    [run],
  );
  const restore = React.useCallback((keys: string[], what: string) => run(() => post("restore", keys), `已恢复监控: ${what}`), [run]);
  const clearDone = React.useCallback(() => run(() => api("POST", "api/activity/clear-done"), "已清除所有已完成的会话, 在 已移除 里可以恢复"), [run]);
  return { sel, toggle, clearSel, hide, restore, clearDone };
}

/** What the 已移除 view lists: dismissed lanes, lanes hidden by the auto rules, and dismissed connections and workspaces. */
export function removed(agents: AgentActivity[], hidden: { key: string; at: string }[]) {
  const manual = agents.filter((a) => a.fate?.status === "dismissed" && a.fate.why === "lane");
  const auto = agents.filter((a) => a.fate?.status === "archived" || (a.fate?.status === "done" && a.fate.hidden));
  const scopes = hidden.map((h) => {
    const [scope, ...rest] = h.key.split(":");
    const id = rest.join(":");
    const lanes = agents.filter((a) => a.fate?.status === "dismissed" && (scope === "conn" ? a.tok === id : spaceOf(a) === id) && a.fate.why === scope);
    const label = scope === "conn" ? (agents.find((a) => a.tok === id)?.label ?? id) : id;
    return { ...h, scope: scope as "conn" | "space", id, label, lanes };
  });
  return { manual, auto, scopes, count: manual.length + auto.length + scopes.reduce((t, s) => t + Math.max(1, s.lanes.length), 0) };
}

export const saveLimits = (done_hide_min: number, idle_archive_min: number) => api("PUT", "api/activity/settings", { done_hide_min, idle_archive_min });
