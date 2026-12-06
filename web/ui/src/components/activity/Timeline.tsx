// Recent operations, newest first, on a colored rail; exec rows carry duration and result.
import * as React from "react";
import { ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { KIND_ORDER, KIND_STYLE, opKind } from "./ops";
import { clock, fmtMs } from "./time";

type Item = AgentActivity["recent"][number];

const PEEK = 3;

export default function Timeline({ recent }: { recent: Item[] }) {
  const [open, setOpen] = React.useState(false);
  if (!recent.length) return null;
  const shown = open ? recent : recent.slice(0, PEEK);
  const counts = new Map<string, number>();
  for (const r of recent) {
    const k = opKind(r.op, r.act);
    counts.set(k, (counts.get(k) ?? 0) + 1);
  }
  return (
    <div className="space-y-1.5">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-expanded={open}
        className="flex w-full items-center gap-2 text-xs text-muted-foreground hover:text-foreground"
      >
        <ChevronDown className={cn("size-3.5 shrink-0 transition-transform", open && "rotate-180")} />
        <span className="shrink-0">最近操作</span>
        <span className="ml-auto flex flex-wrap justify-end gap-x-2 gap-y-0.5">
          {KIND_ORDER.filter((k) => counts.has(k)).map((k) => (
            <span key={k} className="inline-flex items-center gap-1">
              <span className={cn("size-1.5 rounded-full", KIND_STYLE[k].fill)} />
              <span className="tabular-nums">
                {KIND_STYLE[k].label} {counts.get(k)}
              </span>
            </span>
          ))}
        </span>
      </button>
      <ol className="relative ml-[7px] border-l border-border pl-3">
        {shown.map((r, i) => {
          const k = opKind(r.op, r.act);
          const st = KIND_STYLE[k];
          return (
            <li key={`${r.at}-${i}`} className="relative py-1">
              <span className={cn("absolute -left-[16.5px] top-[9px] size-2 rounded-full ring-2 ring-card", r.ok === false ? "bg-destructive" : st.fill)} />
              <div className="flex min-w-0 items-center gap-2 text-xs">
                <span className="shrink-0 font-mono text-[10px] tabular-nums text-muted-foreground">{clock(r.at)}</span>
                <span className={cn("shrink-0 rounded px-1 py-px text-[10px] font-medium ring-1 ring-inset", st.soft, st.text)}>
                  {r.act && r.act !== r.op ? `${r.op} ${r.act}` : r.op}
                </span>
                <span className={cn("min-w-0 flex-1 truncate", k === "ckpt" ? "" : "font-mono text-[11px]")} title={r.target}>
                  {r.target}
                </span>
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
      {!open && recent.length > PEEK && (
        <button type="button" onClick={() => setOpen(true)} className="ml-5 text-[11px] text-muted-foreground hover:text-foreground">
          还有 {recent.length - PEEK} 条
        </button>
      )}
    </div>
  );
}
