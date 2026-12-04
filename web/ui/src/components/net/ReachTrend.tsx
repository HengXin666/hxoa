import * as React from "react";
import { ComboChart } from "@hx/ui/data";
import { api, type ReachHour } from "@/lib/api";
import { axisMs, pct, VIA_TEXT } from "@/lib/reach";
import { RANGES, slotLabel, slots, type Range } from "@/lib/trend";
import { RangeChips } from "./RangeChips";

// ReachTrend charts the public URL probes over time: failed probes as bars, latency as lines.
export default function ReachTrend({ current }: { current: string }) {
  const [rows, setRows] = React.useState<ReachHour[]>([]);
  const [range, setRange] = React.useState<Range>("24h");
  const [via, setVia] = React.useState<string>("");
  React.useEffect(() => {
    let live = true;
    const load = () => api<{ hours: ReachHour[] }>("GET", "api/tunnel/hours").then((r) => live && setRows(r.hours), () => {});
    load();
    const t = setInterval(load, 60000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, []);
  const vias = [...new Set(rows.map((r) => r.via))];
  const pickVia = via && vias.includes(via) ? via : vias.includes(current) ? current : (vias[0] ?? "");
  const r = RANGES.find((x) => x.key === range)!;
  const data = slots(rows.filter((x) => x.via === pickVia), r.hours, r.step).map(({ at, rows }) => {
    const n = rows.reduce((a, b) => a + b.n, 0);
    const ok = rows.reduce((a, b) => a + b.ok, 0);
    return {
      t: slotLabel(at, r.step),
      bad: n - ok,
      avail: n ? ok / n : 0,
      avg: ok ? Math.round(rows.reduce((a, b) => a + b.avg_ms * b.ok, 0) / ok) : null,
      p95: Math.max(0, ...rows.map((b) => b.p95_ms)) || null,
    };
  });
  if (!rows.length) return null;
  const n = data.reduce((a, b) => a + b.bad, 0);
  return (
    <div className="grid gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <RangeChips value={range} items={RANGES} onChange={setRange} />
        {vias.length > 1 && <RangeChips value={pickVia} items={vias.map((v) => ({ key: v, label: VIA_TEXT[v] ?? v }))} onChange={setVia} />}
        <span className="text-muted-foreground ml-auto text-xs">
          {data.length ? `${r.label}内不通 ${n} 次, 最差的一格可用率 ${pct(Math.min(...data.map((d) => d.avail)))}` : "这个时间段没有数据"}
        </span>
      </div>
      {data.length > 0 && (
        <ComboChart
          data={data}
          x="t"
          height={200}
          bars={[{ key: "bad", label: "不通次数", color: "var(--destructive)" }]}
          lines={[
            { key: "avg", label: "平均延迟", color: "var(--chart-2)" },
            { key: "p95", label: "P95 延迟", color: "var(--chart-4)" },
          ]}
          barFormatter={(v) => String(Math.round(v))}
          lineFormatter={axisMs}
        />
      )}
    </div>
  );
}
