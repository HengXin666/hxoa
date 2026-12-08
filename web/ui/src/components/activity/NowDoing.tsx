// The "现在" line: the running command and how long it has run, or the last op; amber once a command runs long.
import { Hourglass, TerminalSquare, Clock } from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { opKind, KIND_STYLE } from "./ops";
import { ago, LONG_EXEC, ms, span } from "./time";
import Flash from "./Flash";

export default function NowDoing({ a, now }: { a: AgentActivity; now: number }) {
  const cur = a.current;
  if (cur) {
    const long = now - ms(cur.since) > LONG_EXEC;
    const Icon = long ? Hourglass : TerminalSquare;
    return (
      <div className="flex min-w-0 items-center gap-2 text-xs">
        <Icon className={cn("size-3.5 shrink-0", long ? "text-amber-600 dark:text-amber-400" : "text-violet-600 dark:text-violet-300")} />
        <Flash value={cur.target} className="min-w-0 truncate font-mono text-[12px]">
          <span title={cur.target}>{cur.target}</span>
        </Flash>
        <span className={cn("ml-auto shrink-0 tabular-nums", long ? "font-medium text-amber-700 dark:text-amber-300" : "text-muted-foreground")}>
          已跑 {span(now - ms(cur.since))}
        </span>
      </div>
    );
  }
  const r = a.recent[0];
  return (
    <div className="flex min-w-0 items-center gap-2 text-xs text-muted-foreground">
      <Clock className="size-3.5 shrink-0" />
      {r ? (
        <span className="min-w-0 truncate" title={r.target}>
          上一步 {KIND_STYLE[opKind(r.op, r.act)].label} <span className="font-mono text-[11px] text-foreground/80">{r.target || r.op}</span>
        </span>
      ) : (
        <span>还没有操作</span>
      )}
      <span className="ml-auto shrink-0">{ago(now - ms(a.last))}</span>
    </div>
  );
}
