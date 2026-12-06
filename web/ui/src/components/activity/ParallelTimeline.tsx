// One band per agent over the last 30 minutes: per-minute density, op ticks and the running exec.
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import StatusDot from "./StatusDot";
import { agentHue, agentName, KIND_STYLE, opKind } from "./ops";
import { fmtDur, LONG_EXEC, ms } from "./time";

const SPAN = 30 * 60_000;

export default function ParallelTimeline({ agents, now }: { agents: AgentActivity[]; now: number }) {
  const t0 = now - SPAN;
  const pct = (t: number) => Math.min(100, Math.max(0, ((t - t0) / SPAN) * 100));
  const jump = (id: string) => document.getElementById(`agent-${id}`)?.scrollIntoView({ behavior: "smooth", block: "start" });

  return (
    <div className="min-w-0">
      <div className="grid grid-cols-[minmax(0,6.5rem)_1fr] items-end gap-x-3 sm:grid-cols-[minmax(0,12rem)_1fr]">
        <span />
        <div className="relative mb-1 h-4 text-[10px] tabular-nums text-muted-foreground">
          {[30, 20, 10].map((m) => (
            <span key={m} className="absolute -translate-x-1/2 first:translate-x-0" style={{ left: `${pct(now - m * 60_000)}%` }}>
              -{m}m
            </span>
          ))}
          <span className="absolute right-0">现在</span>
        </div>
      </div>
      <div className="space-y-1">
        {agents.map((a) => {
          const hue = agentHue(a.id);
          const max = Math.max(1, ...a.spark);
          const cur = a.current;
          const curFrom = cur ? pct(ms(cur.since)) : 0;
          const long = cur ? now - ms(cur.since) > LONG_EXEC : false;
          return (
            <button
              key={a.id}
              type="button"
              onClick={() => jump(a.id)}
              className="group grid w-full grid-cols-[minmax(0,6.5rem)_1fr] items-center gap-x-3 rounded-md text-left sm:grid-cols-[minmax(0,12rem)_1fr]"
              title={`${agentName(a)} · 点击跳到它的卡片`}
            >
              <span className="flex min-w-0 items-center gap-1.5 text-xs">
                <StatusDot state={a.state} className="scale-90" />
                <span className="truncate group-hover:underline">{agentName(a)}</span>
              </span>
              <span className={cn("relative h-6 overflow-hidden rounded bg-muted/70 ring-1 ring-inset ring-border/60", a.state === "quiet" && "opacity-60")}>
                {/* per-minute density */}
                {a.spark.map((v, i) =>
                  v > 0 ? (
                    <span
                      key={i}
                      className="absolute inset-y-0"
                      style={{
                        left: `${(i / a.spark.length) * 100}%`,
                        width: `${100 / a.spark.length}%`,
                        background: `oklch(0.66 0.13 ${hue} / ${0.14 + 0.4 * (v / max)})`,
                      }}
                    />
                  ) : null,
                )}
                {/* running exec */}
                {cur && (
                  <span
                    className={cn(
                      "absolute inset-y-1 rounded-sm ring-1 ring-inset",
                      long ? "bg-amber-500/35 ring-amber-500/70" : "bg-violet-500/30 ring-violet-500/60",
                      "bg-[length:8px_8px] bg-[linear-gradient(135deg,rgb(255_255_255/0.25)_25%,transparent_25%,transparent_50%,rgb(255_255_255/0.25)_50%,rgb(255_255_255/0.25)_75%,transparent_75%)]",
                    )}
                    style={{ left: `${curFrom}%`, right: 0 }}
                    title={`${cur.target} · ${fmtDur(now - ms(cur.since))}`}
                  />
                )}
                {/* op ticks */}
                {a.recent.map((r, i) => {
                  const t = ms(r.at);
                  if (t < t0) return null;
                  const k = opKind(r.op, r.act);
                  const w = r.dur ? Math.max(0.35, (r.dur / SPAN) * 100) : 0;
                  return (
                    <span
                      key={i}
                      className={cn(
                        "absolute top-1/2 h-3 -translate-y-1/2 rounded-full",
                        r.ok === false ? "bg-destructive" : KIND_STYLE[k].fill,
                        w ? "" : "w-[2px]",
                      )}
                      style={w ? { left: `${pct(t - r.dur!)}%`, width: `${w}%` } : { left: `${pct(t)}%` }}
                    />
                  );
                })}
                <span className="absolute inset-y-0 right-0 w-px bg-foreground/40" />
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
