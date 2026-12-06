// Plan progress: one segment per step (done / current / todo) and the step list under it.
import * as React from "react";
import { Check, ChevronDown, Circle, ListChecks } from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";

type Plan = NonNullable<AgentActivity["plan"]>;

export default function PlanProgress({ plan }: { plan: Plan }) {
  const n = plan.steps.length;
  const done = Math.min(plan.done, n);
  const finished = done >= n;
  // long plans start folded to the steps around the current one
  const [open, setOpen] = React.useState(n <= 6);
  const from = open ? 0 : Math.max(0, Math.min(done - 1, n - 4));
  const shown = open ? plan.steps : plan.steps.slice(from, from + 4);

  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2 text-xs">
        <ListChecks className="size-3.5 text-muted-foreground" />
        <span className="text-muted-foreground">计划</span>
        <span className="ml-auto font-mono tabular-nums">
          <span className={finished ? "text-emerald-600 dark:text-emerald-400" : "text-foreground"}>{done}</span>
          <span className="text-muted-foreground">/{n}</span>
        </span>
      </div>
      <div className="flex gap-[3px]" role="progressbar" aria-valuemin={0} aria-valuemax={n} aria-valuenow={done}>
        {plan.steps.map((s, i) => (
          <span
            key={i}
            title={`${i + 1}. ${s}`}
            className={cn(
              "h-1.5 flex-1 rounded-full",
              i < done && "bg-emerald-500",
              i === done && "bg-sky-500 motion-safe:animate-pulse",
              i > done && "bg-muted-foreground/15",
            )}
          />
        ))}
      </div>
      <ol className="space-y-0.5">
        {shown.map((s, j) => {
          const i = from + j;
          const st = i < done ? "done" : i === done ? "cur" : "todo";
          return (
            <li key={i} className="flex items-start gap-2 text-xs leading-5">
              <span className="mt-[3px] flex size-3.5 shrink-0 items-center justify-center">
                {st === "done" && <Check className="size-3.5 text-emerald-600 dark:text-emerald-400" />}
                {st === "cur" && <span className="size-2 rounded-full bg-sky-500 ring-4 ring-sky-500/20" />}
                {st === "todo" && <Circle className="size-2.5 text-muted-foreground/50" />}
              </span>
              <span
                className={cn(
                  "min-w-0 break-words",
                  st === "done" && "text-muted-foreground line-through decoration-muted-foreground/40",
                  st === "cur" && "font-medium text-foreground",
                  st === "todo" && "text-muted-foreground",
                )}
              >
                <span className="mr-1 font-mono text-[10px] text-muted-foreground/70">{i + 1}</span>
                {s}
              </span>
            </li>
          );
        })}
      </ol>
      {n > 6 && (
        <button type="button" onClick={() => setOpen((o) => !o)} className="flex items-center gap-1 text-[11px] text-muted-foreground hover:text-foreground">
          <ChevronDown className={cn("size-3 transition-transform", open && "rotate-180")} />
          {open ? "收起" : `全部 ${n} 步`}
        </button>
      )}
    </div>
  );
}
