// Agent state dot; working pulses unless the user asked for reduced motion.
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";

type State = AgentActivity["state"];

export const STATE_LABEL: Record<State, string> = { working: "工作中", idle: "空闲", quiet: "沉寂" };

const DOT: Record<State, string> = {
  working: "bg-success",
  idle: "bg-warning",
  quiet: "bg-zinc-400 dark:bg-zinc-500",
};

export default function StatusDot({ state, className }: { state: State; className?: string }) {
  return (
    <span className={cn("relative inline-flex size-2.5 shrink-0", className)} title={STATE_LABEL[state]}>
      {state === "working" && <span className="absolute inset-0 rounded-full bg-success/60 motion-safe:animate-ping" />}
      <span className={cn("relative inline-flex size-2.5 rounded-full", DOT[state])} />
    </span>
  );
}
