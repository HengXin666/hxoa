// 「实时活动」: what needs the owner, one card per agent in a fixed order, what changed since the last look, then the raw timeline on demand.
import * as React from "react";
import { BookOpen, ChevronDown, FolderGit2, Radio, WifiOff } from "lucide-react";
import { Button } from "@hx/ui/ui/button";
import { Card } from "@hx/ui/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@hx/ui/ui/collapsible";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import AgentCard from "./AgentCard";
import AgentDetail from "./AgentDetail";
import AttentionList, { attentionRows } from "./AttentionList";
import EmptyState from "./EmptyState";
import ParallelTimeline from "./ParallelTimeline";
import SinceDigest from "./SinceDigest";
import { KIND_ORDER, KIND_STYLE } from "./ops";
import { useSeen } from "./model";
import { useActivity, useNow } from "./useActivity";

/** URL state of the page: /activity[/<lane id>][?open=<id>,<id>&timeline=1] */
export type ActivityRoute = { agent?: string; open: string[]; timeline: boolean };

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
        <p className="text-muted-foreground mt-1 text-sm">什么需要你看, 每个 Agent 在做什么, 做到哪了</p>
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
    return <AgentDetail key={route.agent} id={route.agent} agents={agents} loaded={!!data} now={now} seen={seen} onSeen={onSeen} />;
  }

  const rows = attentionRows(agents, seen);
  const toggle = (id: string, open: boolean) =>
    onRoute({ ...route, open: open ? [...route.open.filter((x) => x !== id), id] : route.open.filter((x) => x !== id) });

  return (
    <section className="grid grid-cols-1 gap-4">
      {head}
      {!data && !error && <Skeleton className="h-40 rounded-xl" />}
      {data && agents.length === 0 && <EmptyState />}
      <AttentionList rows={rows} now={now} />
      {agents.length > 0 && <SinceDigest agents={agents} seen={seen} onMark={() => mark(agents, Date.now() + skew.current)} />}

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

      {agents.length > 0 && (
        <Collapsible open={route.timeline} onOpenChange={(timeline) => onRoute({ ...route, timeline })}>
          <Card className="gap-3 px-4 py-3">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <CollapsibleTrigger asChild>
                <Button variant="ghost" size="sm" className="-ml-2">
                  <ChevronDown className={cn("motion-safe:transition-transform", route.timeline && "rotate-180")} />
                  并行时间线
                </Button>
              </CollapsibleTrigger>
              <span className="text-muted-foreground text-xs">近 30 分钟谁和谁在并行, 点一行打开它</span>
              {route.timeline && (
                <span className="text-muted-foreground ml-auto flex flex-wrap gap-x-2.5 gap-y-1 text-[11px]">
                  {KIND_ORDER.map((k) => (
                    <span key={k} className="inline-flex items-center gap-1">
                      <span className={cn("h-2.5 w-[3px] rounded-full", KIND_STYLE[k].fill)} />
                      {KIND_STYLE[k].label}
                    </span>
                  ))}
                </span>
              )}
            </div>
            <CollapsibleContent>
              <ParallelTimeline agents={agents} now={now} />
            </CollapsibleContent>
          </Card>
        </Collapsible>
      )}
    </section>
  );
}
