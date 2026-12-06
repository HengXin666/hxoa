// 「实时活动」: every connected agent grouped by workspace and token, with the parallel timeline on top.
import * as React from "react";
import { BookOpen, FolderGit2, KeyRound, Radio, WifiOff } from "lucide-react";
import type { AgentActivity } from "@/lib/api";
import AgentLane from "./AgentLane";
import EmptyState from "./EmptyState";
import SummaryStrip from "./SummaryStrip";
import { useActivity, useNow } from "./useActivity";

type Group = { ws: string; home: boolean; toks: { tok: string; label: string; agents: AgentActivity[] }[] };

/** Groups by workspace, then token, keeping the server's order (working first, then latest) inside each. */
function group(agents: AgentActivity[]): Group[] {
  const out: Group[] = [];
  for (const a of agents) {
    let g = out.find((x) => x.ws === a.ws);
    if (!g) out.push((g = { ws: a.ws, home: a.home, toks: [] }));
    let t = g.toks.find((x) => x.tok === a.tok);
    if (!t) g.toks.push((t = { tok: a.tok, label: a.label, agents: [] }));
    t.agents.push(a);
  }
  return out;
}

/** Rough card height, so cards can go to the shorter column and a short card leaves no hole mid-page. */
function estimate(a: AgentActivity): number {
  return 300 + (a.plan ? 40 + 23 * a.plan.steps.length : 0) + 24 * Math.ceil(Math.min(a.files.length, 7) / 2) + (a.ckpt ? 30 : 0);
}

function columns(agents: AgentActivity[], n: number): AgentActivity[][] {
  const cols = Array.from({ length: n }, () => ({ h: 0, items: [] as AgentActivity[] }));
  for (const a of agents) {
    const c = cols.reduce((x, y) => (y.h < x.h ? y : x));
    c.items.push(a);
    c.h += estimate(a);
  }
  return cols.map((c) => c.items);
}

function useWide() {
  const q = "(min-width: 80rem)";
  const [wide, setWide] = React.useState(() => matchMedia(q).matches);
  React.useEffect(() => {
    const m = matchMedia(q);
    const on = () => setWide(m.matches);
    m.addEventListener("change", on);
    return () => m.removeEventListener("change", on);
  }, []);
  return wide;
}

export default function ActivityView({ onLogin }: { onLogin?: () => void }) {
  const { data, error, skew } = useActivity(onLogin);
  const now = useNow(skew);
  const agents = data?.agents ?? [];
  const groups = group(agents);
  const live = agents.some((a) => a.state === "working");
  const wide = useWide();

  return (
    <section className="grid grid-cols-1 gap-5">
      <div className="flex flex-wrap items-end gap-x-3 gap-y-1">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold">实时活动</h1>
          <p className="text-muted-foreground mt-1 text-sm">连着工作区的每个 Agent 正在干什么, 谁和谁在并行</p>
        </div>
        <span className="text-muted-foreground ml-auto inline-flex items-center gap-1.5 pb-0.5 text-xs">
          {error ? (
            <>
              <WifiOff className="size-3.5 text-destructive" />
              <span className="text-destructive">取不到活动: {error}</span>
            </>
          ) : (
            <>
              <Radio className={live ? "text-success size-3.5" : "size-3.5"} />每 2 秒刷新, 切到后台暂停
            </>
          )}
        </span>
      </div>

      {!data && !error && <div className="bg-muted/60 h-40 rounded-xl motion-safe:animate-pulse" />}
      {data && agents.length === 0 && <EmptyState />}
      {agents.length > 0 && <SummaryStrip agents={agents} now={now} />}

      {groups.map((g) => (
        <section key={g.ws} className="min-w-0 space-y-3">
          <div className="flex items-center gap-2">
            {g.home ? <BookOpen className="size-4 text-muted-foreground" /> : <FolderGit2 className="size-4 text-muted-foreground" />}
            <h2 className="truncate text-sm font-semibold">{g.ws}</h2>
            {g.home && <span className="rounded-full border px-1.5 text-[10px] text-muted-foreground">home 库</span>}
            <span className="h-px flex-1 bg-border" />
            {g.toks.map((t) => (
              <span key={t.tok} className="text-muted-foreground inline-flex shrink-0 items-center gap-1 text-[11px]" title={`令牌 ${t.tok}`}>
                <KeyRound className="size-3" />
                {t.label}
                <span className="tabular-nums">{t.agents.length}</span>
              </span>
            ))}
          </div>
          <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-2">
            {columns(
              g.toks.flatMap((t) => t.agents),
              wide ? 2 : 1,
            ).map((col, i) => (
              <div key={i} className="grid min-w-0 gap-3">
                {col.map((a) => (
                  <AgentLane key={a.id} a={a} now={now} />
                ))}
              </div>
            ))}
          </div>
        </section>
      ))}
    </section>
  );
}
