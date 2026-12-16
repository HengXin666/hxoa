// One swimlane per agent: the phase it is in and for how long up front, then its phases on a shared time axis.
import { RotateCcw, Signal } from "lucide-react";
import { cn } from "@/lib/utils";
import type { ActPhase, AgentActivity } from "@/lib/api";
import StatusDot from "./StatusDot";
import { byState, LinkChip, mainRepo } from "./LinkChips";
import { laneHref, status } from "./model";
import { agentName } from "./ops";
import { current, elapsed, nest, PHASE, phaseEnd, QUIET, silence } from "./phases";
import { ms } from "./time";

const MIN_SPAN = 30 * 60_000;
const MAX_SPAN = 3 * 60 * 60_000;
const STEPS = [5, 10, 15, 30, 60].map((m) => m * 60_000);

/** The axis covers every shown phase, at least 30 minutes and at most 3 hours back. */
function window(agents: AgentActivity[], now: number) {
  const first = Math.min(now - MIN_SPAN, ...agents.flatMap((a) => (a.phases ?? []).map((p) => ms(p.start))));
  const span = Math.min(MAX_SPAN, Math.max(MIN_SPAN, now - first));
  const step = STEPS.find((s) => span / s <= 6) ?? STEPS[STEPS.length - 1];
  return { t0: now - span, span, step };
}

function tip(p: ActPhase, d: number) {
  const parts = [`${PHASE[p.phase].label} · ${elapsed(d)}`, `${p.n} 个信号`];
  if (p.fail) parts.push(`${p.fail} 次失败`);
  if (p.hint) parts.push("检查点标注");
  return parts.join(" · ") + (p.detail ? `\n${p.detail}` : "");
}

function Head({ a, child }: { a: AgentActivity; child: boolean }) {
  return (
    <span className={cn("flex min-w-0 flex-col gap-1", child && "border-l-2 border-border/80 pl-2.5")}>
      <a href={laneHref(a.id)} className="flex min-w-0 items-center gap-1.5 text-xs hover:underline" title={`${agentName(a)} · 打开详情`}>
        <StatusDot status={status(a)} />
        <span className="truncate font-medium">{child ? a.agent : agentName(a)}</span>
        {!child && <span className="truncate text-[11px] text-muted-foreground">{a.ws}</span>}
      </a>
      {a.links.length > 0 && (
        <span className="flex min-w-0 flex-wrap gap-1 pl-3.5">
          {byState(a.links)
            .slice(0, 2)
            .map((l, i) => (
              <LinkChip key={`${l.repo}#${l.num}`} l={l} repo={mainRepo(a.links)} compact={i > 0} />
            ))}
        </span>
      )}
    </span>
  );
}

/** The current phase, how long it has lasted, what it is on, review loops and silence. */
function Now({ a, kids, now }: { a: AgentActivity; kids: AgentActivity[]; now: number }) {
  const p = current(a);
  const quiet = silence(a, now);
  const busyKid = kids.find((k) => k.state === "working" && current(k));
  if (!p) return <span className="text-xs text-muted-foreground">还没有阶段信号</span>;
  const s = PHASE[p.phase];
  const Icon = s.icon;
  return (
    <span className="flex min-w-0 flex-col gap-1">
      <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <span className={cn("inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-xs font-medium ring-1 ring-inset", s.soft, s.text)}>
          <Icon className="size-3.5" />
          {s.label}
        </span>
        <span className={cn("text-lg leading-none font-semibold tabular-nums", quiet && "text-muted-foreground")} title={quiet ? "这个阶段到最后一个信号为止持续的时间" : "这个阶段已持续"}>
          {elapsed(phaseEnd(a, p, now) - ms(p.start))}
        </span>
        {(a.reviews > 0 || a.reworks > 0) && (
          <span
            className={cn("inline-flex items-center gap-0.5 text-[11px] tabular-nums", a.reworks > 0 ? "text-orange-600 dark:text-orange-400" : "text-muted-foreground")}
            title={`审查 ${a.reviews} 次, 被打回 ${a.reworks} 次`}
          >
            <RotateCcw className="size-3" />
            审查 {a.reviews} · 打回 {a.reworks}
          </span>
        )}
        {quiet > 0 && (
          <span
            className={cn(
              "inline-flex items-center gap-1 rounded-full px-1.5 text-[11px] ring-1 ring-inset",
              quiet >= QUIET ? "text-muted-foreground ring-border" : "bg-amber-500/12 text-amber-700 ring-amber-500/40 dark:text-amber-300",
            )}
            title="没有在跑的命令, 也没有新操作"
          >
            <Signal className="size-3" />
            无信号 {elapsed(quiet)}
          </span>
        )}
      </span>
      <span className="truncate font-mono text-[11px] text-muted-foreground" title={p.detail}>
        {busyKid ? `子 Agent ${busyKid.agent}: ${PHASE[current(busyKid)!.phase].label}` : p.detail || "\u00a0"}
      </span>
    </span>
  );
}

function Track({ a, now, t0, span, step }: { a: AgentActivity; now: number; t0: number; span: number; step: number }) {
  const pct = (t: number) => Math.min(100, Math.max(0, ((t - t0) / span) * 100));
  const cur = current(a);
  const ticks: number[] = [];
  for (let t = now - step; t > t0; t -= step) ticks.push(t);
  return (
    <a
      href={laneHref(a.id)}
      className={cn(
        "relative block h-8 overflow-hidden rounded-md bg-muted/60 ring-1 ring-inset ring-border/60",
        cur?.phase === "blocked" && "ring-rose-500/50",
        a.state === "quiet" && "opacity-60",
      )}
      title={`${agentName(a)} · 打开详情`}
    >
      {ticks.map((t) => (
        <span key={t} className="absolute inset-y-0 w-px bg-border/70" style={{ left: `${pct(t)}%` }} />
      ))}
      {(a.phases ?? []).map((p, i) => {
        const s = ms(p.start);
        const e = phaseEnd(a, p, now);
        if (e < t0) return null;
        const live = p === cur && e === now;
        const rework = p.phase === "rework";
        return (
          <span
            key={i}
            className={cn(
              "absolute inset-y-1.5 rounded-[3px]",
              PHASE[p.phase].fill,
              live ? "opacity-100" : "opacity-80",
              rework &&
                "bg-[length:7px_7px] bg-[linear-gradient(135deg,rgb(255_255_255/0.35)_25%,transparent_25%,transparent_50%,rgb(255_255_255/0.35)_50%,rgb(255_255_255/0.35)_75%,transparent_75%)]",
              live && "motion-safe:animate-pulse",
            )}
            style={{ left: `${pct(s)}%`, width: `max(3px, ${pct(e) - pct(s)}%)` }}
            title={tip(p, e - s)}
          >
            {!!p.fail && <span className="absolute inset-x-0 bottom-0 h-[3px] rounded-b-[3px] bg-destructive" />}
          </span>
        );
      })}
      <span className="absolute inset-y-0 right-0 w-px bg-foreground/50" />
    </a>
  );
}

export default function PhaseLanes({ agents, now }: { agents: AgentActivity[]; now: number }) {
  const w = window(agents, now);
  const pct = (t: number) => ((t - w.t0) / w.span) * 100;
  const labels: number[] = [];
  for (let t = now - w.step; t > w.t0 + w.step / 3; t -= w.step) labels.push(t);
  const cols = "grid grid-cols-1 gap-x-3 gap-y-1.5 md:grid-cols-[minmax(0,12rem)_minmax(0,15rem)_1fr]";
  return (
    <div className="min-w-0">
      <div className={cn(cols, "items-end")}>
        <span className="hidden md:block" />
        <span className="hidden text-[11px] text-muted-foreground md:block">当前阶段 · 已持续</span>
        <div className="relative mb-1 h-4 text-[10px] tabular-nums text-muted-foreground">
          {labels.map((t) => (
            <span key={t} className="absolute -translate-x-1/2" style={{ left: `${pct(t)}%` }}>
              -{elapsed(now - t)}
            </span>
          ))}
          <span className="absolute right-0">现在</span>
        </div>
      </div>
      <div className="divide-y divide-border/50">
        {nest(agents).map(({ a, child, kids }) => (
          <div key={a.id} className={cn(cols, "items-center py-2", current(a)?.phase === "blocked" && "bg-rose-500/[0.04]")}>
            <Head a={a} child={child} />
            <Now a={a} kids={kids} now={now} />
            <Track a={a} now={now} {...w} />
          </div>
        ))}
      </div>
    </div>
  );
}
