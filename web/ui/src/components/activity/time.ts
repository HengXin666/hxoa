// Duration and clock formatting for the activity view.

export const ms = (iso: string) => Date.parse(iso);

/** 3s, 4m 12s, 1h 05m */
export function fmtDur(d: number): string {
  const s = Math.max(0, Math.floor(d / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${String(m % 60).padStart(2, "0")}m`;
}

/** Short duration for exec ms values in the timeline: 820ms, 4.2s, 7m 03s */
export function fmtMs(d: number): string {
  if (d < 1000) return `${d}ms`;
  if (d < 60_000) return `${(d / 1000).toFixed(1)}s`;
  return fmtDur(d);
}

/** 刚刚, 3 分钟前, 2 小时前; minute steps, so a 20s tick never changes it mid-minute */
export function ago(d: number): string {
  const s = Math.floor(d / 1000);
  if (s < 60) return "刚刚";
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} 分钟前`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h} 小时前`;
  return `${Math.floor(h / 24)} 天前`;
}

/** 不到 1 分钟, 4 分钟, 1 小时 05 分: elapsed time at minute steps */
export function span(d: number): string {
  const m = Math.floor(Math.max(0, d) / 60_000);
  if (m < 1) return "不到 1 分钟";
  if (m < 60) return `${m} 分钟`;
  return `${Math.floor(m / 60)} 小时 ${String(m % 60).padStart(2, "0")} 分`;
}

export function hm(iso: string): string {
  const d = new Date(iso);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

export function clock(iso: string): string {
  const d = new Date(iso);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}:${String(d.getSeconds()).padStart(2, "0")}`;
}

/** Commands running longer than this are highlighted. */
export const LONG_EXEC = 5 * 60_000;
