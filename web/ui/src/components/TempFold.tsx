// Folds offline temporary connections away so the user's own stay in view
import * as React from "react";
import { ChevronRight } from "lucide-react";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@hx/ui/ui/collapsible";
import type { TokenView } from "@/lib/api";
import { cn } from "@/lib/utils";

/** shown: the user's own and online temp ones; folded: offline temp ones */
export function splitTemp(tokens: TokenView[]) {
  const folded = (t: TokenView) => t.kind === "temp" && !t.online;
  return { shown: tokens.filter((t) => !folded(t)), folded: tokens.filter(folded) };
}

export const tempLabel = (n: number) => `临时连接 ${n} 个`;

/** One collapsed-by-default group holding the folded rows */
export function TempFold({ count, className, children }: { count: number; className?: string; children: React.ReactNode }) {
  const [open, setOpen] = React.useState(false);
  if (!count) return null;
  return (
    <Collapsible open={open} onOpenChange={setOpen} className={className}>
      <CollapsibleTrigger className="text-muted-foreground hover:bg-accent/40 flex w-full cursor-pointer items-center gap-1.5 px-4 py-2 text-left text-sm">
        <ChevronRight className={cn("size-4 transition-transform motion-reduce:transition-none", open && "rotate-90")} />
        {tempLabel(count)}
      </CollapsibleTrigger>
      <CollapsibleContent>{children}</CollapsibleContent>
    </Collapsible>
  );
}
