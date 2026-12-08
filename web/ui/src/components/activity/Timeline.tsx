// Raw op stream, newest first, on a colored rail; exec rows carry duration and result, ops after the last look are marked 新.
import * as React from "react";
import { Button } from "@hx/ui/ui/button";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { KIND_ORDER, KIND_STYLE, opKind } from "./ops";
import { clock, fmtMs, ms } from "./time";

type Item = AgentActivity["recent"][number];

export default function Timeline({ recent, seenAt = Infinity, peek = 8 }: { recent: Item[]; seenAt?: number; peek?: number }) {
  const [all, setAll] = React.useState(false);
  if (!recent.length) return <p className="text-xs text-muted-foreground">还没有操作</p>;
  const shown = all ? recent : recent.slice(0, peek);
  const counts = new Map<string, number>();
  for (const r of recent) {
    const k = opKind(r.op, r.act);
    counts.set(k, (counts.get(k) ?? 0) + 1);
  }
  return (
    <div className="space-y-1.5">
      <div className="flex flex-wrap justify-end gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground">
        {KIND_ORDER.filter((k) => counts.has(k)).map((k) => (
          <span key={k} className="inline-flex items-center gap-1">
            <span className={cn("size-1.5 rounded-full", KIND_STYLE[k].fill)} />
            <span className="tabular-nums">
              {KIND_STYLE[k].label} {counts.get(k)}
            </span>
          </span>
        ))}
      </div>
      <ol className="relative ml-[7px] border-l border-border pl-3">
        {shown.map((r) => {
          const k = opKind(r.op, r.act);
          const st = KIND_STYLE[k];
          const fresh = ms(r.at) > seenAt;
          return (
            <li key={r.id} className="relative py-1">
              <span className={cn("absolute -left-[16.5px] top-[9px] size-2 rounded-full ring-2 ring-card", r.ok === false ? "bg-destructive" : st.fill)} />
              <div className="flex min-w-0 items-center gap-2 text-xs">
                <span className="shrink-0 font-mono text-[10px] tabular-nums text-muted-foreground">{clock(r.at)}</span>
                <span className={cn("shrink-0 rounded px-1 py-px text-[10px] font-medium ring-1 ring-inset", st.soft, st.text)}>
                  {r.act && r.act !== r.op ? `${r.op} ${r.act}` : r.op}
                </span>
                <span className={cn("min-w-0 flex-1 truncate", k === "ckpt" ? "" : "font-mono text-[11px]")} title={r.target}>
                  {r.target}
                </span>
                {fresh && <span className="shrink-0 rounded bg-sky-500/12 px-1 text-[10px] font-medium text-sky-700 dark:text-sky-300">新</span>}
                {r.dur != null && (
                  <span className={cn("shrink-0 font-mono text-[10px] tabular-nums", r.ok === false ? "text-destructive" : "text-muted-foreground")}>
                    {r.ok === false ? "失败 " : ""}
                    {fmtMs(r.dur)}
                  </span>
                )}
              </div>
            </li>
          );
        })}
      </ol>
      {recent.length > peek && (
        <Button variant="ghost" size="xs" onClick={() => setAll((o) => !o)} className="ml-3 text-muted-foreground">
          {all ? "收起" : `还有 ${recent.length - peek} 条`}
        </Button>
      )}
    </div>
  );
}
