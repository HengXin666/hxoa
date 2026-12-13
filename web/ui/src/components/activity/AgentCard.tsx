// One agent at a glance: status in words, the issues and pull requests it works on, plan step and progress, last checkpoint, what it is doing now, files, last error.
import type { CSSProperties } from "react";
import { ChevronDown, ChevronRight, FileDiff, Flag, TriangleAlert } from "lucide-react";
import { Card } from "@hx/ui/ui/card";
import { Button } from "@hx/ui/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@hx/ui/ui/collapsible";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { StatusBadge } from "./StatusDot";
import NowDoing from "./NowDoing";
import { PlanLine } from "./PlanProgress";
import CkptLine from "./CkptLine";
import LinkChips from "./LinkChips";
import Timeline from "./Timeline";
import { agentHue } from "./ops";
import { ATTN, digest, laneHref, status, type Seen } from "./model";
import { ago, hm, ms } from "./time";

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

export default function AgentCard({
  a,
  now,
  seen,
  open,
  onOpen,
}: {
  a: AgentActivity;
  now: number;
  seen?: Seen;
  open: boolean;
  onOpen: (open: boolean) => void;
}) {
  const st = status(a);
  return (
    <Card
      id={`agent-${a.id}`}
      className={cn("relative min-w-0 gap-2.5 overflow-hidden py-3.5 pr-4 pl-5", st === "idle" && "bg-card/70")}
      style={{ "--agent": `oklch(0.66 0.15 ${agentHue(a.id)})` } as CSSProperties}
    >
      <span aria-hidden className="absolute inset-y-0 left-0 w-1 bg-[var(--agent)]" />
      <header className="flex min-w-0 items-center gap-2">
        <h3 className="min-w-0 truncate text-sm font-semibold" title={a.id}>
          <a href={laneHref(a.id)} className="hover:underline">
            <LaneTitle a={a} />
          </a>
        </h3>
        <StatusBadge status={st} />
        <NewSince a={a} seen={seen} />
        <Button variant="ghost" size="icon-xs" asChild className="ml-auto text-muted-foreground">
          <a href={laneHref(a.id)} title="打开详情" aria-label="打开详情">
            <ChevronRight />
          </a>
        </Button>
      </header>

      <LinkChips links={a.links} />
      {a.plan && a.plan.steps.length > 0 ? <PlanLine plan={a.plan} /> : <p className="text-xs text-muted-foreground">没有写计划</p>}
      {a.ckpt ? (
        <CkptLine ckpt={a.ckpt} now={now} />
      ) : (
        <p className="flex items-center gap-2 text-xs text-muted-foreground">
          <Flag className="size-3.5" />
          还没有检查点
        </p>
      )}
      <NowDoing a={a} now={now} />
      <LastErr a={a} now={now} />
      <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
        <span title={new Date(a.started).toLocaleString()}>{hm(a.started)} 开始</span>
        <span className="inline-flex items-center gap-1">
          <FileDiff className="size-3" />
          改了 <span className="tabular-nums">{a.files.length}</span> 个文件
        </span>
        <span className="tabular-nums">{a.ops} 次操作</span>
      </div>

      <Collapsible open={open} onOpenChange={onOpen} className="border-t pt-1.5">
        <CollapsibleTrigger asChild>
          <Button variant="ghost" size="xs" className="-ml-2 text-muted-foreground">
            <ChevronDown className={cn("motion-safe:transition-transform", open && "rotate-180")} />
            原始操作流
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent className="pt-1">
          <Timeline recent={a.recent} seenAt={seen?.at ?? 0} peek={6} />
        </CollapsibleContent>
      </Collapsible>
    </Card>
  );
}
