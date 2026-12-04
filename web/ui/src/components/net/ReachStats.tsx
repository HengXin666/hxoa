import * as React from "react";
import { Activity } from "lucide-react";
import { api, type ReachReport } from "@/lib/api";
import { ms, pct, VIA_TEXT } from "@/lib/reach";
import { cn } from "@/lib/utils";
import ReachTrend from "./ReachTrend";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

const WINDOWS = ["1h", "24h", "7d", "30d"];

// ReachStats shows how often the public URL answered and how fast, per tunnel path.
export default function ReachStats() {
  const [r, setR] = React.useState<ReachReport | null>(null);
  React.useEffect(() => {
    let live = true;
    const load = () => api<{ reach: ReachReport }>("GET", "api/tunnel/reach").then((x) => live && setR(x.reach), () => {});
    load();
    const t = setInterval(load, 30000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, []);
  if (!r) return null;
  const recent = r.recent.slice(-90);
  return (
    <div className="bg-card grid gap-4 rounded-xl border p-5">
      <div className="flex items-start gap-3">
        <Activity className="text-muted-foreground mt-0.5 size-5 shrink-0" />
        <div className="min-w-0 flex-1">
          <div className="font-medium">稳定性</div>
          <p className="text-muted-foreground mt-1 text-sm">
            hxoad 每 {r.every_s} 秒从公网地址回连自己一次, 和 AI 走同一条路。可用率低或延迟高, 连上了也会超时丢消息, 换一种方式对比看。
          </p>
        </div>
      </div>
      {recent.length > 0 && (
        <div className="grid gap-1">
          <div className="flex h-6 items-end gap-px" aria-label="最近的探测">
            {recent.map((s) => (
              <span
                key={s.at}
                title={`${new Date(s.at).toLocaleTimeString()} ${VIA_TEXT[s.via] ?? s.via} ${s.ok ? s.ms + " ms" : s.detail ?? "不通"}`}
                className={cn("w-1.5 rounded-sm", s.ok ? (s.ms > 2000 ? "bg-amber-500" : "bg-success") : "bg-destructive")}
                style={{ height: s.ok ? `${Math.max(25, Math.min(100, s.ms / 20))}%` : "100%" }}
              />
            ))}
          </div>
          <div className="text-muted-foreground flex justify-between text-xs">
            <span>{new Date(recent[0].at).toLocaleTimeString()}</span>
            <span>绿: 通, 黄: 慢于 2 秒, 红: 不通</span>
            <span>现在</span>
          </div>
        </div>
      )}
      <ReachTrend current={r.last?.via ?? ""} />
      {r.paths.length === 0 ? (
        <p className="text-muted-foreground text-sm">还没有数据, 有公网地址后一分钟内出第一条。</p>
      ) : (
        <Table className="text-sm">
          <TableHeader>
            <TableRow>
              <TableHead>方式</TableHead>
              {WINDOWS.map((w) => (
                <TableHead key={w} className="text-right">
                  {w} 可用率
                </TableHead>
              ))}
              <TableHead className="text-right">24h 延迟 均值 / 中位 / P95</TableHead>
              <TableHead className="text-right">24h 断线</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {r.paths.map((p) => {
              const d = p.windows["24h"];
              return (
                <TableRow key={p.via}>
                  <TableCell className="font-medium">{VIA_TEXT[p.via] ?? p.via}</TableCell>
                  {WINDOWS.map((w) => {
                    const x = p.windows[w];
                    return (
                      <TableCell key={w} className={cn("text-right tabular-nums", x && x.avail >= 0 && x.avail < 0.99 && "text-destructive")} title={x ? `${x.ok}/${x.n}` : ""}>
                        {x ? pct(x.avail) : "-"}
                      </TableCell>
                    );
                  })}
                  <TableCell className="text-right tabular-nums">
                    {d ? `${ms(d.avg_ms)} / ≤${ms(d.p50_ms)} / ≤${ms(d.p95_ms)}` : "-"}
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{d ? d.drops : "-"}</TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}
    </div>
  );
}
