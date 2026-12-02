// pstack 流程页: 按会话画 pstack 状态机走过的节点与转换, 汇总成一张状态图
import * as React from "react";
import { AlertTriangle, BookOpen, GitBranch, Workflow } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { clock, fetchSessions, RANGES, span, when, type FlowStep, type Range, type Session, type Stage } from "@/components/observe/model";

const STAGES: { key: Stage; label: string; hint: string; bar: string; dot: string }[] = [
  { key: "entry", label: "进入", hint: "读了 poteto-mode 的 SKILL.md 或 worker.md", bar: "bg-violet-500", dot: "fill-violet-500" },
  { key: "playbook", label: "选 playbook", hint: "读了 poteto-mode/playbooks/<名>.md", bar: "bg-indigo-500", dot: "fill-indigo-500" },
  { key: "design", label: "设计 / 原则", hint: "读了别的 pstack skill (architect, arena, principle-* ...), 或非 verify 的存档点", bar: "bg-sky-500", dot: "fill-sky-500" },
  { key: "build", label: "实现", hint: "写入文件", bar: "bg-amber-500", dot: "fill-amber-500" },
  { key: "verify", label: "验证", hint: "跑了测试 / 构建 / 类型检查, 或 verify 存档点", bar: "bg-emerald-500", dot: "fill-emerald-500" },
  { key: "commit", label: "提交", hint: "git commit 成功", bar: "bg-teal-600", dot: "fill-teal-600" },
  { key: "ship", label: "推送 / PR", hint: "git push, gh pr create / merge", bar: "bg-primary", dot: "fill-primary" },
];
const IDX: Record<string, number> = Object.fromEntries(STAGES.map((s, i) => [s.key, i]));
IDX.start = -1;
const LABEL: Record<string, string> = Object.fromEntries(STAGES.map((s) => [s.key, s.label]));

const FLAGS: Record<string, string> = {
  build_before_entry: "没进 pstack 就动手",
  no_playbook: "没选 playbook 就动手",
  commit_unverified: "改完没验证就提交",
  unverified_end: "最后的改动没验证",
};

// Aggregate edges and how many sessions reached each stage.
function aggregate(ss: Session[]) {
  const edges: Record<string, number> = {};
  const reach: Record<string, number> = {};
  for (const s of ss) {
    if (!s.flow) continue;
    for (const [k, n] of Object.entries(s.flow.edges)) edges[k] = (edges[k] ?? 0) + n;
    for (const st of new Set(s.flow.steps.map((x) => x.stage))) reach[st] = (reach[st] ?? 0) + 1;
  }
  return { edges, reach, started: Object.entries(edges).filter(([k]) => k.startsWith("start>")).reduce((a, [, n]) => a + n, 0) };
}

const W = 1000, Y = 125, NW = 104, NH = 46;
const xOf = (i: number) => (i < 0 ? 46 : 150 + i * 122);

function Diagram({ ss }: { ss: Session[] }) {
  const { edges, reach, started } = aggregate(ss);
  const max = Math.max(1, ...Object.values(edges));
  const paths = Object.entries(edges).map(([k, n]) => {
    const [a, b] = k.split(">");
    const i = IDX[a], j = IDX[b];
    const w = 1.5 + (5 * n) / max;
    const x1 = xOf(i), x2 = xOf(j);
    const back = j < i;
    const skipVerify = i <= IDX.build && j >= IDX.commit && i >= 0;
    const tone = back ? "stroke-amber-500" : skipVerify ? "stroke-destructive" : "stroke-muted-foreground/60";
    const text = back ? "fill-amber-600 dark:fill-amber-400" : skipVerify ? "fill-destructive" : "fill-muted-foreground";
    let d: string, lx: number, ly: number;
    if (j === i + 1) {
      d = `M ${x1 + (i < 0 ? 18 : NW / 2)} ${Y} L ${x2 - NW / 2 - 6} ${Y}`;
      lx = (x1 + x2) / 2;
      ly = Y - 7;
    } else if (!back) {
      const h = Math.min(30 + 12 * (j - i), 96);
      d = `M ${x1} ${Y - NH / 2} C ${x1} ${Y - NH / 2 - h}, ${x2} ${Y - NH / 2 - h}, ${x2} ${Y - NH / 2 - 6}`;
      lx = (x1 + x2) / 2;
      ly = Y - NH / 2 - h * 0.75 - 4;
    } else {
      const h = 28 + 14 * (i - j);
      d = `M ${x1} ${Y + NH / 2} C ${x1} ${Y + NH / 2 + h}, ${x2} ${Y + NH / 2 + h}, ${x2} ${Y + NH / 2 + 6}`;
      lx = (x1 + x2) / 2;
      ly = Y + NH / 2 + h * 0.75 + 12;
    }
    return { k, d, w, tone, text, lx, ly, n, back, a, b };
  });
  return (
    <svg viewBox={`0 0 ${W} 240`} className="w-full" role="img" aria-label="pstack 状态图">
      <defs>
        <marker id="arr" viewBox="0 0 10 10" refX="6" refY="5" markerWidth="9" markerHeight="9" markerUnits="userSpaceOnUse" orient="auto-start-reverse">
          <path d="M 0 0 L 10 5 L 0 10 z" className="fill-muted-foreground" />
        </marker>
      </defs>
      {paths.map((p) => (
        <g key={p.k}>
          <title>{`${p.a === "start" ? "开始" : LABEL[p.a]} → ${LABEL[p.b]}: ${p.n} 次${p.back ? " (返工)" : ""}`}</title>
          <path d={p.d} fill="none" strokeWidth={p.w} strokeLinecap="round" className={p.tone} markerEnd="url(#arr)" />
          <text x={p.lx} y={p.ly} textAnchor="middle" className={cn("text-[11px] tabular-nums", p.text)}>
            {p.n}
          </text>
        </g>
      ))}
      <g>
        <circle cx={xOf(-1)} cy={Y} r={16} className="fill-muted stroke-border" />
        <text x={xOf(-1)} y={Y + 4} textAnchor="middle" className="fill-muted-foreground text-[11px]">
          开始
        </text>
        <text x={xOf(-1)} y={Y + 32} textAnchor="middle" className="fill-muted-foreground text-[10px] tabular-nums">
          {started} 会话
        </text>
      </g>
      {STAGES.map((s, i) => (
        <g key={s.key}>
          <title>{s.hint}</title>
          <rect x={xOf(i) - NW / 2} y={Y - NH / 2} width={NW} height={NH} rx={10} className="fill-card stroke-border" strokeWidth={1} />
          <circle cx={xOf(i) - NW / 2 + 12} cy={Y - 6} r={4} className={s.dot} />
          <text x={xOf(i) - NW / 2 + 22} y={Y - 2} className="fill-foreground text-[12px] font-medium">
            {s.label}
          </text>
          <text x={xOf(i) - NW / 2 + 12} y={Y + 15} className="fill-muted-foreground text-[10px] tabular-nums">
            {reach[s.key] ?? 0} 个会话到过
          </text>
        </g>
      ))}
    </svg>
  );
}

function stepTitle(s: FlowStep) {
  const d = s.detail?.length ? "\n" + s.detail.join("\n") : "";
  return `${LABEL[s.stage]} ${clock(s.start)}${s.end !== s.start ? " - " + clock(s.end) : ""}, ${s.n} 次${s.fail ? `, 失败 ${s.fail}` : ""}${d}`;
}

function Strip({ steps }: { steps: FlowStep[] }) {
  const dur = steps.map((s, i) => {
    const next = steps[i + 1]?.start ?? s.end;
    return Math.max(1, (new Date(next).getTime() - new Date(s.start).getTime()) / 1000);
  });
  const total = dur.reduce((a, b) => a + b, 0);
  return (
    <div className="flex h-5 w-full gap-px overflow-hidden rounded-md">
      {steps.map((s, i) => (
        <div
          key={i}
          title={stepTitle(s)}
          style={{ flexGrow: Math.max(dur[i] / total, 0.02) }}
          className={cn("min-w-2.5 basis-0", STAGES[IDX[s.stage]].bar, "opacity-85 hover:opacity-100")}
        />
      ))}
    </div>
  );
}

function Path({ steps }: { steps: FlowStep[] }) {
  return (
    <div className="text-muted-foreground flex flex-wrap items-center gap-1 text-xs">
      {steps.map((s, i) => (
        <React.Fragment key={i}>
          {i > 0 && <span className={cn(IDX[s.stage] < IDX[steps[i - 1].stage] && "text-amber-600 dark:text-amber-400")}>→</span>}
          <span title={stepTitle(s)} className="text-foreground/80">
            {LABEL[s.stage]}
            {s.stage === "playbook" && s.detail?.length ? ` (${s.detail.join(", ")})` : ""}
          </span>
        </React.Fragment>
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

export function FlowView({
  range,
  agent,
  onRange,
  onAgent,
  onOpen,
}: {
  range: Range;
  agent: string;
  onRange: (r: Range) => void;
  onAgent: (a: string) => void;
  onOpen: (id: string) => void;
}) {
  const [data, setData] = React.useState<{ dir: string; sessions: Session[] } | null>(null);
  const [err, setErr] = React.useState("");
  React.useEffect(() => {
    let live = true;
    const load = () =>
      fetchSessions(range)
        .then((d) => live && (setData(d), setErr("")))
        .catch((e) => live && setErr(String(e)));
    load();
    const t = setInterval(load, 20000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [range]);

  const all = (data?.sessions ?? []).filter((s) => s.flow || (s.counts.write ?? 0) > 0);
  const agents = [...new Set(all.map((s) => s.label))].sort();
  const ss = all.filter((s) => !agent || s.label === agent);
  const writers = ss.filter((s) => (s.counts.write ?? 0) > 0);
  const inPstack = writers.filter((s) => s.flow?.steps.some((x) => x.stage === "entry") && !s.flow.flags?.includes("build_before_entry")).length;
  const playbooks = count(ss, (s) => [...new Set((s.flow?.steps ?? []).filter((x) => x.stage === "playbook").flatMap((x) => x.detail ?? []))]);
  const skills = count(ss, (s) => [...new Set((s.flow?.steps ?? []).filter((x) => x.stage === "design").flatMap((x) => (x.detail ?? []).filter((d) => !d.startsWith("ckpt"))))]);
  const flags = count(ss, (s) => (s.flow ? s.flow.flags ?? [] : ["build_before_entry"]));

  return (
    <section className="grid gap-5">
      <div className="flex flex-wrap items-end gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold">
            <Workflow className="size-5" /> pstack 流程
          </h1>
          <p className="text-muted-foreground mt-1 text-sm">每个会话在 pstack 状态机里走过的节点与转换, 从观测日志推出来, 只记录不拦截</p>
        </div>
        <div className="bg-muted ml-auto flex rounded-lg p-0.5 text-sm">
          {(Object.keys(RANGES) as Range[]).map((r) => (
            <button key={r} onClick={() => onRange(r)} className={cn("cursor-pointer rounded-md px-3 py-1", r === range ? "bg-background font-medium shadow-xs" : "text-muted-foreground")}>
              {RANGES[r]}
            </button>
          ))}
        </div>
      </div>

      {agents.length > 1 && (
        <div className="flex flex-wrap gap-1.5">
          {["", ...agents].map((a) => (
            <button
              key={a || "all"}
              onClick={() => onAgent(a)}
              className={cn("cursor-pointer rounded-full border px-3 py-0.5 text-xs", a === agent ? "bg-primary text-primary-foreground border-primary" : "hover:bg-accent")}
            >
              {a || "全部身份"}
            </button>
          ))}
        </div>
      )}

      {err && <p className="text-destructive text-sm">{err}</p>}

      <div className="bg-card rounded-xl border p-4">
        <div className="mb-1 flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">状态图</h2>
          <span className="text-muted-foreground text-xs">
            {writers.length ? `${inPstack} / ${writers.length} 个写入会话先进了 pstack 再动手` : "还没有写入会话"} · 线粗 = 转换次数, 上方弧 = 跳步, 红 = 跳过验证, 下方黄弧 = 返工
          </span>
        </div>
        <Diagram ss={ss} />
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

      <div className="grid gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">会话</h2>
          <div className="text-muted-foreground flex flex-wrap gap-x-3 gap-y-1 text-xs">
            {STAGES.map((s) => (
              <span key={s.key} className="flex items-center gap-1" title={s.hint}>
                <span className={cn("size-2.5 rounded-sm", s.bar)} />
                {s.label}
              </span>
            ))}
          </div>
        </div>
        {ss.length ? (
          <div className="bg-card divide-y rounded-xl border">
            {ss.map((s) => (
              <button key={s.id} onClick={() => onOpen(s.id)} className="hover:bg-accent/50 grid w-full cursor-pointer gap-1.5 px-4 py-3 text-left">
                <div className="flex flex-wrap items-center gap-2 text-sm">
                  <span className="font-medium">{s.label}</span>
                  <span className="text-muted-foreground text-xs">
                    {when(s.start)} · {span(s.start, s.end)} · {s.workspaces.join(", ")}
                  </span>
                  <span className="ml-auto flex flex-wrap gap-1">
                    {(s.flow ? s.flow.flags ?? [] : ["build_before_entry"]).map((f) => (
                      <Badge key={f} variant={f === "build_before_entry" || f === "commit_unverified" ? "destructive" : "outline"}>
                        {FLAGS[f] ?? f}
                      </Badge>
                    ))}
                  </span>
                </div>
                {s.flow ? (
                  <>
                    <Strip steps={s.flow.steps} />
                    <Path steps={s.flow.steps} />
                  </>
                ) : (
                  <p className="text-muted-foreground text-xs">有 {s.counts.write} 次写入, 没有任何 pstack 步骤</p>
                )}
              </button>
            ))}
          </div>
        ) : (
          <p className="bg-card text-muted-foreground rounded-xl border px-4 py-6 text-center text-sm">这段时间没有会话走过 pstack 或写过文件</p>
        )}
      </div>
    </section>
  );
}
