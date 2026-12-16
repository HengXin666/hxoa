// Polls /api/activity every 2s while the tab is visible and ticks a server-aligned clock every 20s.
import * as React from "react";
import { ApiError, type Activity } from "@/lib/api";

const POLL = 2000;

// /api/activity answers the bare Activity shape (shared with /v1/admin/activity), with no `ok` field, so api() does not fit.
async function fetchActivity(): Promise<Activity> {
  const r = await fetch("api/activity", { credentials: "same-origin" });
  let j: any = null;
  try {
    j = await r.json();
  } catch {
    throw new ApiError(`服务器返回 ${r.status}`, r.status);
  }
  if (!r.ok || !Array.isArray(j?.agents)) throw new ApiError(j?.error || "请求失败", r.status, j?.code);
  return j as Activity;
}

export function useActivity(onLogin?: () => void) {
  const [data, setData] = React.useState<Activity | null>(null);
  const [error, setError] = React.useState("");
  // server time minus local time, so `serverNow()` matches the times in the payload
  const skew = React.useRef(0);
  const last = React.useRef("");
  const poke = React.useRef<() => void>(() => {});

  React.useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    let alive = true;
    // one request at a time; a poke during one asks for another right after it
    let busy = false;
    let again = false;
    const tick = async () => {
      timer = undefined;
      if (document.hidden) return;
      busy = true;
      try {
        const a = await fetchActivity();
        if (!alive) return;
        skew.current = Date.parse(a.now) - Date.now();
        // an unchanged reply keeps the old object, so nothing re-renders
        const key = JSON.stringify([a.agents, a.monitor]);
        if (key !== last.current) {
          last.current = key;
          setData(a);
        }
        setError("");
      } catch (e) {
        if (!alive) return;
        if (e instanceof ApiError && e.code === "login") onLogin?.();
        else setError((e as Error).message);
      } finally {
        busy = false;
      }
      if (alive && !document.hidden) timer = setTimeout(tick, again ? 0 : POLL);
      again = false;
    };
    const onVis = () => {
      if (!document.hidden && !timer && !busy) tick();
    };
    poke.current = () => {
      if (busy) {
        again = true;
        return;
      }
      if (timer) clearTimeout(timer);
      tick();
    };
    tick();
    document.addEventListener("visibilitychange", onVis);
    return () => {
      alive = false;
      if (timer) clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVis);
    };
  }, [onLogin]);

  const refresh = React.useCallback(() => poke.current(), []);
  return { data, error, skew, refresh };
}

/** Times on the page step by the minute, so a 20s tick keeps them within a third of one. */
const TICK = 20_000;

/** Server-aligned "now" that re-renders every TICK (paused while hidden). */
export function useNow(skew: React.RefObject<number>) {
  const [now, setNow] = React.useState(() => Date.now() + skew.current);
  React.useEffect(() => {
    const t = setInterval(() => {
      if (!document.hidden) setNow(Date.now() + skew.current);
    }, TICK);
    return () => clearInterval(t);
  }, [skew]);
  return now;
}
