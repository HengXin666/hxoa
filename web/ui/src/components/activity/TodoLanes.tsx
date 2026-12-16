// Compact todo lanes side by side: progress, the current item with its time, what comes next; a lane opens its page.
import { Check, Circle, MessageSquareWarning, Signal, TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";
import type { ActStep, AgentActivity } from "@/lib/api";
import StatusDot from "./StatusDot";
import { byState, LinkChip, mainRepo } from "./LinkChips";
import { laneHref, saveScroll, status } from "./model";
import { agentName } from "./ops";
import { elapsed, nest, PHASE, silence } from "./phases";
import { stepDur, stepFails, stepTitle } from "./steps";

const NEXT_SHOWN = 2;

const live = (s: ActStep) => s.state !== "dropped" && s.src !== "loose";

function Current({ s, now, quiet }: { s: ActStep; now: number; quiet: boolean }) {
  const ph = s.phase ? PHASE[s.phase] : undefined;
  const blocked = s.state === "blocked";
  return (
    <div className={cn("rounded-md px-2 py-1.5 ring-1 ring-inset", blocked ? PHASE.blocked.soft : ph ? ph.soft : "bg-sky-500/12 ring-sky-500/30")}>
      <span className="flex min-w-0 items-center gap-1.5">
        <span
          className={cn(
            "size-2 shrink-0 rounded-full",
            blocked ? PHASE.blocked.fill : ph ? ph.fill : "bg-sky-500",
            !quiet && !blocked && "motion-safe:animate-pulse",
          )}
        />
        <span className="min-w-0 flex-1 truncate text-xs font-semibold">{stepTitle(s)}</span>
        <span className={cn("shrink-0 text-xs font-semibold tabular-nums", quiet && "text-muted-foreground")}>{elapsed(stepDur(s, now))}</span>
      </span>
      <span className="mt-0.5 block truncate pl-3.5 text-[11px] text-muted-foreground">{blocked ? s.note || "卡住了" : s.summary || s.note || "刚开始"}</span>
    </div>
  );
}

function Lane({ a, child, now }: { a: AgentActivity; child: boolean; now: number }) {
  const steps = (a.steps ?? []).filter(live);
  const done = steps.filter((s) => s.state === "done");
  const cur = steps.find((s) => s.state === "current") ?? steps.find((s) => s.state === "blocked");
  const next = steps.filter((s) => s.state === "pending").slice(0, NEXT_SHOWN);
  const last = !cur && done[done.length - 1];
  const quiet = silence(a, now);
  const st = status(a);
  const fails = steps.reduce((t, s) => t + stepFails(s), 0);
  const drift = (a.steps ?? []).some((s) => s.drift?.length);
  const link = byState(a.links)[0];
  return (
    <div
      className={cn(
        "relative flex min-w-0 flex-col gap-1.5 rounded-lg border bg-card p-2 transition-colors hover:border-foreground/30 hover:bg-muted/40",
        st === "idle" && "opacity-70",
      )}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        <StatusDot status={st} />
        {/* the link's overlay makes the whole lane open its page; the issue chip sits above it */}
        <a
          href={laneHref(a.id)}
          onClick={saveScroll}
          title={`${agentName(a)} · 打开计划和详情`}
          className="min-w-0 truncate text-xs font-medium after:absolute after:inset-0 after:rounded-lg"
        >
          {child ? `↳ ${a.agent}` : agentName(a)}
        </a>
        {a.spec && <span className="shrink-0 rounded bg-muted px-1 font-mono text-[10px] text-muted-foreground">v{a.spec.v}</span>}
        <span className="ml-auto shrink-0 font-mono text-[11px] tabular-nums">
          {done.length}
          <span className="text-muted-foreground">/{steps.length}</span>
        </span>
      </span>
      {steps.length > 0 && (
        <span className="flex gap-[2px]" aria-hidden>
          {steps.map((s, i) => (
            <span
              key={i}
              className={cn(
                "h-1 flex-1 rounded-full",
                s.state === "done" && "bg-emerald-500/80",
                s.state === "current" && (s.phase ? PHASE[s.phase].fill : "bg-sky-500"),
                s.state === "blocked" && PHASE.blocked.fill,
                s.state === "pending" && "bg-muted-foreground/15",
              )}
            />
          ))}
        </span>
      )}
      <span className="flex min-w-0 items-center gap-1 text-[11px] text-muted-foreground">
        {link ? (
          <span className="relative z-10 min-w-0">
            <LinkChip l={link} repo={mainRepo(a.links)} compact />
          </span>
        ) : (
          <span className="truncate">{a.ws}</span>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-1">
          {a.spec?.pending && <MessageSquareWarning className="size-3.5 text-amber-600 dark:text-amber-400" aria-label="有用户输入还没修订计划" />}
          {drift && <TriangleAlert className="size-3.5 text-amber-600 dark:text-amber-400" aria-label="偏离计划" />}
          {fails > 0 && <span className="text-destructive tabular-nums">✗{fails}</span>}
        </span>
      </span>
      {cur ? (
        <Current s={cur} now={now} quiet={quiet > 0} />
      ) : last ? (
        <span className="flex min-w-0 items-center gap-1.5 px-2 text-xs">
          <Check className="size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
          <span className="truncate text-foreground/80">{stepTitle(last)}</span>
        </span>
      ) : (
        <span className="px-2 text-xs text-muted-foreground">还没有步骤信号</span>
      )}
      {next.length > 0 && (
        <span className="grid gap-0.5 px-2">
          {next.map((s, i) => (
            <span key={i} className="flex min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
              <Circle className="size-2.5 shrink-0 opacity-50" />
              <span className="truncate">{stepTitle(s)}</span>
            </span>
          ))}
        </span>
      )}
      {quiet > 0 && (
        <span className="inline-flex items-center gap-1 px-0.5 text-[11px] text-amber-700 dark:text-amber-300">
          <Signal className="size-3" />
          无信号 {elapsed(quiet)}
        </span>
      )}
    </div>
  );
}

export default function TodoLanes({ agents, now }: { agents: AgentActivity[]; now: number }) {
  return (
    <div className="grid grid-cols-[repeat(auto-fill,minmax(12.5rem,1fr))] items-start gap-2">
      {nest(agents).map(({ a, child }) => (
        <Lane key={a.id} a={a} child={child} now={now} />
      ))}
    </div>
  );
}
