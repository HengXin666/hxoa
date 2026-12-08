// "需要你看": one row per open reason, oldest first, each linking to its lane's detail; hidden when empty.
import { BellRing } from "lucide-react";
import { Card } from "@hx/ui/ui/card";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemMeta, ItemTitle } from "@hx/ui/ui/item";
import { cn } from "@/lib/utils";
import type { AgentActivity, Attn } from "@/lib/api";
import { ATTN, laneHref, openAttention, type Seen } from "./model";
import { agentName } from "./ops";
import { ago, ms, span } from "./time";

type Row = { a: AgentActivity; x: Attn };

const TONE = {
  destructive: "bg-destructive",
  warning: "bg-warning",
  success: "bg-success",
  info: "bg-sky-500",
  muted: "bg-muted-foreground/50",
} as const;

export function attentionRows(agents: AgentActivity[], seen: Record<string, Seen>): Row[] {
  return agents.flatMap((a) => openAttention(a, seen[a.id]).map((x) => ({ a, x }))).sort((p, q) => ms(p.x.at) - ms(q.x.at));
}

export default function AttentionList({ rows, now }: { rows: Row[]; now: number }) {
  if (!rows.length) return null;
  return (
    <Card className="gap-2 border-amber-500/40 py-3 pr-3 pl-4">
      <h2 className="flex items-center gap-2 text-sm font-semibold">
        <BellRing className="size-4 text-amber-600 dark:text-amber-400" />
        需要你看
        <span className="text-muted-foreground font-normal tabular-nums">{rows.length}</span>
      </h2>
      <ItemGroup size="sm">
        {rows.map(({ a, x }) => {
          const k = ATTN[x.kind];
          return (
            <Item key={`${a.id}|${x.kind}`} asChild>
              <a href={laneHref(a.id)}>
                <span aria-hidden className={cn("size-2 shrink-0 rounded-full", TONE[k.tone])} />
                <ItemContent>
                  <ItemTitle>
                    <span className="font-medium">{agentName(a)}</span>
                    <span className="text-muted-foreground font-normal"> · {k.label}</span>
                  </ItemTitle>
                  <ItemDescription className="font-mono text-[11px]" title={x.text}>
                    {x.text}
                  </ItemDescription>
                </ItemContent>
                <ItemMeta className="text-[11px]">{k.event ? ago(now - ms(x.at)) : `已 ${span(now - ms(x.at))}`}</ItemMeta>
              </a>
            </Item>
          );
        })}
      </ItemGroup>
    </Card>
  );
}
