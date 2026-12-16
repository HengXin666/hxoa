// Plan progress: the one-line current step for cards.
import { ListChecks } from "lucide-react";
import { Progress } from "@hx/ui/ui/progress";
import type { AgentActivity } from "@/lib/api";
import Flash from "./Flash";

type Plan = NonNullable<AgentActivity["plan"]>;

/** Current step and N/M on one line, with a thin bar under it. */
export function PlanLine({ plan }: { plan: Plan }) {
  const n = plan.steps.length;
  const done = Math.min(plan.done, n);
  const step = done >= n ? "计划已全部完成" : plan.steps[done];
  return (
    <div className="space-y-1.5">
      <div className="flex min-w-0 items-center gap-2 text-xs">
        <ListChecks className="size-3.5 shrink-0 text-muted-foreground" />
        <Flash value={step} className="min-w-0 truncate">
          <span title={step}>
            {done < n && <span className="text-muted-foreground">第 {done + 1} 步 </span>}
            {step}
          </span>
        </Flash>
        <Flash value={done} className="ml-auto shrink-0 font-mono tabular-nums">
          {done}
          <span className="text-muted-foreground">/{n}</span>
        </Flash>
      </div>
      <Progress value={done} max={n} size="sm" tone="success" aria-label={`计划 ${done}/${n}`} />
    </div>
  );
}
