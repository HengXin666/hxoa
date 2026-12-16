// One lane's steps as a stepper: where it is now and how long each step took; the picked step opens with its summary and what it consumed.
import * as React from "react";
import { Check, ChevronDown, X } from "lucide-react";
import { Button } from "@hx/ui/ui/button";
import { cn } from "@/lib/utils";
import type { ActStep, AgentActivity } from "@/lib/api";
import { laneHref } from "./model";
import { agentName } from "./ops";
import { elapsed, PHASE } from "./phases";
import { statKinds, stepDur, stepFails, stepTitle } from "./steps";
import { hm } from "./time";

const SRC: Record<ActStep["src"], string> = { ckpt: "检查点", plan: "计划项", phase: "推断阶段", loose: "计划外" };

function Node({ s, i, last, now, sel, onClick }: { s: ActStep; i: number; last: boolean; now: number; sel: boolean; onClick: () => void }) {
  const ph = s.phase ? PHASE[s.phase] : undefined;
  const fails = stepFails(s);
  return (
    <li className="relative flex w-28 shrink-0 flex-col items-center">
      <span
        aria-hidden
        className={cn(
          "absolute top-3 left-0 h-0.5 w-full",
          s.state === "pending" ? "bg-border" : "bg-emerald-500/50",
          i === 0 && "left-1/2 w-1/2",
          last && "w-1/2",
          i === 0 && last && "hidden",
        )}
      />
      <button
        onClick={onClick}
        title={[stepTitle(s), s.summary].filter(Boolean).join("\n")}
        className="relative flex w-full flex-col items-center gap-1 rounded-md px-1 pb-1 hover:bg-muted/60"
      >
        <span
          className={cn(
            "relative z-10 flex size-6 items-center justify-center rounded-full text-[11px] font-semibold ring-2 ring-background",
            s.state === "done" && "bg-emerald-500 text-white",
            s.state === "current" && cn(ph?.fill ?? "bg-sky-500", "text-white"),
            s.state === "pending" && "border-2 border-dashed border-muted-foreground/40 bg-background text-muted-foreground",
            sel && "outline-2 outline-offset-2 outline-foreground/60",
          )}
        >
          {s.state === "done" ? <Check className="size-3.5" /> : i + 1}
          {fails > 0 && <span className="absolute -top-0.5 -right-0.5 size-2 rounded-full bg-destructive ring-2 ring-background" />}
        </span>
        <span
          className={cn(
            "line-clamp-2 text-center text-[11px] leading-tight",
            s.state === "current" ? "font-semibold" : s.state === "pending" ? "text-muted-foreground" : "",
          )}
        >
          {stepTitle(s)}
        </span>
        <span className="text-[10px] text-muted-foreground tabular-nums">{s.state === "pending" ? "待做" : elapsed(stepDur(s, now))}</span>
      </button>
    </li>
  );
}

function Stat({ k, open, onToggle }: { k: ReturnType<typeof statKinds>[number]; open: boolean; onToggle: () => void }) {
  const Icon = k.icon;
  return (
    <div className={cn("min-w-0 rounded-md border bg-background/60", open && "col-span-full")}>
      <button onClick={onToggle} disabled={!k.items.length} className="flex w-full items-center gap-2 px-2.5 py-1.5 text-left enabled:hover:bg-muted/60">
        {Icon && <Icon className="size-3.5 shrink-0 text-muted-foreground" />}
        <span className="text-xs text-muted-foreground">{k.label}</span>
        <span className="ml-auto text-sm font-semibold tabular-nums">{k.n}</span>
        {k.fail > 0 && <span className="text-xs text-destructive tabular-nums">{k.fail} 失败</span>}
        {k.items.length > 0 && <ChevronDown className={cn("size-3.5 text-muted-foreground motion-safe:transition-transform", open && "rotate-180")} />}
      </button>
      {open && (
        <ul className="space-y-0.5 border-t px-2.5 py-1.5">
          {k.items.map((x) => (
            <li key={x.v} className="flex min-w-0 items-baseline gap-2 font-mono text-[11px]">
              <span className="min-w-0 flex-1 truncate" title={x.v}>
                {x.v}
              </span>
              {!!x.fail && <span className="shrink-0 text-destructive">✗{x.fail}</span>}
              <span className="shrink-0 text-muted-foreground tabular-nums">×{x.n}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function Detail({ s, now }: { s: ActStep; now: number }) {
  const [open, setOpen] = React.useState<string | null>(null);
  const kinds = statKinds(s);
  const ph = s.phase ? PHASE[s.phase] : undefined;
  return (
    <div className="grid gap-2.5 rounded-lg border bg-muted/30 p-3">
      <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
        <h3 className="text-sm font-semibold">{stepTitle(s)}</h3>
        {ph && <span className={cn("rounded px-1.5 py-px text-[11px] font-medium ring-1 ring-inset", ph.soft, ph.text)}>{ph.label}</span>}
        <span className="text-[11px] text-muted-foreground">{SRC[s.src]}</span>
        {s.start && (
          <span className="ml-auto text-xs text-muted-foreground tabular-nums">
            {hm(s.start)}–{s.state === "current" || !s.end ? "现在" : hm(s.end)} ·{" "}
            <span className="font-semibold text-foreground">{elapsed(stepDur(s, now))}</span>
          </span>
        )}
      </div>
      {s.state === "pending" ? (
        <p className="text-xs text-muted-foreground">还没开始</p>
      ) : (
        <>
          <p className="text-[13px] leading-snug">{s.summary || <span className="text-muted-foreground">这一步没有记到读写或命令</span>}</p>
          {s.note && (
            <p className="truncate border-l-2 pl-2 text-xs text-muted-foreground" title={s.note}>
              {s.note}
            </p>
          )}
          {kinds.length > 0 && (
            <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-3 xl:grid-cols-4">
              {kinds.map((k) => (
                <Stat key={k.key} k={k} open={open === k.key} onToggle={() => setOpen(open === k.key ? null : k.key)} />
              ))}
            </div>
          )}
        </>
      )}
    </div>
  );
}

export default function StepFlow({
  a,
  now,
  step,
  onStep,
  onClose,
}: {
  a: AgentActivity;
  now: number;
  step: number;
  onStep: (i: number) => void;
  onClose?: () => void;
}) {
  const steps = a.steps ?? [];
  const s = steps[Math.min(step, steps.length - 1)];
  const strip = React.useRef<HTMLOListElement>(null);
  React.useEffect(() => {
    const el = strip.current;
    const c = el?.children[step] as HTMLElement | undefined;
    if (el && c) el.scrollLeft = c.offsetLeft - (el.clientWidth - c.clientWidth) / 2;
  }, [step]);
  return (
    <div className="grid min-w-0 gap-3">
      <div className="flex items-center gap-2">
        <a href={laneHref(a.id)} className="text-sm font-semibold hover:underline">
          {agentName(a)}
        </a>
        <span className="text-xs text-muted-foreground">
          {steps.filter((x) => x.state === "done").length}/{steps.length} 步 · 共 {elapsed(steps.reduce((t, x) => t + stepDur(x, now), 0))}
        </span>
        {onClose && (
          <Button variant="ghost" size="icon" className="ml-auto size-7" onClick={onClose} aria-label="收起">
            <X />
          </Button>
        )}
      </div>
      {s ? (
        <>
          <ol ref={strip} className="relative flex overflow-x-auto pb-1">
            {steps.map((x, i) => (
              <Node key={i} s={x} i={i} last={i === steps.length - 1} now={now} sel={i === step} onClick={() => onStep(i)} />
            ))}
          </ol>
          <Detail key={step} s={s} now={now} />
        </>
      ) : (
        <p className="text-xs text-muted-foreground">还没有步骤信号</p>
      )}
    </div>
  );
}
