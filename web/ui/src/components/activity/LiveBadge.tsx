// A session's live status as words with a dot, the same words the overview rows use.
import { Badge } from "@hx/ui/ui/badge";
import { cn } from "@/lib/utils";
import Flash from "./Flash";
import { LIVE, type Live } from "./tree";

export function LiveBadge({ live }: { live: Live }) {
  const s = LIVE[live];
  return (
    <Flash value={live} className="mx-0 px-0">
      <Badge variant="outline" title={s.hint} className={cn("gap-1.5 font-normal", s.text)}>
        <span className={cn("size-2 rounded-full", s.dot)} />
        {s.label}
      </Badge>
    </Flash>
  );
}
