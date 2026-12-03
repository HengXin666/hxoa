// Live pstack diagram: every session's latest task drawn as its own coloured path, with a marker where it is now.
import * as React from "react";
import { Badge } from "@hx/ui/ui/badge";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@hx/ui/ui/hover-card";
import { cn } from "@/lib/utils";
import { when, type Session, type Stage } from "@/components/observe/model";
import { bounds, edgePath, lanes, NH, NW, PALETTE, W, xOf, Y, type Lane } from "./lanes";
import { LABEL, STAGES } from "./stages";

const DRAW_MS = 900;
const still = () => matchMedia("(prefers-reduced-motion: reduce)").matches;

// Which lanes just moved: same task as the last poll, one or more stages further.
function useMoved(ls: Lane[]) {
  const prev = React.useRef<Map<string, { since: string; len: number }> | null>(null);
  const seen = prev.current;
  const moved = new Map<string, number>();
  for (const l of ls) {
    const p = seen?.get(l.id);
    if (p && p.since === l.since && l.stages.length > p.len) moved.set(l.id, l.stages.length);
  }
  React.useEffect(() => {
    prev.current = new Map(ls.map((l) => [l.id, { since: l.since, len: l.stages.length }]));
  });
  return moved;
}

function Edge({
  lane,
  a,
  b,
  k,
  n,
  grow,
  dim,
  focus,
  onHover,
}: {
  lane: Lane;
  a: Stage;
  b: Stage;
  k: number;
  n: number;
  grow: boolean;
  dim: boolean;
  focus: boolean;
  onHover: (label: string | null) => void;
}) {
  const [drawing, setDrawing] = React.useState(grow);
  const d = edgePath(a, b, k, n);
  return (
    <g onMouseEnter={() => onHover(lane.label)} onMouseLeave={() => onHover(null)} className="cursor-pointer">
      <title>{`${lane.label}: ${LABEL[a]} → ${LABEL[b]}`}</title>
      <path d={d} fill="none" stroke="transparent" strokeWidth={12} />
      <path
        d={d}
        fill="none"
        stroke={PALETTE[lane.color]}
        strokeWidth={focus ? 3.5 : 2}
        strokeLinecap="round"
        pathLength={1}
        markerEnd={drawing ? undefined : `url(#arr-${lane.color})`}
        onAnimationEnd={() => setDrawing(false)}
        style={{
          opacity: dim ? 0.12 : 0.85,
          transition: "opacity 150ms, stroke-width 150ms",
          strokeDasharray: drawing ? 1 : undefined,
          animation: drawing ? `flow-draw ${DRAW_MS}ms ease-out` : undefined,
        }}
      />
    </g>
  );
}

function NodeCard({ stage, here }: { stage: (typeof STAGES)[number]; here: Lane[] }) {
  return (
    <div className="grid gap-2 text-sm">
      <div>
        <p className="font-medium">{stage.label}</p>
        <p className="text-muted-foreground text-xs">{stage.hint}</p>
      </div>
      {here.length ? (
        <ul className="grid gap-1.5">
          {here.map((l) => (
            <li key={l.id} className="flex items-center gap-2">
              <span className="size-2.5 shrink-0 rounded-full" style={{ background: PALETTE[l.color] }} />
              <span className="font-medium">{l.label}</span>
              <span className="text-muted-foreground min-w-0 flex-1 truncate text-xs" title={l.title}>
                {l.title}
              </span>
              {l.active ? (
                <Badge variant="secondary" dot="success" live>
                  在线
                </Badge>
              ) : (
                <span className="text-muted-foreground shrink-0 text-xs tabular-nums">{when(l.end)}</span>
              )}
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground text-xs">现在没有会话停在这里</p>
      )}
    </div>
  );
}

export function LiveDiagram({ sessions }: { sessions: Session[] }) {
  const { lanes: ls, hidden } = lanes(sessions);
  const moved = useMoved(ls);
  const [hover, setHover] = React.useState<string | null>(null);
  const n = ls.length;
  const [y0, h] = bounds(ls);
  const onPath = (st: Stage) => !hover || ls.some((l) => l.label === hover && l.stages.includes(st));

  if (!n) return <p className="text-muted-foreground py-8 text-center text-sm">还没有会话走进 pstack</p>;
  return (
    <div className="grid gap-3">
      <svg viewBox={`0 ${y0} ${W} ${h}`} className="w-full" role="img" aria-label="pstack 实时状态图">
        <defs>
          {PALETTE.map((c, i) => (
            <marker key={i} id={`arr-${i}`} viewBox="0 0 10 10" refX="6" refY="5" markerWidth="8" markerHeight="8" markerUnits="userSpaceOnUse" orient="auto">
              <path d="M 0 0 L 10 5 L 0 10 z" fill={c} />
            </marker>
          ))}
        </defs>
        {ls.map((l, k) =>
          l.edges.map(([a, b], e) => {
            const grow = !still() && moved.has(l.id) && e === l.edges.length - 1;
            return (
              <Edge
                key={`${l.id}:${a}>${b}${grow ? ":" + moved.get(l.id) : ""}`}
                lane={l}
                a={a}
                b={b}
                k={k}
                n={n}
                grow={grow}
                dim={!!hover && hover !== l.label}
                focus={hover === l.label}
                onHover={setHover}
              />
            );
          }),
        )}
        {STAGES.map((s, i) => {
          const here = ls.filter((l) => l.at === s.key);
          const x = xOf(i);
          return (
            <HoverCard key={s.key} openDelay={80} closeDelay={60}>
              <HoverCardTrigger asChild>
                <g className="cursor-default" style={{ opacity: onPath(s.key) ? 1 : 0.4, transition: "opacity 150ms" }}>
                  <rect
                    x={x - NW / 2}
                    y={Y - NH / 2}
                    width={NW}
                    height={NH}
                    rx={10}
                    className={cn("fill-card", here.length ? "stroke-foreground/70" : "stroke-border")}
                    strokeWidth={here.length ? 1.5 : 1}
                  />
                  <text x={x - NW / 2 + 12} y={Y - 5} className="fill-foreground text-[12px] font-medium">
                    {s.label}
                  </text>
                  {here.slice(0, 7).map((l, m) => {
                    const cx = x - NW / 2 + 16 + m * 11,
                      cy = Y + 13;
                    return (
                      <g
                        key={`${l.id}:${l.stages.length}`}
                        className={cn("origin-center [transform-box:fill-box]", !still() && moved.has(l.id) && "animate-[flow-land_900ms_ease-out]")}
                        onMouseEnter={() => setHover(l.label)}
                        onMouseLeave={() => setHover(null)}
                      >
                        {l.active && !still() && (
                          <circle cx={cx} cy={cy} r={4} fill={PALETTE[l.color]}>
                            <animate attributeName="r" values="4;9" dur="1.8s" repeatCount="indefinite" />
                            <animate attributeName="opacity" values="0.5;0" dur="1.8s" repeatCount="indefinite" />
                          </circle>
                        )}
                        <circle cx={cx} cy={cy} r={hover === l.label ? 5 : 4} fill={PALETTE[l.color]} />
                      </g>
                    );
                  })}
                  {here.length === 1 && (
                    <text x={x - NW / 2 + 25} y={Y + 17} className="fill-muted-foreground text-[11px]">
                      {here[0].label.length > 9 ? here[0].label.slice(0, 8) + "…" : here[0].label}
                    </text>
                  )}
                  {here.length > 7 && (
                    <text x={x + NW / 2 - 8} y={Y + 17} textAnchor="end" className="fill-muted-foreground text-[11px]">
                      +{here.length - 7}
                    </text>
                  )}
                </g>
              </HoverCardTrigger>
              <HoverCardContent className="w-80" side="bottom">
                <NodeCard stage={s} here={here} />
              </HoverCardContent>
            </HoverCard>
          );
        })}
      </svg>
      <div className="flex flex-wrap items-center gap-1.5">
        {ls.map((l) => (
          <Badge
            key={l.id}
            variant="outline"
            className={cn("cursor-pointer gap-1.5 transition-opacity", hover && hover !== l.label && "opacity-40")}
            onMouseEnter={() => setHover(l.label)}
            onMouseLeave={() => setHover(null)}
            title={l.title}
          >
            <span className="size-2 rounded-full" style={{ background: PALETTE[l.color] }} />
            {l.label}
            <span className="text-muted-foreground">{LABEL[l.at]}</span>
          </Badge>
        ))}
        {hidden > 0 && <span className="text-muted-foreground text-xs">另有 {hidden} 个较早的会话没画出</span>}
      </div>
    </div>
  );
}
