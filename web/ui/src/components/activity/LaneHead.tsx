// A lane's title, what changed since the owner last looked, and its last error, as the detail page heads them.
import { TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { ATTN, digest, type Seen } from "./model";
import { ago, ms } from "./time";

export function LaneTitle({ a }: { a: AgentActivity }) {
  return a.agent ? (
    <>
      <span className="text-muted-foreground">{a.label}/</span>
      {a.agent}
    </>
  ) : (
    a.label
  );
}

/** "+2 检查点 · 1 失败 · 3 改动" since the owner last looked, or nothing. */
export function NewSince({ a, seen }: { a: AgentActivity; seen?: Seen }) {
  const d = digest(a, seen);
  const parts = [d.ckpts && `${d.ckpts} 检查点`, d.fails && `${d.fails} 失败`, d.writes && `${d.writes} 改动`].filter(Boolean);
  if (!parts.length) return null;
  return (
    <span
      className={cn(
        "shrink-0 rounded px-1.5 py-px text-[11px] font-medium",
        d.fails ? "bg-rose-500/10 text-rose-700 dark:text-rose-300" : "bg-sky-500/10 text-sky-700 dark:text-sky-300",
      )}
    >
      新 {parts.join(" · ")}
    </span>
  );
}

export function LastErr({ a, now }: { a: AgentActivity; now: number }) {
  const e = a.last_err;
  if (!e) return null;
  const open = a.attention.some((x) => x.kind === e.kind && x.at === e.at);
  return (
    <div className={cn("flex min-w-0 items-center gap-2 text-xs", open ? "text-destructive" : "text-muted-foreground")}>
      <TriangleAlert className="size-3.5 shrink-0" />
      <span className="shrink-0">{ATTN[e.kind].label}</span>
      <span className="min-w-0 truncate font-mono text-[11px]" title={e.text}>
        {e.text}
      </span>
      <span className="ml-auto shrink-0">{open ? ago(now - ms(e.at)) : "已解决"}</span>
    </div>
  );
}
