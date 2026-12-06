// The "正在做" line: the running command with a live elapsed timer; turns amber past 5 minutes.
import { Hourglass, TerminalSquare } from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { ago, fmtDur, LONG_EXEC, ms } from "./time";

export default function NowDoing({ a, now }: { a: AgentActivity; now: number }) {
  const cur = a.current;
  if (!cur) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-dashed px-3 py-2 text-xs text-muted-foreground">
        <span className="shrink-0">正在做</span>
        <span className="truncate">没有在跑的命令, 最后操作 {ago(now - ms(a.last))}</span>
      </div>
    );
  }
  const el = now - ms(cur.since);
  const long = el > LONG_EXEC;
  return (
    <div
      className={cn(
        "flex items-center gap-2.5 rounded-lg px-3 py-2 ring-1 ring-inset",
        long ? "bg-amber-500/10 ring-amber-500/40 dark:bg-amber-400/10" : "bg-violet-500/[0.07] ring-violet-500/25 dark:bg-violet-400/10",
      )}
    >
      <TerminalSquare className={cn("size-4 shrink-0", long ? "text-amber-600 dark:text-amber-400" : "text-violet-600 dark:text-violet-300")} />
      <div className="min-w-0 flex-1">
        <div className="text-[11px] leading-none text-muted-foreground">正在做 · {cur.op}</div>
        <div className="mt-1 truncate font-mono text-[13px] leading-tight" title={cur.target}>
          {cur.target}
        </div>
      </div>
      <div
        className={cn(
          "flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 font-mono text-xs tabular-nums",
          long ? "bg-amber-500/15 font-semibold text-amber-700 dark:text-amber-300" : "text-muted-foreground",
        )}
        title={long ? "已经跑了超过 5 分钟" : undefined}
      >
        {long && <Hourglass className="size-3" />}
        {fmtDur(el)}
      </div>
    </div>
  );
}
