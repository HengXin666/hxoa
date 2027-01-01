// One quota meter of a BotArk account: used / limit and what is left, and when it resets.
import { Progress } from "@hx/ui/ui/progress";
import type { CloudQuota } from "@/lib/api";

/** Tone by how full the quota is: warning from 75%, destructive from 90% */
export function quotaTone(percent: number): "default" | "warning" | "destructive" {
  if (percent >= 90) return "destructive";
  if (percent >= 75) return "warning";
  return "default";
}

/** 1,880 reads as 1.88K and 9,400,000 as 9.4M; below 1000 the number itself, same as hxoa cloud status */
export function compact(n: number): string {
  if (!Number.isFinite(n)) return "-";
  const sign = n < 0 ? "-" : "";
  let v = Math.abs(n);
  let unit = "";
  for (const u of ["K", "M", "B"]) {
    if (v < 1000) break;
    v /= 1000;
    unit = u;
  }
  const digits = v >= 100 ? 0 : v >= 10 ? 1 : 2;
  return sign + String(Number(v.toFixed(digits))) + unit;
}

/** reset_at comes as unix seconds or an ISO time; returns ms or null */
export function toMs(t?: number | string): number | null {
  if (t === undefined || t === null || t === "") return null;
  if (typeof t === "number") return t < 1e12 ? t * 1000 : t;
  const n = Number(t);
  if (Number.isFinite(n)) return toMs(n);
  const d = Date.parse(t);
  return Number.isNaN(d) ? null : d;
}

/** "3 小时 20 分后" style distance to a future time, "即将" once past */
export function until(ms: number, now = Date.now()): string {
  const m = Math.round((ms - now) / 60000);
  if (m <= 0) return "即将";
  if (m < 60) return `${m} 分后`;
  const h = Math.floor(m / 60);
  if (h < 24) return m % 60 ? `${h} 小时 ${m % 60} 分后` : `${h} 小时后`;
  const d = Math.floor(h / 24);
  return h % 24 ? `${d} 天 ${h % 24} 小时后` : `${d} 天后`;
}

const clock = (ms: number) =>
  new Date(ms).toLocaleString(undefined, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });

export function QuotaMeter({ q }: { q: CloudQuota }) {
  const pct = Math.max(0, Math.min(100, Number.isFinite(q.percent) ? q.percent : q.limit > 0 ? (q.used / q.limit) * 100 : 0));
  const reset = toMs(q.reset_at);
  const tone = quotaTone(pct);
  const left = Math.max(0, q.limit - q.used);
  const used = `已用 ${compact(q.used)} / ${compact(q.limit)}`;
  return (
    <div className="grid gap-1">
      <div className="flex items-baseline gap-2 text-xs">
        <span className="shrink-0 font-medium">{q.label}</span>
        <span
          className="text-muted-foreground min-w-0 truncate tabular-nums"
          title={`${q.used.toLocaleString()} / ${q.limit.toLocaleString()}${q.unit ? ` ${q.unit}` : ""}`}
        >
          {used}
        </span>
        <span
          className={
            "ml-auto shrink-0 tabular-nums " +
            (tone === "destructive" ? "text-destructive font-medium" : tone === "warning" ? "text-warning font-medium" : "text-muted-foreground")
          }
        >
          剩 {compact(left)}
        </span>
      </div>
      <Progress value={pct} size="sm" tone={tone} aria-label={`${q.label} ${used}, 剩 ${compact(left)}`} />
      {reset !== null && (
        <span className="text-muted-foreground text-xs" title={new Date(reset).toLocaleString()}>
          {until(reset)}重置 · {clock(reset)}
        </span>
      )}
    </div>
  );
}
