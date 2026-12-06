// One agent's lane card: who, what it is running now, its plan, last checkpoint, output and history.
import type { CSSProperties } from "react";
import { FolderGit2, PenLine, Zap } from "lucide-react";
import { Sparkline } from "@hx/ui/data";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import StatusDot, { STATE_LABEL } from "./StatusDot";
import NowDoing from "./NowDoing";
import PlanProgress from "./PlanProgress";
import CkptLine from "./CkptLine";
import FileChips from "./FileChips";
import Timeline from "./Timeline";
import { agentHue } from "./ops";
import { ago, fmtDur, ms } from "./time";

const STATE_TEXT = {
  working: "text-emerald-700 dark:text-emerald-400",
  idle: "text-amber-700 dark:text-amber-400",
  quiet: "text-muted-foreground",
} as const;

export default function AgentLane({ a, now }: { a: AgentActivity; now: number }) {
  const hue = agentHue(a.id);
  const quiet = a.state === "quiet";
  return (
    <article
      id={`agent-${a.id}`}
      className={cn(
        "relative flex min-w-0 flex-col gap-3 overflow-hidden rounded-xl border bg-card p-4 pl-5 text-card-foreground shadow-xs",
        quiet && "opacity-80",
      )}
      style={{ "--agent": `oklch(0.66 0.15 ${hue})` } as CSSProperties}
    >
      <span aria-hidden className="absolute inset-y-0 left-0 w-1 bg-[var(--agent)]" />
      <header className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <StatusDot state={a.state} />
            <h3 className="truncate text-sm font-semibold" title={a.id}>
              {a.agent ? (
                <>
                  <span className="text-muted-foreground">{a.label}/</span>
                  {a.agent}
                </>
              ) : (
                a.label
              )}
            </h3>
            <span className={cn("shrink-0 text-[11px] font-medium", STATE_TEXT[a.state])}>{STATE_LABEL[a.state]}</span>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
            <span className="inline-flex items-center gap-1 tabular-nums" title="累计操作">
              <Zap className="size-3" />
              {a.ops}
            </span>
            <span className="inline-flex items-center gap-1 tabular-nums" title="写入次数">
              <PenLine className="size-3" />
              {a.writes}
            </span>
            <span title={`第一次操作 ${new Date(a.started).toLocaleString()}`}>已活跃 {fmtDur(ms(a.last) - ms(a.started))}</span>
            <span>最后 {ago(now - ms(a.last))}</span>
          </div>
        </div>
        <div className="w-24 shrink-0 sm:w-28" title={`近 30 分钟 ${a.spark.reduce((t, v) => t + v, 0)} 次操作`}>
          <Sparkline values={a.spark} height={30} color="var(--agent)" />
        </div>
      </header>

      <NowDoing a={a} now={now} />
      {a.ckpt && <CkptLine ckpt={a.ckpt} now={now} />}
      {a.plan && a.plan.steps.length > 0 && <PlanProgress plan={a.plan} />}
      <FileChips files={a.files} />
      {a.repos.length > 0 && (
        <div className="flex flex-wrap items-center gap-1 text-[11px]">
          <FolderGit2 className="mr-1 size-3.5 text-muted-foreground" />
          {a.repos.map((r) => (
            <span key={r} className="rounded-full border px-2 py-px font-mono text-muted-foreground">
              {r}
            </span>
          ))}
        </div>
      )}
      <div className="border-t pt-2.5">
        <Timeline recent={a.recent} />
      </div>
    </article>
  );
}
