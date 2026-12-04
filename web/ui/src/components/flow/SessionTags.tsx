// Session tags under the pstack diagram: click to pick which sessions are drawn; none picked draws all.
import * as React from "react";
import { X } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { cn } from "@/lib/utils";
import { when, type Session } from "@/components/observe/model";
import { drawable, MAX_LANES, PALETTE, type Lane } from "./lanes";
import { LABEL } from "./stages";

export function SessionTags({
  sessions,
  lanes,
  hidden,
  pick,
  onPick,
  hover,
  onHover,
}: {
  sessions: Session[];
  lanes: Lane[];
  hidden: number;
  pick: Set<string>;
  onPick: (p: Set<string>) => void;
  hover: string | null;
  onHover: (label: string | null) => void;
}) {
  const [more, setMore] = React.useState(false);
  const color = new Map(lanes.map((l) => [l.id, l.color]));
  const all = drawable(sessions);
  const SHOW = 12;
  const shown = more ? all : all.filter((x, i) => i < SHOW || pick.has(x.s.id));
  const toggle = (id: string) => {
    const next = new Set(pick);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    onPick(next);
  };
  return (
    <div className="grid gap-1.5">
      <div className="flex flex-wrap items-center gap-1.5">
        {shown.map(({ s, ep }) => {
          const on = pick.has(s.id);
          const c = color.get(s.id);
          return (
            <Badge
              key={s.id}
              role="checkbox"
              aria-checked={on}
              tabIndex={0}
              variant={on ? "secondary" : "outline"}
              className={cn(
                "cursor-pointer gap-1.5 transition-opacity select-none",
                on && "ring-foreground/60 ring-1",
                pick.size > 0 && !on && "opacity-50 hover:opacity-80",
                !pick.size && hover && hover !== s.label && "opacity-40",
              )}
              onClick={() => toggle(s.id)}
              onKeyDown={(e) => (e.key === " " || e.key === "Enter") && (e.preventDefault(), toggle(s.id))}
              onMouseEnter={() => c !== undefined && onHover(s.label)}
              onMouseLeave={() => onHover(null)}
              title={`${ep!.title}\n点击${on ? "取消选中" : "只看选中的会话"}`}
            >
              <span className={cn("size-2 rounded-full", c === undefined && "bg-muted-foreground/40")} style={c !== undefined ? { background: PALETTE[c] } : undefined} />
              {s.label}
              <span className="text-muted-foreground">{LABEL[ep!.steps.at(-1)!.stage]}</span>
              <span className="text-muted-foreground/70 text-[10px] tabular-nums">{s.active ? "在线" : when(ep!.end)}</span>
            </Badge>
          );
        })}
        {all.length > shown.length && (
          <button onClick={() => setMore(true)} className="text-muted-foreground hover:text-foreground cursor-pointer text-xs">
            还有 {all.length - shown.length} 个更早的会话
          </button>
        )}
        {more && all.length > SHOW && (
          <button onClick={() => setMore(false)} className="text-muted-foreground hover:text-foreground cursor-pointer text-xs">
            收起
          </button>
        )}
        {pick.size > 0 && (
          <button onClick={() => onPick(new Set())} className="text-muted-foreground hover:text-foreground flex cursor-pointer items-center gap-0.5 text-xs">
            <X className="size-3.5" />
            显示全部
          </button>
        )}
      </div>
      <p className="text-muted-foreground text-xs">
        {pick.size
          ? `只看选中的 ${pick.size} 个会话${hidden > 0 ? `, 图上最多画 ${MAX_LANES} 条, 另有 ${hidden} 个没画出` : ""}`
          : `点 tag 可多选, 只看选中的会话; 不选就是全部${hidden > 0 ? `, 图上最多画 ${MAX_LANES} 条, 灰点的 ${hidden} 个较早会话没画出` : ""}`}
      </p>
    </div>
  );
}
