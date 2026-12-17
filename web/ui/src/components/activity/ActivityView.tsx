// 「实时活动」: the overview is a tree of workspaces, connections and sessions; a session row opens its own page.
import * as React from "react";
import { EyeOff, Radio, WifiOff, X } from "lucide-react";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { cn } from "@/lib/utils";
import type { ActMonitor, AgentActivity, Remote } from "@/lib/api";
import AgentDetail from "./AgentDetail";
import EmptyState from "./EmptyState";
import ActivityTree from "./ActivityTree";
import MonitorSettings from "./MonitorSettings";
import RemovedView from "./RemovedView";
import { removed, useMonitor, type Monitor } from "./monitor";
import { buildTree, LIVE, useFold, type Rollup, type Space } from "./tree";
import { useScroll, useSeen, type Seen } from "./model";
import { useActivity, useNow } from "./useActivity";

/** URL state of the page: /activity, or /activity/<lane id>[?step=<n>] with step 1-based in the URL; need=1 keeps only what needs the owner, removed=1 lists what left the overview */
export type ActivityRoute = { agent?: string; step?: number; need?: boolean; removed?: boolean };

function Totals({ spaces, all }: { spaces: Space[]; all: Space[] }) {
  const sum = (k: keyof Rollup, list = all) => list.reduce((t, s) => t + s.sum[k], 0);
  const conns = all.reduce((t, s) => t + s.conns.length, 0);
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs tabular-nums text-muted-foreground">
      <span>{all.length} 工作区</span>
      <span>{conns} 连接</span>
      <span>{sum("sessions")} 会话</span>
      <span className={LIVE.doing.text}>{sum("doing")} 在做</span>
      {sum("wait") > 0 && <span className={LIVE.wait.text}>{sum("wait")} 等你</span>}
      {sum("fail") > 0 && <span className={LIVE.fail.text}>{sum("fail")} 阻塞</span>}
      {sum("quiet") > 0 && <span>{sum("quiet")} 无信号</span>}
      {sum("done") > 0 && <span className={LIVE.done.text}>{sum("done")} 已完成</span>}
      {spaces !== all && <span>· 显示 {sum("sessions", spaces)} 个</span>}
    </span>
  );
}

type ViewKind = "all" | "need" | "removed";

function ViewToggle({ view, count, gone, onRoute }: { view: ViewKind; count: number; gone: number; onRoute: (r: ActivityRoute) => void }) {
  const opt = (v: ViewKind, label: React.ReactNode) => (
    <button
      type="button"
      onClick={() => onRoute({ need: v === "need" || undefined, removed: v === "removed" || undefined })}
      aria-pressed={view === v}
      className={cn(
        "rounded-md px-2.5 py-1 text-xs",
        view === v ? "bg-background font-medium shadow-sm ring-1 ring-border" : "text-muted-foreground hover:text-foreground",
      )}
    >
      {label}
    </button>
  );
  return (
    <span className="inline-flex rounded-lg bg-muted p-0.5">
      {opt("all", "全部")}
      {opt(
        "need",
        <>
          需要你处理
          <span className={cn("ml-1 tabular-nums", count > 0 && LIVE.wait.text)}>{count}</span>
        </>,
      )}
      {opt(
        "removed",
        <>
          已移除
          <span className="ml-1 tabular-nums text-muted-foreground">{gone}</span>
        </>,
      )}
    </span>
  );
}

export function BulkBar({ mon }: { mon: Monitor }) {
  if (!mon.sel.size) return null;
  return (
    <div className="sticky top-0 z-20 flex items-center gap-2 rounded-lg border bg-background/95 px-3 py-1.5 text-xs shadow-sm backdrop-blur">
      <span className="tabular-nums">已选 {mon.sel.size} 项</span>
      <button
        type="button"
        onClick={() => void mon.hide([...mon.sel], `${mon.sel.size} 项`)}
        className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-1 font-medium text-primary-foreground hover:bg-primary/90"
      >
        <EyeOff className="size-3.5" />
        移除监控
      </button>
      <button
        type="button"
        onClick={mon.clearSel}
        className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
      >
        <X className="size-3.5" />
        取消选择
      </button>
    </div>
  );
}

export default function ActivityView({ route, onRoute, onLogin }: { route: ActivityRoute; onRoute: (r: ActivityRoute) => void; onLogin?: () => void }) {
  const { data, error, skew, refresh } = useActivity(onLogin);
  const mon = useMonitor(refresh);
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
        need={!!route.need}
        onStep={(step) => onRoute({ ...route, step })}
        onRestore={(a) => void mon.restore([`lane:${a.id}`], a.agent || a.label)}
        remotes={data?.remotes}
      />
    );
  }
  const view: ViewKind = route.removed ? "removed" : route.need ? "need" : "all";
  return (
    <Overview
      agents={agents}
      monitor={data?.monitor}
      remotes={data?.remotes}
      seen={seen}
      loaded={!!data}
      error={error}
      live={live}
      now={now}
      view={view}
      onRoute={onRoute}
      mon={mon}
      refresh={refresh}
    />
  );
}

function Overview({
  agents,
  monitor,
  remotes,
  seen,
  loaded,
  error,
  live,
  now,
  view,
  onRoute,
  mon,
  refresh,
}: {
  agents: AgentActivity[];
  monitor?: ActMonitor;
  remotes?: Record<string, Remote[]>;
  seen: Record<string, Seen>;
  loaded: boolean;
  error?: string | null;
  live: boolean;
  now: number;
  view: ViewKind;
  onRoute: (r: ActivityRoute) => void;
  mon: Monitor;
  refresh: () => void;
}) {
  const need = view === "need";
  const { fold, toggle } = useFold();
  const gone = React.useMemo(() => removed(agents, monitor?.hidden ?? []), [agents, monitor]);
  const all = React.useMemo(() => buildTree(agents, seen, now), [agents, seen, now]);
  const spaces = React.useMemo(() => (need ? buildTree(agents, seen, now, true) : all), [agents, seen, now, need, all]);
  const count = all.reduce((t, s) => t + s.sum.need, 0);
  const doneCount = all.reduce((t, s) => t + s.done.length, 0);
  useScroll("overview", loaded);
  return (
    <section className="grid grid-cols-1 gap-3">
      <div className="flex flex-wrap items-end gap-x-3 gap-y-1">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold">实时活动</h1>
          <p className="text-muted-foreground mt-1 text-sm">按工作区 › 连接 › 会话排开; 等你和阻塞的排在每组前面, 做完的收在组底部, 点一行看它的计划和实际</p>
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
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <ViewToggle view={view} count={count} gone={gone.count} onRoute={onRoute} />
            {view !== "removed" && <Totals spaces={spaces} all={all} />}
            <span className="ml-auto flex items-center gap-1">
              {doneCount > 0 && view !== "removed" && (
                <button
                  type="button"
                  onClick={() => void mon.clearDone()}
                  className="inline-flex h-7 items-center gap-1 rounded-md px-2 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  <EyeOff className="size-3.5" />
                  清除所有已完成
                  <span className="tabular-nums">{doneCount}</span>
                </button>
              )}
              <MonitorSettings mon={monitor} onSaved={refresh} />
            </span>
          </div>
          {view !== "removed" && <BulkBar mon={mon} />}
          {view === "removed" ? (
            <RemovedView agents={agents} hidden={monitor?.hidden ?? []} now={now} mon={mon} />
          ) : spaces.length ? (
            <ActivityTree spaces={spaces} now={now} need={need} fold={fold} toggle={toggle} mon={mon} hideMin={monitor?.done_hide_min ?? 30} remotes={remotes} />
          ) : (
            <p className="rounded-xl border bg-card px-4 py-6 text-center text-sm text-muted-foreground">
              {need ? "现在没有需要你处理的会话" : "所有会话都已移除或收起, 在 已移除 里可以恢复"}
            </p>
          )}
        </>
      )}
    </section>
  );
}
