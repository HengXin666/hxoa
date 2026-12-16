// One agent's page: its plan (issue diagram, versions, plan against actual) or its step flow when it declared none, open reasons, its issues and pull requests, last checkpoint, now, files and the raw op stream; leaving it counts as having looked.
import * as React from "react";
import type { CSSProperties } from "react";
import { ArrowLeft, FolderGit2, KeyRound } from "lucide-react";
import { Sparkline } from "@hx/ui/data";
import { Button } from "@hx/ui/ui/button";
import { Card } from "@hx/ui/ui/card";
import { Empty, EmptyDescription, EmptyTitle } from "@hx/ui/ui/empty";
import type { AgentActivity } from "@/lib/api";
import { hrefOf } from "@/lib/routes";
import { LaneTitle, LastErr, NewSince } from "./LaneHead";
import AttentionList, { attentionRows } from "./AttentionList";
import CkptLine from "./CkptLine";
import FileChips from "./FileChips";
import LinkChips from "./LinkChips";
import NowDoing from "./NowDoing";
import { StatusBadge } from "./StatusDot";
import { Arch, NoPlan, Pending, PlanSteps, Versions } from "./PlanView";
import StepFlow from "./StepFlow";
import { defaultStep } from "./steps";
import Timeline from "./Timeline";
import { status, useScroll, type Seen } from "./model";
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

export default function AgentDetail({
  id,
  agents,
  loaded,
  now,
  seen,
  onSeen,
  step,
  onStep,
}: {
  id: string;
  agents: AgentActivity[];
  loaded: boolean;
  now: number;
  seen: Record<string, Seen>;
  onSeen: (a: AgentActivity) => void;
  step?: number;
  onStep: (i: number) => void;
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

  const back = (
    <Button variant="ghost" size="sm" asChild className="-ml-2 w-fit text-muted-foreground">
      <a href={hrefOf({ kind: "activity" })}>
        <ArrowLeft />
        实时活动
      </a>
    </Button>
  );
  if (!a) {
    return (
      <section className="grid gap-4">
        {back}
        {loaded && (
          <Empty>
            <EmptyTitle>这个 Agent 不在实时活动里了</EmptyTitle>
            <EmptyDescription>没有在跑的命令且 2 小时没有操作的 Agent 会被回收; 它的记录还在观测页</EmptyDescription>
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
        <StatusBadge status={status(a)} />
        <NewSince a={a} seen={before} />
        <span className="ml-auto inline-flex items-center gap-3 text-xs text-muted-foreground">
          <span className="inline-flex items-center gap-1">
            <FolderGit2 className="size-3.5" />
            {a.ws}
          </span>
          <span className="inline-flex items-center gap-1" title={`令牌 ${a.tok}`}>
            <KeyRound className="size-3.5" />
            {a.label}
          </span>
          <span>{hm(a.started)} 开始</span>
        </span>
      </header>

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
