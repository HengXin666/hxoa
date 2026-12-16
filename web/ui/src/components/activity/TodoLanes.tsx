// One todo column per agent, side by side: done steps with their time, the current step lit with its elapsed time and summary, then what is pending.
import { Check, Circle, Signal } from "lucide-react";
import { cn } from "@/lib/utils";
import type { ActStep, AgentActivity } from "@/lib/api";
import StatusDot from "./StatusDot";
import { byState, LinkChip, mainRepo } from "./LinkChips";
import { laneHref, status } from "./model";
import { agentName } from "./ops";
import { elapsed, nest, PHASE, silence } from "./phases";
import { stepDur, stepFails, stepTitle } from "./steps";

const DONE_SHOWN = 3;
const PENDING_SHOWN = 3;

export type StepSel = { lane: string; step: number };

function Row({ s, now, quiet, sel, onClick }: { s: ActStep; now: number; quiet: boolean; sel: boolean; onClick: () => void }) {
  const fails = stepFails(s);
  if (s.state === "current") {
    const ph = s.phase ? PHASE[s.phase] : undefined;
    return (
      <li>
        <button
          onClick={onClick}
          className={cn(
            "w-full rounded-md px-2 py-1.5 text-left ring-1 ring-inset transition-colors",
            ph ? ph.soft : "bg-sky-500/12 ring-sky-500/30",
            sel && "ring-2 ring-foreground/40",
          )}
        >
          <span className="flex min-w-0 items-center gap-2">
            <span className={cn("size-2.5 shrink-0 rounded-full", ph ? ph.fill : "bg-sky-500", !quiet && "motion-safe:animate-pulse")} />
            <span className="min-w-0 flex-1 truncate text-[13px] font-semibold" title={stepTitle(s)}>
              {stepTitle(s)}
            </span>
            <span className={cn("shrink-0 text-base leading-none font-semibold tabular-nums", quiet && "text-muted-foreground")}>
              {elapsed(stepDur(s, now))}
            </span>
          </span>
          <span className="mt-1 flex min-w-0 items-center gap-1.5 pl-[18px] text-[11px]">
            {ph && <span className={cn("shrink-0 font-medium", ph.text)}>{ph.label}</span>}
            {fails > 0 && <span className="shrink-0 text-destructive tabular-nums">{fails} 次失败</span>}
          </span>
          <span className="mt-0.5 line-clamp-2 pl-[18px] text-[11px] leading-snug break-all text-muted-foreground" title={s.summary || s.note}>
            {s.summary || s.note || "刚开始"}
          </span>
        </button>
      </li>
    );
  }
  const done = s.state === "done";
  return (
    <li>
      <button
        onClick={onClick}
        title={[stepTitle(s), s.summary, s.note].filter(Boolean).join("\n")}
        className={cn(
          "flex w-full min-w-0 items-center gap-2 rounded-md px-2 py-[3px] text-left text-xs hover:bg-muted/70",
          sel && "bg-muted ring-1 ring-inset ring-border",
        )}
      >
        {done ? (
          <Check className="size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
        ) : (
          <Circle className="size-3 shrink-0 text-muted-foreground/50" />
        )}
        <span className={cn("min-w-0 flex-1 truncate", done ? "text-foreground/80" : "text-muted-foreground")}>{stepTitle(s)}</span>
        {fails > 0 && <span className="size-1.5 shrink-0 rounded-full bg-destructive" title={`${fails} 次检查失败`} />}
        {done && <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">{elapsed(stepDur(s, now))}</span>}
      </button>
    </li>
  );
}

function Lane({ a, child, now, sel, onSelect }: { a: AgentActivity; child: boolean; now: number; sel?: number; onSelect: (i: number) => void }) {
  const steps = a.steps ?? [];
  const cur = steps.findIndex((s) => s.state === "current");
  const done = steps.filter((s) => s.state === "done").length;
  const firstPending = steps.findIndex((s) => s.state === "pending");
  const lastDone = cur >= 0 ? cur : firstPending >= 0 ? firstPending : steps.length;
  const from = Math.max(0, lastDone - DONE_SHOWN);
  const hiddenDone = steps.slice(0, from);
  const pendingEnd = (firstPending >= 0 ? firstPending : steps.length) + PENDING_SHOWN;
  const shown = steps.slice(from, pendingEnd);
  const more = steps.length - pendingEnd;
  const quiet = silence(a, now);
  const st = status(a);
  return (
    <div className={cn("flex min-w-0 flex-col gap-2 rounded-lg border bg-card p-2.5", st === "idle" && "opacity-70")}>
      <div className="flex min-w-0 items-center gap-1.5 px-0.5">
        <a href={laneHref(a.id)} className="flex min-w-0 items-center gap-1.5 text-xs hover:underline" title={`${agentName(a)} · 打开详情`}>
          <StatusDot status={st} />
          <span className="truncate font-medium">{child ? `↳ ${a.agent}` : agentName(a)}</span>
        </a>
        <span className="truncate text-[11px] text-muted-foreground">{a.ws}</span>
        <span className="ml-auto shrink-0 font-mono text-[11px] tabular-nums">
          {done}
          <span className="text-muted-foreground">/{steps.length}</span>
        </span>
      </div>
      {steps.length > 0 && (
        <div className="flex gap-[2px] px-0.5" aria-hidden>
          {steps.map((s, i) => (
            <span
              key={i}
              className={cn(
                "h-1 flex-1 rounded-full",
                s.state === "done" && "bg-emerald-500/80",
                s.state === "current" && (s.phase ? PHASE[s.phase].fill : "bg-sky-500"),
                s.state === "pending" && "bg-muted-foreground/15",
              )}
            />
          ))}
        </div>
      )}
      {a.links.length > 0 && (
        <span className="flex min-w-0 flex-wrap gap-1 px-0.5">
          {byState(a.links)
            .slice(0, 2)
            .map((l, i) => (
              <LinkChip key={`${l.repo}#${l.num}`} l={l} repo={mainRepo(a.links)} compact={i > 0} />
            ))}
        </span>
      )}
      {steps.length === 0 ? (
        <p className="px-0.5 text-xs text-muted-foreground">还没有步骤信号</p>
      ) : (
        <ol className="space-y-0.5">
          {hiddenDone.length > 0 && (
            <li>
              <button
                onClick={() => onSelect(from - 1)}
                className="w-full rounded-md px-2 py-[3px] text-left text-[11px] text-muted-foreground hover:bg-muted/70"
              >
                <Check className="mr-1.5 inline size-3 text-emerald-600/70 dark:text-emerald-400/70" />
                前面 {hiddenDone.length} 步 · {elapsed(hiddenDone.reduce((t, s) => t + stepDur(s, now), 0))}
              </button>
            </li>
          )}
          {shown.map((s, j) => (
            <Row key={from + j} s={s} now={now} quiet={quiet > 0} sel={sel === from + j} onClick={() => onSelect(from + j)} />
          ))}
          {more > 0 && <li className="px-2 text-[11px] text-muted-foreground">还有 {more} 项待做</li>}
        </ol>
      )}
      {quiet > 0 && (
        <span className="inline-flex items-center gap-1 px-0.5 text-[11px] text-amber-700 dark:text-amber-300" title="没有在跑的命令, 也没有新操作">
          <Signal className="size-3" />
          无信号 {elapsed(quiet)}
        </span>
      )}
    </div>
  );
}

export default function TodoLanes({ agents, now, sel, onSelect }: { agents: AgentActivity[]; now: number; sel?: StepSel; onSelect: (s: StepSel) => void }) {
  return (
    <div className="grid grid-cols-[repeat(auto-fill,minmax(15.5rem,1fr))] items-start gap-2.5">
      {nest(agents).map(({ a, child }) => (
        <Lane key={a.id} a={a} child={child} now={now} sel={sel?.lane === a.id ? sel.step : undefined} onSelect={(step) => onSelect({ lane: a.id, step })} />
      ))}
    </div>
  );
}
