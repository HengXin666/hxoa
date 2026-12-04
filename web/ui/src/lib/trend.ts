export type Range = "24h" | "7d" | "30d";

export const RANGES: { key: Range; label: string; hours: number; step: number }[] = [
  { key: "24h", label: "24 小时", hours: 24, step: 1 },
  { key: "7d", label: "7 天", hours: 24 * 7, step: 4 },
  { key: "30d", label: "30 天", hours: 24 * 30, step: 24 },
];

const pad = (n: number) => String(n).padStart(2, "0");

// slotLabel names a chart bucket starting at t, as fine as its step.
export function slotLabel(t: Date, step: number): string {
  const d = `${pad(t.getMonth() + 1)}-${pad(t.getDate())}`;
  if (step >= 24) return d;
  if (step > 1) return `${d} ${pad(t.getHours())}时`;
  return `${pad(t.getHours())}:00`;
}

// slots groups hourly rows into step-hour buckets over the last `hours`, oldest first.
// Local midnight aligns day buckets, so a 30 day chart has one bar per calendar day.
export function slots<T extends { at: string }>(rows: T[], hours: number, step: number): { at: Date; rows: T[] }[] {
  const now = Date.now();
  const from = now - hours * 3600e3;
  const m = new Map<number, T[]>();
  for (const r of rows) {
    const t = new Date(r.at);
    if (t.getTime() < from) continue;
    const k = new Date(t);
    k.setMinutes(0, 0, 0);
    if (step >= 24) k.setHours(0);
    else k.setHours(Math.floor(k.getHours() / step) * step);
    const key = k.getTime();
    m.set(key, [...(m.get(key) ?? []), r]);
  }
  return [...m.entries()].sort((a, b) => a[0] - b[0]).map(([k, rows]) => ({ at: new Date(k), rows }));
}

export const FAIL_TEXT: Record<string, string> = {
  timeout: "超时",
  reset: "连接被断开",
  dns: "域名解析失败",
  refused: "连接被拒",
  dial: "连不上",
  read: "读响应失败",
};

export function failText(k?: string): string {
  if (!k) return "";
  if (k.startsWith("edge")) return `隧道返回 ${k.slice(4)} (没到 hxoad)`;
  return FAIL_TEXT[k] ?? k;
}
