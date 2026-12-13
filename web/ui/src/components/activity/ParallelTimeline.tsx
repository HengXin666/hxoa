// One band per agent over the last 30 minutes: who it is, what it works on, per-minute density, op ticks and the running exec.
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import StatusDot from "./StatusDot";
import { byState, LinkChip, mainRepo } from "./LinkChips";
import { laneHref, status } from "./model";
import { agentHue, agentName, KIND_STYLE, opKind } from "./ops";
import { fmtDur, LONG_EXEC, ms } from "./time";

const SPAN = 30 * 60_000;

export default function ParallelTimeline({ agents, now }: { agents: AgentActivity[]; now: number }) {
  const t0 = now - SPAN;
  const pct = (t: number) => Math.min(100, Math.max(0, ((t - t0) / SPAN) * 100));

  return (
    <div className="min-w-0">
      <div className="grid grid-cols-[minmax(0,8rem)_1fr] items-end gap-x-3 sm:grid-cols-[minmax(0,19rem)_1fr]">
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
            <div key={a.id} className="grid w-full grid-cols-[minmax(0,8rem)_1fr] items-center gap-x-3 rounded-md sm:grid-cols-[minmax(0,19rem)_1fr]">
              <span className="flex min-w-0 flex-col gap-1 py-0.5">
                <a href={laneHref(a.id)} className="flex min-w-0 items-center gap-1.5 text-xs hover:underline" title={`${agentName(a)} · 打开详情`}>
                  <StatusDot status={status(a)} />
                  <span className="truncate font-medium">{agentName(a)}</span>
                  <span className="truncate text-[11px] text-muted-foreground">{a.ws}</span>
                </a>
                {a.links.length > 0 && (
                  <span className="flex min-w-0 flex-wrap gap-1 pl-3.5">
                    {byState(a.links)
                      .slice(0, 3)
                      .map((l, i) => (
                        <LinkChip key={`${l.repo}#${l.num}`} l={l} repo={mainRepo(a.links)} compact={i > 0} />
                      ))}
                  </span>
                )}
              </span>
              <a
                href={laneHref(a.id)}
                className={cn("relative block h-6 overflow-hidden rounded bg-muted/70 ring-1 ring-inset ring-border/60", a.state === "quiet" && "opacity-60")}
                title={`${agentName(a)} · 打开详情`}
              >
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
                {a.recent.map((r) => {
                  const t = ms(r.at);
                  if (t < t0) return null;
                  const k = opKind(r.op, r.act);
                  const w = r.dur ? Math.max(0.35, (r.dur / SPAN) * 100) : 0;
                  return (
                    <span
                      key={r.id}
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
              </a>
            </div>
          );
        })}
      </div>
    </div>
  );
}
