// 「实时活动」: the overview is only the agents' todo lanes side by side; a lane opens its own page.
import * as React from "react";
import { Radio, WifiOff } from "lucide-react";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import AgentDetail from "./AgentDetail";
import EmptyState from "./EmptyState";
import TodoLanes from "./TodoLanes";
import { current, PHASE, PHASE_ORDER, silence } from "./phases";
import { useScroll, useSeen } from "./model";
import { useActivity, useNow } from "./useActivity";

/** URL state of the page: /activity, or /activity/<lane id>[?step=<n>] with step 1-based in the URL */
export type ActivityRoute = { agent?: string; step?: number };

function Counts({ agents, now }: { agents: AgentActivity[]; now: number }) {
  const working = agents.filter((a) => a.state === "working").length;
  const blocked = agents.filter((a) => current(a)?.phase === "blocked").length;
  const stale = agents.filter((a) => silence(a, now) > 0 && a.state !== "quiet").length;
  const unrevised = agents.filter((a) => a.spec?.pending).length;
  return (
    <span className="text-muted-foreground text-xs tabular-nums">
      {agents.length} 个 Agent · {working} 个在做
      {blocked > 0 && <span className="text-rose-600 dark:text-rose-400"> · {blocked} 个等你</span>}
      {unrevised > 0 && <span className="text-amber-600 dark:text-amber-400"> · {unrevised} 个计划待修订</span>}
      {stale > 0 && <span className="text-amber-600 dark:text-amber-400"> · {stale} 个无信号</span>}
    </span>
  );
}

export default function ActivityView({ route, onRoute, onLogin }: { route: ActivityRoute; onRoute: (r: ActivityRoute) => void; onLogin?: () => void }) {
  const { data, error, skew } = useActivity(onLogin);
  const now = useNow(skew);
  const { seen, mark } = useSeen();
  const agents = data?.agents ?? [];
  const live = agents.some((a) => a.state === "working");
  const onSeen = React.useCallback((a: AgentActivity) => mark([a], Date.now() + skew.current), [mark, skew]);

  // a first visit starts from what is on screen, so nothing reads as new yet
  const fresh = React.useRef(Object.keys(seen).length === 0);
  React.useEffect(() => {
    if (fresh.current && data) {
      fresh.current = false;
      mark(data.agents, Date.now() + skew.current, false);
    }
  }, [data, mark, skew]);

  if (route.agent) {
    return (
      <AgentDetail
        key={route.agent}
        id={route.agent}
        agents={agents}
        loaded={!!data}
        now={now}
        seen={seen}
        onSeen={onSeen}
        step={route.step}
        onStep={(step) => onRoute({ ...route, step })}
      />
    );
  }
  return <Overview agents={agents} loaded={!!data} error={error} live={live} now={now} />;
}

function Overview({ agents, loaded, error, live, now }: { agents: AgentActivity[]; loaded: boolean; error?: string | null; live: boolean; now: number }) {
  useScroll("overview", loaded);
  return (
    <section className="grid grid-cols-1 gap-3">
      <div className="flex flex-wrap items-end gap-x-3 gap-y-1">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold">实时活动</h1>
          <p className="text-muted-foreground mt-1 text-sm">每个 Agent 一列 Todo; 点一列看它的计划, 版本和实际做了什么</p>
        </div>
        <span className="text-muted-foreground ml-auto inline-flex items-center gap-1.5 pb-0.5 text-xs">
          {error ? (
            <>
              <WifiOff className="size-3.5 text-destructive" />
              <span className="text-destructive">取不到活动: {error}</span>
            </>
          ) : (
            <>
              <Radio className={live ? "text-success size-3.5" : "size-3.5"} />
              自动更新, 切到后台暂停
            </>
          )}
        </span>
      </div>
      {!loaded && !error && <Skeleton className="h-40 rounded-xl" />}
      {loaded && agents.length === 0 && <EmptyState />}
      {agents.length > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <Counts agents={agents} now={now} />
            <span className="text-muted-foreground ml-auto flex flex-wrap gap-x-2.5 gap-y-1 text-[11px]">
              {PHASE_ORDER.map((k) => (
                <span key={k} className="inline-flex items-center gap-1">
                  <span className={cn("h-2.5 w-2.5 rounded-[3px]", PHASE[k].fill)} />
                  {PHASE[k].label}
                </span>
              ))}
            </span>
          </div>
          <TodoLanes agents={agents} now={now} />
        </>
      )}
    </section>
  );
}
