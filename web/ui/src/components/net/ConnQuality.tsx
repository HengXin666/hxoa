import * as React from "react";
import { ChevronRight, Users } from "lucide-react";
import { ComboChart, Sparkline } from "@hx/ui/data";
import { api, type ConnView } from "@/lib/api";
import { axisMs, ms, pct } from "@/lib/reach";
import { failText, RANGES, slotLabel, slots, type Range } from "@/lib/trend";
import { cn } from "@/lib/utils";
import { RangeChips } from "./RangeChips";

const RANGE_CONN = RANGES.filter((r) => r.key !== "30d");

// ConnQuality shows how each AI connection's requests actually went: answered, failed, and how long they spent on the way.
export default function ConnQuality() {
  const [range, setRange] = React.useState<Range>("24h");
  const [conns, setConns] = React.useState<ConnView[] | null>(null);
  const [open, setOpen] = React.useState<string | null>(null);
  const r = RANGES.find((x) => x.key === range)!;
  React.useEffect(() => {
    let live = true;
    const load = () => api<{ conns: ConnView[] }>("GET", `api/conns/stats?hours=${r.hours}`).then((x) => live && setConns(x.conns), () => {});
    load();
    const t = setInterval(load, 30000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [r.hours]);
  if (!conns) return null;
  return (
    <div className="bg-card grid gap-4 rounded-xl border p-5">
      <div className="flex items-start gap-3">
        <Users className="text-muted-foreground mt-0.5 size-5 shrink-0" />
        <div className="min-w-0 flex-1">
          <div className="font-medium">各连接的体验</div>
          <p className="text-muted-foreground mt-1 text-sm">
            每个 AI 连接的真实请求: 成功率算上 AI 那头发出去却没收到回应的 (由新版 hxoa 下次请求时补报); 往返是一次请求花在网络和隧道上的时间, 不含 hxoad 自己处理的时间。点一行看趋势。
          </p>
        </div>
        <RangeChips value={range} items={RANGE_CONN} onChange={setRange} />
      </div>
      {conns.length === 0 ? (
        <p className="text-muted-foreground text-sm">{r.label}内没有连接发过请求。</p>
      ) : (
        <div className="grid text-sm">
          <div className="text-muted-foreground grid grid-cols-[minmax(9rem,1.4fr)_4rem_4.5rem_8rem_5rem_minmax(7rem,1fr)_6rem] items-center gap-3 border-b pb-2 text-xs">
            <span>连接</span>
            <span className="text-right">请求</span>
            <span className="text-right">成功率</span>
            <span className="text-right">往返 中位 / P95</span>
            <span className="text-right">hxoad P95</span>
            <span>失败</span>
            <span>往返趋势</span>
          </div>
          {conns.map((c) => (
            <Row key={c.id} c={c} step={r.step} hours={r.hours} open={open === c.id} onToggle={() => setOpen(open === c.id ? null : c.id)} />
          ))}
        </div>
      )}
    </div>
  );
}

function Row({ c, step, hours, open, onToggle }: { c: ConnView; step: number; hours: number; open: boolean; onToggle: () => void }) {
  const bad = c.err + c.abort + c.fail;
  const reports = c.net_n > 0;
  const spark = c.hours.map((h) => (reports ? h.net_p95 : h.bad));
  const fails = [c.fail && `无响应 ${c.fail}`, c.abort && `中断 ${c.abort}`, c.err && `服务端出错 ${c.err}`].filter(Boolean).join(" · ");
  return (
    <>
      <button
        onClick={onToggle}
        className="hover:bg-accent/50 grid cursor-pointer grid-cols-[minmax(9rem,1.4fr)_4rem_4.5rem_8rem_5rem_minmax(7rem,1fr)_6rem] items-center gap-3 border-b py-2 text-left"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <ChevronRight className={cn("text-muted-foreground size-3.5 shrink-0 transition-transform", open && "rotate-90")} />
          <span className={cn("size-2 shrink-0 rounded-full", c.online ? "bg-success" : "bg-muted-foreground/40")} title={c.online ? "在线" : "离线"} />
          <span className="truncate font-medium">{c.label}</span>
          <span className="text-muted-foreground truncate text-xs">
            {c.ws}
            {c.gone ? " · 已删除" : ""}
          </span>
        </span>
        <span className="text-right tabular-nums">{c.n}</span>
        <span className={cn("text-right tabular-nums", c.ok_rate >= 0 && c.ok_rate < 0.95 && "text-destructive")}>{pct(c.ok_rate)}</span>
        <span className="text-right tabular-nums" title={reports ? `平均 ${ms(c.net_avg)}, ${c.net_n} 次上报` : "这个连接的 hxoa 版本太旧, 不上报往返时间"}>
          {reports ? `≤${ms(c.net_p50)} / ≤${ms(c.net_p95)}` : <span className="text-muted-foreground text-xs">旧客户端</span>}
        </span>
        <span className="text-right tabular-nums">{c.srv_p95 ? `≤${ms(c.srv_p95)}` : "-"}</span>
        <span className={cn("truncate text-xs", bad ? "text-destructive" : "text-muted-foreground")} title={fails + (c.last_fail ? `\n最近一次没回应: ${failText(c.last_fail)}` : "")}>
          {bad ? fails : "无"}
        </span>
        <span className="h-6" title={reports ? "每小时往返 P95" : "每小时失败次数"}>
          {spark.length > 1 ? <Sparkline values={spark} height={24} color={reports ? "var(--chart-2)" : "var(--destructive)"} animate={false} /> : null}
        </span>
      </button>
      {open && <Detail c={c} step={step} hours={hours} />}
    </>
  );
}

function Detail({ c, step, hours }: { c: ConnView; step: number; hours: number }) {
  const data = slots(c.hours, hours, step).map(({ at, rows }) => {
    const n = rows.reduce((a, b) => a + b.n, 0);
    const bad = rows.reduce((a, b) => a + b.bad, 0);
    const withNet = rows.filter((b) => b.net_avg > 0);
    return {
      t: slotLabel(at, step),
      ok: Math.max(0, n - bad),
      bad,
      avg: withNet.length ? Math.round(withNet.reduce((a, b) => a + b.net_avg, 0) / withNet.length) : null,
      p95: Math.max(0, ...rows.map((b) => b.net_p95)) || null,
    };
  });
  return (
    <div className="bg-muted/30 grid gap-2 border-b px-3 py-3">
      <ComboChart
        data={data}
        x="t"
        height={180}
        stacked
        bars={[
          { key: "ok", label: "成功", color: "var(--chart-2)" },
          { key: "bad", label: "失败", color: "var(--destructive)" },
        ]}
        lines={c.net_n > 0 ? [
          { key: "avg", label: "往返平均", color: "var(--chart-1)" },
          { key: "p95", label: "往返 P95", color: "var(--chart-4)" },
        ] : []}
        barFormatter={(v) => String(Math.round(v))}
        lineFormatter={axisMs}
      />
      <p className="text-muted-foreground text-xs">
        hxoad 处理 中位 ≤{ms(c.srv_p50)}, P95 ≤{ms(c.srv_p95)} (不算 exec 跑命令的时间)
        {c.last_fail && c.fail_at ? ` · 最近一次没回应 ${new Date(c.fail_at).toLocaleString()}: ${failText(c.last_fail)}` : ""}
      </p>
    </div>
  );
}
