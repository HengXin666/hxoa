// Top strip: state counts and totals as stat tiles, then the parallel timeline of every agent.
import { Activity, Hourglass, PenLine, TerminalSquare } from "lucide-react";
import { StatTile } from "@hx/ui/data";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import ParallelTimeline from "./ParallelTimeline";
import { KIND_ORDER, KIND_STYLE } from "./ops";
import { fmtDur, ms } from "./time";

export default function SummaryStrip({ agents, now }: { agents: AgentActivity[]; now: number }) {
  const n = (s: AgentActivity["state"]) => agents.filter((a) => a.state === s).length;
  const writes = agents.reduce((t, a) => t + a.writes, 0);
  const files = new Set(agents.flatMap((a) => a.files)).size;
  const running = agents.filter((a) => a.current);
  const longest = Math.max(0, ...running.map((a) => now - ms(a.current!.since)));
  // ops per minute summed over every agent, the same 30 buckets the bands use
  const total = Array.from({ length: 30 }, (_, i) => agents.reduce((t, a) => t + (a.spark[i] ?? 0), 0));

  return (
    <section className="grid gap-3">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatTile icon={<Activity />} label="工作中" value={n("working")} extra={`/ ${agents.length} 个 Agent`} color="var(--success)" values={total} />
        <StatTile icon={<Hourglass />} label="空闲" value={n("idle")} extra={`沉寂 ${n("quiet")}`} color="var(--warning)" />
        <StatTile
          icon={<TerminalSquare />}
          label="正在跑的命令"
          value={running.length}
          extra={running.length ? `最长 ${fmtDur(longest)}` : "没有"}
          color="var(--chart-2)"
        />
        <StatTile icon={<PenLine />} label="累计写入" value={writes} extra={`${files} 个文件`} color="var(--chart-4)" />
      </div>
      <div className="bg-card grid gap-3 rounded-xl border p-4">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <h2 className="text-sm font-medium">谁在并行干什么</h2>
          <span className="text-muted-foreground text-xs">近 30 分钟, 点一行跳到它的卡片</span>
          <span className="text-muted-foreground ml-auto flex flex-wrap gap-x-2.5 gap-y-1 text-[11px]">
            {KIND_ORDER.map((k) => (
              <span key={k} className="inline-flex items-center gap-1">
                <span className={cn("h-2.5 w-[3px] rounded-full", KIND_STYLE[k].fill)} />
                {KIND_STYLE[k].label}
              </span>
            ))}
            <span className="inline-flex items-center gap-1">
              <span className="h-2.5 w-3 rounded-sm bg-violet-500/30 ring-1 ring-violet-500/60 ring-inset" />
              运行中
            </span>
          </span>
        </div>
        <ParallelTimeline agents={agents} now={now} />
      </div>
    </section>
  );
}
