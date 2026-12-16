// A lane's structured plan: the issue diagram and arch note, its versions with what each user input changed, and each item planned against actual.
import * as React from "react";
import { Ban, Check, ChevronDown, CircleDashed, Hand, ImageOff, MessageSquare, MessageSquareWarning, TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";
import type { ActLink, ActSpec, ActStep, AgentActivity, Drift, PlanRev } from "@/lib/api";
import LinkChips, { LinkChip } from "./LinkChips";
import { elapsed, PHASE } from "./phases";
import { stepDur, stepFails, stepTitle } from "./steps";
import { hm } from "./time";

export const DRIFT: Record<Drift, string> = { slow: "比其他项慢很多", off_files: "写了计划外的文件", unplanned: "没挂到计划项" };

/** The lane link the plan's issue names: "#45", "owner/name#45" or the issue URL. */
export function specIssue(spec: ActSpec, links: ActLink[]): ActLink | undefined {
  const m = spec.issue.match(/^(?:([\w.-]+\/[\w.-]+))?#(\d+)$/) ?? spec.issue.match(/github\.com\/([\w.-]+\/[\w.-]+)\/issues\/(\d+)/);
  if (!m) return undefined;
  return links.find((l) => l.num === Number(m[2]) && (!m[1] || l.repo === m[1]));
}

export function Pending({ spec }: { spec: ActSpec }) {
  if (!spec.pending) return null;
  return (
    <div className="flex items-start gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-sm">
      <MessageSquareWarning className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
      <span className="min-w-0">
        有一条用户输入还没修订计划: <span className="font-medium">「{spec.pending}」</span>
        <span className="block text-xs text-muted-foreground">强制模式下, 新客户端在修订前写不进文件</span>
      </span>
    </div>
  );
}

/** The issue's SVG through hxoad's cached proxy, next to the arch note. */
export function Arch({ spec, links }: { spec: ActSpec; links: ActLink[] }) {
  const l = specIssue(spec, links);
  const [broken, setBroken] = React.useState(false);
  return (
    <div className="grid gap-4 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
      <figure className="flex min-h-48 min-w-0 items-center justify-center overflow-hidden rounded-lg border bg-white p-2">
        {l?.diagram && !broken ? (
          <a href={l.url} target="_blank" rel="noreferrer" title="在 GitHub 打开 issue">
            <img
              src={"api/activity/diagram?u=" + encodeURIComponent(l.diagram)}
              alt={`#${l.num} 的架构图`}
              className="max-h-[26rem] w-full object-contain"
              onError={() => setBroken(true)}
            />
          </a>
        ) : (
          <figcaption className="flex flex-col items-center gap-1.5 p-6 text-center text-xs text-slate-500">
            <ImageOff className="size-5" />
            {broken ? "架构图取不到 (GitHub 没有回答)" : l ? "这个 issue 里还没有 SVG 图" : `计划引用的 ${spec.issue} 还没出现在这个会话里`}
          </figcaption>
        )}
      </figure>
      <div className="grid min-w-0 content-start gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <h2 className="text-xs font-medium text-muted-foreground">架构</h2>
          {l ? <LinkChip l={l} repo={l.repo} /> : <span className="font-mono text-xs">{spec.issue}</span>}
        </div>
        <p className="text-[13px] leading-relaxed whitespace-pre-line">{spec.arch}</p>
        {links.length > 1 && <LinkChips links={links.filter((x) => x !== l)} empty={false} />}
      </div>
    </div>
  );
}

function Diff({ r }: { r: PlanRev }) {
  if (r.nochange) return <span className="w-fit rounded bg-muted px-1.5 py-px text-[11px] text-muted-foreground">计划不变</span>;
  const chip = (cls: string, text: string, key: string) => (
    <span key={key} className={cn("rounded px-1.5 py-px font-mono text-[11px] ring-1 ring-inset", cls)}>
      {text}
    </span>
  );
  return (
    <span className="flex flex-wrap gap-1">
      {r.added?.map((id) => chip("bg-emerald-500/10 text-emerald-700 ring-emerald-500/30 dark:text-emerald-300", "+" + id, "a" + id))}
      {r.dropped?.map((id) => chip("bg-rose-500/10 text-rose-700 ring-rose-500/30 line-through dark:text-rose-300", "−" + id, "d" + id))}
      {r.changed?.map((c) => chip("bg-amber-500/10 text-amber-700 ring-amber-500/30 dark:text-amber-300", "~" + c, "c" + c))}
      {r.moved && chip("bg-sky-500/10 text-sky-700 ring-sky-500/30 dark:text-sky-300", "顺序调整", "m")}
    </span>
  );
}

/** v1 → vN, oldest first: the user input that triggered each, why, and what changed. */
export function Versions({ spec }: { spec: ActSpec }) {
  return (
    <ol className="grid gap-0">
      {spec.revs.map((r, i) => {
        const head = r.v === spec.v;
        return (
          <li key={r.v} className="relative grid grid-cols-[1.75rem_minmax(0,1fr)] gap-x-2 pb-3 last:pb-0">
            {i < spec.revs.length - 1 && <span aria-hidden className="absolute top-7 bottom-0 left-[0.8125rem] w-px bg-border" />}
            <span
              className={cn(
                "z-10 flex size-7 items-center justify-center rounded-full font-mono text-[11px] font-semibold ring-2 ring-background",
                head ? "bg-foreground text-background" : "bg-muted text-muted-foreground",
              )}
            >
              v{r.v}
            </span>
            <div className="grid min-w-0 gap-1 pt-1">
              <span className="flex items-baseline gap-2 text-[11px] text-muted-foreground">
                <span className="tabular-nums">{hm(r.at)}</span>
                {head && <span className="font-medium text-foreground">当前</span>}
              </span>
              {r.input ? (
                <span className="flex min-w-0 items-start gap-1.5 text-[13px]">
                  <MessageSquare className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
                  <span className="min-w-0">「{r.input}」</span>
                </span>
              ) : (
                <span className="text-[13px] text-muted-foreground">{i === 0 ? "首次声明" : "没有记录触发的输入"}</span>
              )}
              {r.reason && <span className="text-xs text-muted-foreground">原因: {r.reason}</span>}
              {i > 0 && <Diff r={r} />}
            </div>
          </li>
        );
      })}
    </ol>
  );
}

function Mark({ s, i }: { s: ActStep; i: number }) {
  const base = "z-10 flex size-6 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold ring-2 ring-background";
  if (s.state === "done") return <span className={cn(base, "bg-emerald-500 text-white")}>{<Check className="size-3.5" />}</span>;
  if (s.state === "blocked") return <span className={cn(base, PHASE.blocked.fill, "text-white")}>{<Hand className="size-3.5" />}</span>;
  if (s.state === "dropped") return <span className={cn(base, "bg-muted text-muted-foreground")}>{<Ban className="size-3.5" />}</span>;
  if (s.src === "loose") return <span className={cn(base, "bg-amber-500 text-white")}>{<TriangleAlert className="size-3.5" />}</span>;
  if (s.state === "current") return <span className={cn(base, s.phase ? PHASE[s.phase].fill : "bg-sky-500", "text-white")}>{i + 1}</span>;
  return <span className={cn(base, "border-2 border-dashed border-muted-foreground/40 bg-background text-muted-foreground")}>{i + 1}</span>;
}

function List({ title, items, warn }: { title: string; items: { v: string; n?: number; fail?: number; off?: boolean }[]; warn?: string }) {
  if (!items.length) return null;
  return (
    <div className="grid min-w-0 gap-0.5">
      <span className="text-[11px] text-muted-foreground">
        {title}
        {warn && <span className="text-amber-700 dark:text-amber-300"> · {warn}</span>}
      </span>
      <ul className="grid gap-px">
        {items.map((x) => (
          <li key={x.v} className={cn("flex min-w-0 items-baseline gap-2 font-mono text-[11px]", x.off && "text-amber-700 dark:text-amber-300")}>
            <span className="min-w-0 flex-1 truncate" title={x.v}>
              {x.v}
            </span>
            {x.off && <span className="shrink-0 font-sans">计划外</span>}
            {!!x.fail && <span className="shrink-0 text-destructive">✗{x.fail}</span>}
            {x.n !== undefined && x.n > 1 && <span className="shrink-0 text-muted-foreground tabular-nums">×{x.n}</span>}
          </li>
        ))}
      </ul>
    </div>
  );
}

const CMD_SHOWN = 5;

/** What the item actually consumed, next to what was planned. */
function Actual({ s, now }: { s: ActStep; now: number }) {
  const top = s.stats?.top ?? {};
  const n = s.stats?.n ?? {};
  const off = new Set(s.off ?? []);
  const checks = [...(top.test ?? []), ...(top.build ?? [])];
  if (s.state === "pending") return <p className="text-xs text-muted-foreground">还没开始</p>;
  return (
    <div className="grid min-w-0 gap-2">
      <span className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-muted-foreground tabular-nums">
        {s.start && s.src !== "loose" && (
          <span>
            {hm(s.start)}–{s.state === "current" || !s.end ? "现在" : hm(s.end)} ·{" "}
            <span className="font-semibold text-foreground">{elapsed(stepDur(s, now))}</span>
          </span>
        )}
        <span>读 {n.read ?? 0}</span>
        <span>写 {top.write?.length ?? n.write ?? 0}</span>
        <span>命令 {n.cmd ?? 0}</span>
        {!!n.rework && <span className="text-orange-700 dark:text-orange-300">返工 {n.rework}</span>}
      </span>
      {s.note && <p className="border-l-2 pl-2 text-xs">{s.note}</p>}
      <List title="写的文件" items={(top.write ?? []).map((x) => ({ ...x, off: off.has(x.v) }))} warn={off.size ? `${off.size} 个在计划外` : undefined} />
      <List title="测试 / 构建" items={checks} />
      <List title="命令" items={(top.cmd ?? []).slice(0, CMD_SHOWN)} />
      {!s.stats && <p className="text-xs text-muted-foreground">这一项没有记到读写或命令</p>}
    </div>
  );
}

function Planned({ s }: { s: ActStep }) {
  const p = s.plan;
  if (!p) return <p className="text-xs text-muted-foreground">不在计划里: 计划项之外的读写和命令都算在这里</p>;
  return (
    <div className="grid min-w-0 content-start gap-2 text-xs">
      <p className="text-[13px] leading-snug">{p.how}</p>
      {p.files && p.files.length > 0 && (
        <span className="flex flex-wrap gap-1">
          {p.files.map((f) => (
            <span key={f} className="rounded bg-muted px-1.5 py-px font-mono text-[11px]">
              {f}
            </span>
          ))}
        </span>
      )}
      <span className="flex items-start gap-1.5 text-muted-foreground">
        <Check className="mt-px size-3.5 shrink-0" />
        <span className="min-w-0">完成标准: {p.check}</span>
      </span>
    </div>
  );
}

function Item({ s, i, last, now, open, onOpen }: { s: ActStep; i: number; last: boolean; now: number; open: boolean; onOpen: () => void }) {
  const fails = stepFails(s);
  const dropped = s.state === "dropped";
  return (
    <li className="relative grid grid-cols-[1.5rem_minmax(0,1fr)] gap-x-2.5 pb-2 last:pb-0">
      {!last && <span aria-hidden className={cn("absolute top-6 bottom-0 left-[0.6875rem] w-0.5", s.state === "done" ? "bg-emerald-500/50" : "bg-border")} />}
      <Mark s={s} i={i} />
      <div className={cn("min-w-0 rounded-lg border", open ? "bg-muted/30" : "border-transparent", dropped && "opacity-60")}>
        <button onClick={onOpen} className="flex w-full min-w-0 flex-col gap-0.5 rounded-lg px-2.5 py-1 text-left hover:bg-muted/50">
          <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
            <span className={cn("min-w-0 truncate text-sm", s.state === "current" && "font-semibold", dropped && "line-through")}>{stepTitle(s)}</span>
            {s.id && <span className="font-mono text-[11px] text-muted-foreground">{s.id}</span>}
            {!!s.v && s.v > 1 && <span className="rounded bg-emerald-500/10 px-1 text-[10px] text-emerald-700 dark:text-emerald-300">v{s.v} 新增</span>}
            {!!s.cv && !!s.v && s.cv > s.v && !dropped && (
              <span className="rounded bg-amber-500/10 px-1 text-[10px] text-amber-700 dark:text-amber-300">v{s.cv} 改过</span>
            )}
            {dropped && <span className="rounded bg-rose-500/10 px-1 text-[10px] text-rose-700 dark:text-rose-300">v{s.cv} 删掉</span>}
            {s.drift?.map((d) => (
              <span key={d} className="inline-flex items-center gap-0.5 rounded bg-amber-500/15 px-1 text-[10px] text-amber-800 dark:text-amber-300">
                <TriangleAlert className="size-3" />
                {DRIFT[d]}
              </span>
            ))}
            {fails > 0 && <span className="text-[11px] text-destructive tabular-nums">{fails} 次失败</span>}
            <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground tabular-nums">
              {s.state === "pending" ? "待做" : dropped || s.src === "loose" ? "" : elapsed(stepDur(s, now))}
              <ChevronDown className={cn("size-3.5 motion-safe:transition-transform", open && "rotate-180")} />
            </span>
          </span>
          {!open && (s.summary || s.note) && <span className="truncate text-xs text-muted-foreground">{s.summary || s.note}</span>}
        </button>
        {open && (
          <div className="grid gap-3 border-t px-2.5 py-2.5 md:grid-cols-2">
            <section className="grid min-w-0 content-start gap-1.5">
              <h4 className="text-[11px] font-medium tracking-wide text-muted-foreground">计划</h4>
              <Planned s={s} />
            </section>
            <section className="grid min-w-0 content-start gap-1.5 md:border-l md:pl-3">
              <h4 className="text-[11px] font-medium tracking-wide text-muted-foreground">实际</h4>
              {dropped ? <p className="text-xs text-muted-foreground">删掉了: {s.note || "计划修订时删掉"}</p> : <Actual s={s} now={now} />}
            </section>
          </div>
        )}
      </div>
    </li>
  );
}

/** Items in plan order, then dropped ones and loose activity; the picked one opens with plan next to actual. */
export function PlanSteps({ a, now, step, onStep }: { a: AgentActivity; now: number; step: number; onStep: (i: number) => void }) {
  const steps = a.steps ?? [];
  const order = [...steps.keys()].sort((x, y) => rank(steps[x]) - rank(steps[y]) || x - y);
  const done = steps.filter((s) => s.state === "done" && s.src === "plan").length;
  const live = steps.filter((s) => s.src === "plan" && s.state !== "dropped").length;
  return (
    <div className="grid min-w-0 gap-2">
      <span className="text-xs text-muted-foreground">
        {done}/{live} 项完成 · 共 {elapsed(steps.reduce((t, x) => t + (x.src === "plan" && x.state !== "dropped" ? stepDur(x, now) : 0), 0))}
      </span>
      <ol className="grid">
        {order.map((i, k) => (
          <Item key={i} s={steps[i]} i={k} last={k === order.length - 1} now={now} open={i === step} onOpen={() => onStep(i === step ? -1 : i)} />
        ))}
      </ol>
    </div>
  );
}

const rank = (s: ActStep) => (s.src === "loose" ? 2 : s.state === "dropped" ? 1 : 0);

export function NoPlan() {
  return (
    <div className="flex items-start gap-2 rounded-lg border border-dashed px-3 py-2 text-sm">
      <CircleDashed className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
      <span className="min-w-0">
        <span className="font-medium">未声明计划</span>
        <span className="block text-xs text-muted-foreground">这个会话没用 hxoa plan 声明计划; 下面按检查点和 playbook 步骤显示</span>
      </span>
    </div>
  );
}
