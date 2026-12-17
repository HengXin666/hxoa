// One session's page: where it sits (workspace, connection, sibling sessions), its plan (issue diagram, versions, plan against actual) or its step flow when it declared none, open reasons, its issues and pull requests, last checkpoint, now, files and the raw op stream; leaving it counts as having looked.
import * as React from "react";
import type { CSSProperties } from "react";
import { ChevronRight, EyeOff, FolderGit2, KeyRound, RotateCcw } from "lucide-react";
import { Sparkline } from "@hx/ui/data";
import { Card } from "@hx/ui/ui/card";
import { Empty, EmptyDescription, EmptyTitle } from "@hx/ui/ui/empty";
import type { AgentActivity, Remote } from "@/lib/api";
import { hrefOf } from "@/lib/routes";
import { cn } from "@/lib/utils";
import { LaneTitle, LastErr, NewSince } from "./LaneHead";
import AttentionList, { attentionRows } from "./AttentionList";
import CkptLine from "./CkptLine";
import FileChips from "./FileChips";
import LinkChips from "./LinkChips";
import RepoChip from "./RepoChip";
import NowDoing from "./NowDoing";
import { LiveBadge } from "./LiveBadge";
import { Arch, NoPlan, Pending, PlanSteps, Versions } from "./PlanView";
import StepFlow from "./StepFlow";
import { defaultStep, stepTitle } from "./steps";
import Timeline from "./Timeline";
import { laneHref, useScroll, type Seen } from "./model";
import { live, LIVE, PSTACK, sessName, shown, visible } from "./tree";
import { whyOf } from "./monitor";
import { agentHue } from "./ops";
import { hm } from "./time";

function Section({ title, children }: { title?: string; children: React.ReactNode }) {
  return (
    <Card className="gap-3 px-4 py-3.5">
      {title && <h2 className="text-xs font-medium text-muted-foreground">{title}</h2>}
      {children}
    </Card>
  );
}

/** 实时活动 › workspace › connection › session; every crumb but the last goes back to the overview, keeping its filter. */
function Crumbs({ a, need }: { a?: AgentActivity; need: boolean }) {
  const home = hrefOf({ kind: "activity", need: need || undefined });
  const sep = <ChevronRight className="size-3.5 shrink-0 opacity-50" />;
  return (
    <nav aria-label="位置" className="flex min-w-0 items-center gap-1 text-sm text-muted-foreground">
      <a href={home} className="hover:text-foreground">
        实时活动
      </a>
      {a && (
        <>
          {sep}
          <a href={home} className="truncate hover:text-foreground" title={a.root}>
            {a.space || a.ws}
          </a>
          {sep}
          <a href={home} className="truncate hover:text-foreground" title={`令牌 ${a.tok}`}>
            {a.label}
          </a>
          {sep}
          <span className="truncate font-medium text-foreground">{sessName(a)}</span>
        </>
      )}
    </nav>
  );
}

/** The other sessions on the same connection, to switch without going back. */
function Siblings({ a, agents, seen, now, need }: { a: AgentActivity; agents: AgentActivity[]; seen: Record<string, Seen>; now: number; need: boolean }) {
  const key = (x: AgentActivity) => `${x.session ?? ""}\u0000${x.agent}`;
  const sib = agents.filter((x) => x.tok === a.tok && (x.space || x.ws) === (a.space || a.ws)).sort((x, y) => key(x).localeCompare(key(y)));
  if (sib.length < 2) return null;
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-1.5">
      <span className="mr-1 text-xs text-muted-foreground">同连接的会话</span>
      {sib.map((x) => {
        const L = LIVE[live(x, seen[x.id], now)];
        const steps = (x.steps ?? []).filter(shown);
        const cur = steps.find((s) => s.state === "current" || s.state === "blocked");
        const me = x.id === a.id;
        return (
          <a
            key={x.id}
            href={laneHref(x.id, undefined, need)}
            aria-current={me ? "page" : undefined}
            title={`${L.label} · ${cur ? stepTitle(cur) : "没有进行中的项"}`}
            className={cn(
              "inline-flex max-w-64 min-w-0 items-center gap-1.5 rounded-md border px-2 py-1 text-xs",
              me ? "border-foreground/40 bg-muted font-medium" : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
            )}
          >
            <span className={cn("size-2 shrink-0 rounded-full", L.dot)} />
            <span className="shrink-0 font-mono text-[11px]">{sessName(x)}</span>
            {cur && <span className="min-w-0 truncate">{stepTitle(cur)}</span>}
          </a>
        );
      })}
    </div>
  );
}

export default function AgentDetail({
  id,
  agents,
  loaded,
  now,
  seen,
  onSeen,
  step,
  need,
  onStep,
  onRestore,
  remotes,
}: {
  id: string;
  agents: AgentActivity[];
  loaded: boolean;
  now: number;
  seen: Record<string, Seen>;
  onSeen: (a: AgentActivity) => void;
  step?: number;
  need: boolean;
  onStep: (i: number) => void;
  onRestore: (a: AgentActivity) => void;
  remotes?: Record<string, Remote[]>;
}) {
  const a = agents.find((x) => x.id === id);
  useScroll("detail", true);
  // what was seen before this visit, so the marks stay while the page is open
  const [before] = React.useState(() => seen[id]);
  const latest = React.useRef(a);
  latest.current = a;
  React.useEffect(
    () => () => {
      if (latest.current) onSeen(latest.current);
    },
    [onSeen],
  );

  const back = <Crumbs a={a} need={need} />;
  if (!a) {
    return (
      <section className="grid gap-4">
        {back}
        {loaded && (
          <Empty>
            <EmptyTitle>这个 Agent 不在实时活动里了</EmptyTitle>
            <EmptyDescription>没有在跑的命令且 48 小时没有操作的 Agent 会被回收; 它的记录还在观测页</EmptyDescription>
          </Empty>
        )}
      </section>
    );
  }

  return (
    <section className="grid gap-4" style={{ "--agent": `oklch(0.66 0.15 ${agentHue(a.id)})` } as CSSProperties}>
      {back}
      <header className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <span aria-hidden className="h-6 w-1 rounded-full bg-[var(--agent)]" />
        <h1 className="text-xl font-semibold">
          <LaneTitle a={a} />
        </h1>
        <LiveBadge live={live(a, before, now)} />
        <NewSince a={a} seen={before} />
        <span className="ml-auto inline-flex items-center gap-3 text-xs text-muted-foreground">
          <RepoChip remotes={remotes?.[a.space || a.ws]} />
          {a.ws !== (a.space || a.ws) && (
            <span className="inline-flex items-center gap-1" title="最后一次请求在 home 库">
              <FolderGit2 className="size-3.5" />
              {a.ws}
            </span>
          )}
          {a.branch && <span className="font-mono">{a.branch}</span>}
          <span className="inline-flex items-center gap-1" title={`令牌 ${a.tok}`}>
            <KeyRound className="size-3.5" />
            {a.label} {a.client ? `v${a.client}` : ""} {a.pstack ? `· pstack ${PSTACK[a.pstack] ?? a.pstack}` : ""}
          </span>
          <span>{hm(a.started)} 开始</span>
        </span>
      </header>

      {!visible(a) && (
        <div className="flex items-center gap-2 rounded-lg border border-dashed px-3 py-2 text-xs text-muted-foreground">
          <EyeOff className="size-3.5" />
          <span>这个会话不在总览里: {whyOf(a)}; 有新动作会自动回到总览</span>
          <button
            type="button"
            onClick={() => onRestore(a)}
            className="ml-auto inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-foreground hover:bg-muted"
          >
            <RotateCcw className="size-3.5" />
            恢复监控
          </button>
        </div>
      )}

      <Siblings a={a} agents={agents} seen={seen} now={now} need={need} />

      <AttentionList rows={attentionRows([a], { [a.id]: before } as Record<string, Seen>)} now={now} />

      {a.spec ? (
        <>
          <Pending spec={a.spec} />
          <Section>
            <Arch spec={a.spec} links={a.links} />
          </Section>
          <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,17rem)_minmax(0,1fr)]">
            <Section title={`计划版本 · ${a.spec.revs.length} 次`}>
              <Versions spec={a.spec} />
            </Section>
            <Section title="计划 vs 实际">
              <PlanSteps a={a} now={now} step={step ?? defaultStep(a)} onStep={onStep} />
            </Section>
          </div>
        </>
      ) : (
        <>
          <NoPlan />
          <Section>
            <StepFlow a={a} now={now} step={step !== undefined && step >= 0 ? step : defaultStep(a)} onStep={onStep} />
          </Section>
        </>
      )}

      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <div className="grid min-w-0 grid-cols-1 gap-4">
          <Section title="关联的 issue / PR">
            <LinkChips links={a.links} />
          </Section>
          <Section title="现在">
            <NowDoing a={a} now={now} />
            <LastErr a={a} now={now} />
          </Section>
          <Section title="最后一个检查点">
            {a.ckpt ? <CkptLine ckpt={a.ckpt} now={now} /> : <p className="text-xs text-muted-foreground">还没有检查点</p>}
          </Section>
          <Section title={a.files.length ? undefined : "改过的文件"}>
            {a.files.length ? <FileChips files={a.files} /> : <p className="text-xs text-muted-foreground">还没有改文件</p>}
            {a.repos.length > 0 && <p className="font-mono text-[11px] text-muted-foreground">{a.repos.join("  ")}</p>}
          </Section>
        </div>
        <Section title="原始操作流">
          <div className="flex items-center gap-3 text-[11px] text-muted-foreground">
            <span className="shrink-0 tabular-nums">近 30 分钟 {a.spark.reduce((t, v) => t + v, 0)} 次操作</span>
            <div className="min-w-0 flex-1">
              <Sparkline values={a.spark} height={24} color="var(--agent)" />
            </div>
          </div>
          <Timeline recent={a.recent} seenAt={before?.at ?? 0} peek={40} />
        </Section>
      </div>
    </section>
  );
}
