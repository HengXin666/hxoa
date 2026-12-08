// The latest checkpoint: a phase chip, the decision text, and how long ago it was logged.
import { Flag } from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { ago, ms } from "./time";
import Flash from "./Flash";

const PHASE: Record<string, string> = {
  plan: "bg-sky-500/12 text-sky-700 ring-sky-500/30 dark:text-sky-300",
  impl: "bg-violet-500/12 text-violet-700 ring-violet-500/30 dark:text-violet-300",
  verify: "bg-emerald-500/12 text-emerald-700 ring-emerald-500/30 dark:text-emerald-300",
  review: "bg-amber-500/12 text-amber-700 ring-amber-500/30 dark:text-amber-300",
  done: "bg-emerald-500/12 text-emerald-700 ring-emerald-500/30 dark:text-emerald-300",
  block: "bg-rose-500/12 text-rose-700 ring-rose-500/30 dark:text-rose-300",
};

type Ckpt = NonNullable<AgentActivity["ckpt"]>;

export default function CkptLine({ ckpt, now }: { ckpt: Ckpt; now: number }) {
  return (
    <div className="flex items-start gap-2 text-xs">
      <Flag className="mt-[3px] size-3.5 shrink-0 text-muted-foreground" />
      <span
        className={cn(
          "mt-px shrink-0 rounded px-1.5 py-px font-mono text-[10px] font-semibold uppercase ring-1 ring-inset",
          PHASE[ckpt.phase] ?? "bg-muted text-muted-foreground ring-border",
        )}
      >
        {ckpt.phase}
      </span>
      <Flash value={ckpt.at} className="min-w-0 flex-1 leading-5">
        <span className="line-clamp-2 break-words text-foreground">
          {ckpt.decision}
          {ckpt.result && <span className="text-muted-foreground"> · {ckpt.result}</span>}
        </span>
      </Flash>
      <span className="shrink-0 leading-5 text-[11px] text-muted-foreground">{ago(now - ms(ckpt.at))}</span>
    </div>
  );
}
