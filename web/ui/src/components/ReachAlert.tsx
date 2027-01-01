// Disconnect alert: browser notifications on public reach down/up, a red banner and a down tab title and icon.
import * as React from "react";
import { BellRing, CloudOff } from "lucide-react";
import { toast } from "sonner";
import type { ReachBrief } from "@/lib/api";
import { initialWatch, stepReach, type ReachWatch } from "@/lib/reachAlert";
import { Switch } from "@/components/ui/switch";
import { fmtDur } from "@/components/activity/time";
import { navigate } from "@/lib/routes";

const KEY = "hxoa.reachAlert";
const DOWN_ICON =
  "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Crect width='32' height='32' rx='8' fill='%23dc2626'/%3E%3Ctext x='16' y='22' font-size='17' font-family='sans-serif' font-weight='700' fill='white' text-anchor='middle'%3E!%3C/text%3E%3C/svg%3E";

const supported = () => typeof window !== "undefined" && "Notification" in window && window.isSecureContext;

function notify(title: string, body: string) {
  if (!supported() || Notification.permission !== "granted") return;
  const n = new Notification(title, { body, tag: "hxoa-reach", icon: DOWN_ICON });
  n.onclick = () => {
    window.focus();
    navigate({ kind: "net" });
    n.close();
  };
}

/** The 「断线提醒」 preference, persisted; turning it on asks for notification permission. */
export function useAlertPref() {
  const [on, setOn] = React.useState(() => localStorage.getItem(KEY) === "1");
  const set = React.useCallback(async (v: boolean) => {
    if (v && supported() && Notification.permission !== "granted") {
      const p = await Notification.requestPermission();
      if (p !== "granted") {
        toast.error("浏览器拒绝了通知权限, 在地址栏左边的站点设置里打开后再试");
        return;
      }
    }
    localStorage.setItem(KEY, v ? "1" : "0");
    setOn(v);
  }, []);
  return { on, set };
}

/** Tracks reachability from /api/state, fires notifications and keeps the tab title and icon in sync. */
export function useReachAlert(reach: ReachBrief | undefined, publicUrl: string, notifyOn: boolean) {
  const [w, setW] = React.useState<ReachWatch>(initialWatch);
  const ref = React.useRef(w);
  const pref = React.useRef(notifyOn);
  pref.current = notifyOn;

  React.useEffect(() => {
    const [next, ev] = stepReach(ref.current, reach, publicUrl);
    if (next === ref.current) return;
    const was = ref.current;
    ref.current = next;
    setW(next);
    if (!pref.current) return;
    if (ev === "down") notify("hxoa 公网断开了", `${publicUrl} 连续 ${next.fails} 次探测失败, AI 现在连不上这台机器`);
    if (ev === "up") notify("hxoa 公网恢复了", `断开了 ${fmtDur(Date.parse(next.at) - Date.parse(was.since ?? next.at))}, 现在能连上`);
  }, [reach, publicUrl]);

  React.useEffect(() => {
    if (!w.down) return;
    const title = document.title;
    const link = document.querySelector<HTMLLinkElement>("link[rel=icon]");
    const icon = link?.href;
    document.title = "(断开) " + title;
    if (link) link.href = DOWN_ICON;
    return () => {
      document.title = title;
      if (link && icon) link.href = icon;
    };
  }, [w.down]);

  return w;
}

export function ReachBanner({ w, now, onOpen }: { w: ReachWatch; now: number; onOpen: () => void }) {
  if (!w.down) return null;
  return (
    <div
      role="alert"
      className="bg-destructive text-white flex shrink-0 items-center gap-3 px-4 py-2 text-sm motion-safe:animate-[reach-flash_2s_ease-in-out_infinite]"
    >
      <CloudOff className="size-4 shrink-0" />
      <span className="min-w-0 flex-1 truncate">公网断开了{w.since ? ` ${fmtDur(now - Date.parse(w.since))}` : ""}, AI 现在连不上这台机器</span>
      <button type="button" onClick={onOpen} className="shrink-0 rounded-md bg-white/15 px-2 py-0.5 text-xs font-medium hover:bg-white/25">
        去看看
      </button>
    </div>
  );
}

export function AlertToggle({ on, onChange }: { on: boolean; onChange: (v: boolean) => void }) {
  const ok = supported();
  return (
    <label
      className="text-muted-foreground flex cursor-pointer items-center gap-1.5 text-sm"
      title={ok ? "公网断开和恢复时弹浏览器通知" : "浏览器通知只在 https 或 localhost 下可用"}
    >
      <BellRing className="size-4" />
      <span className="hidden min-[1440px]:inline">断线提醒</span>
      <Switch checked={on && ok} disabled={!ok} onCheckedChange={onChange} aria-label="断线提醒" />
    </label>
  );
}
