// What the observe page shows and hides: sessions removed by hand, by connection or workspace, or cleared once ended; the same hxoad monitor as the activity overview.
import { api } from "@/lib/api";
import type { Session } from "./model";

export const obsKey = (s: Session) => `obs:${s.id}`;
export const oconnKey = (tok: string) => `oconn:${tok}`;
export const ospaceKey = (ws: string) => `ospace:${ws}`;

export const OBS_WHY: Record<string, string> = {
  obs: "手动移除",
  oconn: "连接已移除",
  ospace: "工作区已移除",
  idle: "结束后自动清理",
};

export const shownObs = (s: Session) => !s.fate || s.fate.status === "active";

/** The 已移除 view: sessions removed one by one, whole connections and workspaces, and sessions the auto rule cleared. */
export function removedObs(sessions: Session[], hidden: { key: string; at: string }[]) {
  const manual = sessions.filter((s) => s.fate?.status === "dismissed" && s.fate.why === "obs");
  const auto = sessions.filter((s) => s.fate?.status === "archived");
  const scopes = hidden.map((h) => {
    const [scope, ...rest] = h.key.split(":");
    const id = rest.join(":");
    const items = sessions.filter((s) => s.fate?.status === "dismissed" && s.fate.why === scope && (scope === "oconn" ? s.tok === id : s.workspaces.includes(id)));
    const label = scope === "oconn" ? (sessions.find((s) => s.tok === id)?.label ?? id) : id;
    return { ...h, scope: scope as "oconn" | "ospace", id, label, items };
  });
  return { manual, auto, scopes, count: manual.length + auto.length + scopes.reduce((t, s) => t + Math.max(1, s.items.length), 0) };
}

export const saveObsLimits = (hide_min: number, retain_days: number) => api<{ pruned: number }>("PUT", "api/observe/settings", { hide_min, retain_days });
