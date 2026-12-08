// Lane status as words with a static dot; no pulse, the word carries the state.
import { Badge } from "@hx/ui/ui/badge";
import { cn } from "@/lib/utils";
import { STATUS, type Status } from "./model";
import Flash from "./Flash";

const DOT: Record<Status, string> = {
  doing: "bg-success",
  waiting: "bg-warning",
  idle: "bg-muted-foreground/50",
  done: "bg-sky-500",
};

export function StatusBadge({ status }: { status: Status }) {
  const s = STATUS[status];
  return (
    <Flash value={status} className="mx-0 px-0">
      <Badge variant="outline" dot={s.tone} title={s.hint} className="font-normal">
        {s.label}
      </Badge>
    </Flash>
  );
}

export default function StatusDot({ status, className }: { status: Status; className?: string }) {
  return <span className={cn("inline-flex size-2 shrink-0 rounded-full", DOT[status], className)} title={STATUS[status].label} />;
}
