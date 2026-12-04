// pstack 统计: where every session is in the pstack state machine now, plus aggregate counts.
import * as React from "react";
import { AlertTriangle, BookOpen, GitBranch } from "lucide-react";
import { cn } from "@/lib/utils";
import { clock, type FlowStep, type Session } from "@/components/observe/model";
import { LiveDiagram } from "./LiveDiagram";
import { FLAGS, IDX, LABEL, STAGES } from "./stages";

function stepTitle(s: FlowStep) {
  const d = s.detail?.length ? "\n" + s.detail.join("\n") : "";
  return `${LABEL[s.stage]} ${clock(s.start)}${s.end !== s.start ? " - " + clock(s.end) : ""}, ${s.n} 次${s.fail ? `, 失败 ${s.fail}` : ""}${d}`;
}

export function Strip({ steps }: { steps: FlowStep[] }) {
  const dur = steps.map((s, i) => {
    const next = steps[i + 1]?.start ?? s.end;
    return Math.max(1, (new Date(next).getTime() - new Date(s.start).getTime()) / 1000);
  });
  const total = dur.reduce((a, b) => a + b, 0);
  return (
    <div className="flex h-1.5 w-full gap-0.5 overflow-hidden rounded-full">
      {steps.map((s, i) => (
        <div
          key={i}
          title={stepTitle(s)}
          style={{ flexGrow: Math.max(dur[i] / total, 0.02) }}
          className={cn("min-w-2.5 basis-0", STAGES[IDX[s.stage]].bar, "opacity-70 hover:opacity-100")}
        />
      ))}
    </div>
  );
}

function Rank({ items, empty }: { items: [string, number][]; empty: string }) {
  if (!items.length) return <p className="text-muted-foreground text-sm">{empty}</p>;
  const max = items[0][1];
  return (
    <div className="grid gap-1.5">
      {items.map(([k, n]) => (
        <div key={k} className="grid grid-cols-[9rem_1fr_2rem] items-center gap-2 text-sm">
          <span className="truncate" title={k}>
            {k}
          </span>
          <div className="bg-muted h-2 rounded-full">
            <div className="bg-primary/70 h-2 rounded-full" style={{ width: `${(n / max) * 100}%` }} />
          </div>
          <span className="text-muted-foreground text-right tabular-nums">{n}</span>
        </div>
      ))}
    </div>
  );
}

function count<T>(list: T[], key: (t: T) => string[]): [string, number][] {
  const m: Record<string, number> = {};
  for (const t of list) for (const k of key(t)) m[k] = (m[k] ?? 0) + 1;
  return Object.entries(m).sort((a, b) => b[1] - a[1]);
}

const PICK_KEY = "hxoa.pstack.pick";

// usePick keeps the picked sessions across polls and reloads, forgetting sessions that are gone.
function usePick(all: Session[]): [Set<string>, (p: Set<string>) => void] {
  const [pick, setPick] = React.useState<Set<string>>(() => {
    try {
      return new Set(JSON.parse(localStorage.getItem(PICK_KEY) ?? "[]") as string[]);
    } catch {
      return new Set();
    }
  });
  const ids = new Set(all.map((s) => s.id));
  const live = new Set([...pick].filter((id) => ids.has(id)));
  const set = (p: Set<string>) => {
    setPick(p);
    localStorage.setItem(PICK_KEY, JSON.stringify([...p]));
  };
  return [all.length ? live : pick, set];
}

export function FlowStats({ sessions }: { sessions: Session[] }) {
  const every = sessions.filter((s) => s.flow || (s.counts.write ?? 0) > 0);
  const [pick, setPick] = usePick(every);
  const ss = pick.size ? every.filter((s) => pick.has(s.id)) : every;
  const writers = ss.filter((s) => (s.counts.write ?? 0) > 0);
  const inPstack = writers.filter((s) => s.flow?.steps.some((x) => x.stage === "entry") && !s.flow.flags?.includes("build_before_entry")).length;
  const playbooks = count(ss, (s) => [...new Set((s.flow?.steps ?? []).filter((x) => x.stage === "playbook").flatMap((x) => x.detail ?? []))]);
  const skills = count(ss, (s) => [
    ...new Set((s.flow?.steps ?? []).filter((x) => x.stage === "design").flatMap((x) => (x.detail ?? []).filter((d) => !d.startsWith("ckpt")))),
  ]);
  const flags = count(ss, (s) => (s.flow ? (s.flow.flags ?? []) : ["build_before_entry"]));

  return (
    <div className="grid gap-4">
      <div className="bg-card rounded-xl border p-4">
        <div className="mb-1 flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">状态图</h2>
          <span className="text-muted-foreground text-xs">
            每种颜色是一个会话最近一次任务走过的路, 圆点是它现在的位置 · 上方弧 = 跳步, 下方弧 = 返工 ·{" "}
            {writers.length ? `${inPstack} / ${writers.length} 个${pick.size ? "选中的" : ""}写入会话先进了 pstack 再动手` : "还没有写入会话"}
          </span>
        </div>
        <LiveDiagram sessions={every} pick={pick} onPick={setPick} />
      </div>
      <div className="grid gap-4 md:grid-cols-3">
        <div className="bg-card rounded-xl border p-4">
          <h2 className="mb-3 flex items-center gap-1.5 text-sm font-semibold">
            <BookOpen className="size-4" /> playbook
          </h2>
          <Rank items={playbooks} empty="还没有会话打开 playbook" />
        </div>
        <div className="bg-card rounded-xl border p-4">
          <h2 className="mb-3 flex items-center gap-1.5 text-sm font-semibold">
            <GitBranch className="size-4" /> 设计阶段用的 skill
          </h2>
          <Rank items={skills.slice(0, 10)} empty="还没有" />
        </div>
        <div className="bg-card rounded-xl border p-4">
          <h2 className="mb-3 flex items-center gap-1.5 text-sm font-semibold">
            <AlertTriangle className="size-4" /> 偏离
          </h2>
          <Rank items={flags.map(([k, n]) => [FLAGS[k] ?? k, n])} empty="没有偏离" />
        </div>
      </div>
    </div>
  );
}
