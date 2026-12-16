// 「实时活动」: one todo column per agent on top as the overview with the picked lane's step flow under it, what needs the owner, then one card per agent grouped by workspace.
import * as React from "react";
import { BookOpen, FolderGit2, Radio, WifiOff } from "lucide-react";
import { Card } from "@hx/ui/ui/card";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import AgentCard from "./AgentCard";
import AgentDetail from "./AgentDetail";
import AttentionList, { attentionRows } from "./AttentionList";
import EmptyState from "./EmptyState";
import StepFlow from "./StepFlow";
import TodoLanes, { type StepSel } from "./TodoLanes";
import { defaultStep } from "./steps";
import { current, PHASE, PHASE_ORDER, silence } from "./phases";
import { useSeen } from "./model";
import { useActivity, useNow } from "./useActivity";

/** URL state of the page: /activity[/<lane id>][?open=<id>,<id>][&lane=<id>][&step=<n>]; step is 1-based in the URL */
export type ActivityRoute = { agent?: string; open: string[]; lane?: string; step?: number };

type Group = { ws: string; home: boolean; agents: AgentActivity[] };

/** Groups by workspace in the server's order, which is the order lanes first appeared. */
function group(agents: AgentActivity[]): Group[] {
  const out: Group[] = [];
  for (const a of agents) {
    let g = out.find((x) => x.ws === a.ws);
    if (!g) out.push((g = { ws: a.ws, home: a.home, agents: [] }));
    g.agents.push(a);
  }
  return out;
}

function Overview({ agents, now, sel, onSelect }: { agents: AgentActivity[]; now: number; sel?: StepSel; onSelect: (s?: StepSel) => void }) {
  const lane = sel && agents.find((a) => a.id === sel.lane);
  const working = agents.filter((a) => a.state === "working").length;
  const blocked = agents.filter((a) => current(a)?.phase === "blocked").length;
  const stale = agents.filter((a) => silence(a, now) > 0 && a.state !== "quiet").length;
  return (
    <Card className="gap-3 px-4 py-3.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h2 className="text-sm font-semibold">各 Agent 的 Todo</h2>
        <span className="text-muted-foreground text-xs tabular-nums">
          {agents.length} 个 Agent · {working} 个在做
          {blocked > 0 && <span className="text-rose-600 dark:text-rose-400"> · {blocked} 个等你</span>}
          {stale > 0 && <span className="text-amber-600 dark:text-amber-400"> · {stale} 个无信号</span>}
        </span>
        <span className="text-muted-foreground ml-auto flex flex-wrap gap-x-2.5 gap-y-1 text-[11px]">
          {PHASE_ORDER.map((k) => (
            <span key={k} className="inline-flex items-center gap-1">
              <span className={cn("h-2.5 w-2.5 rounded-[3px]", PHASE[k].fill)} />
              {PHASE[k].label}
            </span>
          ))}
        </span>
      </div>
      <TodoLanes agents={agents} now={now} sel={sel} onSelect={onSelect} />
      {lane && sel && (
        <div className="border-t pt-3">
          <StepFlow a={lane} now={now} step={sel.step} onStep={(step) => onSelect({ lane: lane.id, step })} onClose={() => onSelect(undefined)} />
        </div>
      )}
    </Card>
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

  const head = (
    <div className="flex flex-wrap items-end gap-x-3 gap-y-1">
      <div className="min-w-0">
        <h1 className="text-xl font-semibold">实时活动</h1>
        <p className="text-muted-foreground mt-1 text-sm">谁在并行, 各自在处理哪个 issue / PR, 什么需要你看</p>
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
  );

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

  const rows = attentionRows(agents, seen);
  const toggle = (id: string, open: boolean) =>
    onRoute({ ...route, open: open ? [...route.open.filter((x) => x !== id), id] : route.open.filter((x) => x !== id) });

  return (
    <section className="grid grid-cols-1 gap-4">
      {head}
      {!data && !error && <Skeleton className="h-40 rounded-xl" />}
      {data && agents.length === 0 && <EmptyState />}
      {agents.length > 0 && (
        <Overview
          agents={agents}
          now={now}
          sel={route.lane ? { lane: route.lane, step: route.step ?? defaultStep(agents.find((a) => a.id === route.lane) ?? agents[0]) } : undefined}
          onSelect={(s) => onRoute({ ...route, lane: s?.lane, step: s?.step })}
        />
      )}
      <AttentionList rows={rows} now={now} />

      {group(agents).map((g) => (
        <section key={g.ws} className="min-w-0 space-y-2.5">
          <div className="flex items-center gap-2">
            {g.home ? <BookOpen className="size-4 text-muted-foreground" /> : <FolderGit2 className="size-4 text-muted-foreground" />}
            <h2 className="truncate text-sm font-semibold">{g.ws}</h2>
            {g.home && <span className="rounded-full border px-1.5 text-[10px] text-muted-foreground">home 库</span>}
            <span className="h-px flex-1 bg-border" />
            <span className="text-muted-foreground text-[11px] tabular-nums">{g.agents.length} 个 Agent</span>
          </div>
          <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-2">
            {g.agents.map((a) => (
              <AgentCard key={a.id} a={a} now={now} seen={seen[a.id]} open={route.open.includes(a.id)} onOpen={(o) => toggle(a.id, o)} />
            ))}
          </div>
        </section>
      ))}
    </section>
  );
}
