// The overview as an aligned tree: workspace and connection header rows with rollups, then one fixed-column row per session.
import type { CSSProperties } from "react";
import { ChevronRight, FolderGit2, KeyRound, Library, Link2, MessageSquareWarning, Paperclip, TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { byState, LinkChip, mainRepo } from "./LinkChips";
import { laneHref, saveScroll } from "./model";
import { agentHue } from "./ops";
import { elapsed, PHASE, current } from "./phases";
import { stepDur, stepFails, stepTitle } from "./steps";
import { ago, ms } from "./time";
import { LIVE, PSTACK, sessName, shown, type Conn, type Rollup, type Row, type Space } from "./tree";

/** One template for every row, so the columns line up down the whole tree. */
export const COLS = "grid grid-cols-[4.75rem_minmax(0,1fr)_7.5rem_minmax(0,13rem)_6.5rem_4rem_4.5rem] items-center gap-x-3";

const GUIDE = "relative before:absolute before:inset-y-0 before:w-px before:bg-border";

function Header() {
  return (
    <div className={cn(COLS, "border-b px-3 pb-1.5 text-[11px] font-medium text-muted-foreground")}>
      <span>状态</span>
      <span>会话 · 当前计划项</span>
      <span>进度</span>
      <span>当前步</span>
      <span>issue / PR</span>
      <span>告警</span>
      <span className="text-right">最后活动</span>
    </div>
  );
}

function Sum({ s, conns }: { s: Rollup; conns?: number }) {
  return (
    <span className="ml-auto flex shrink-0 items-center gap-2.5 text-[11px] tabular-nums text-muted-foreground">
      {conns !== undefined && <span>{conns} 连接</span>}
      <span>
        <span className="text-foreground">{s.doing}</span>/{s.sessions} 会话在做
      </span>
      {s.wait > 0 && <span className={LIVE.wait.text}>{s.wait} 等你</span>}
      {s.fail > 0 && <span className={LIVE.fail.text}>{s.fail} 阻塞</span>}
      {s.quiet > 0 && <span>{s.quiet} 无信号</span>}
    </span>
  );
}

function Fold({ open, onClick, label }: { open: boolean; onClick: () => void; label: string }) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-expanded={open}
      aria-label={(open ? "收起 " : "展开 ") + label}
      className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
    >
      <ChevronRight className={cn("size-4 transition-transform", open && "rotate-90")} />
    </button>
  );
}

function Progress({ a }: { a: AgentActivity }) {
  const steps = (a.steps ?? []).filter(shown);
  if (!steps.length) return <span className="text-[11px] text-muted-foreground">没有计划</span>;
  const done = steps.filter((s) => s.state === "done").length;
  return (
    <span className="flex min-w-0 items-center gap-1.5" title={`${done}/${steps.length} 项完成`}>
      <span className="w-8 shrink-0 font-mono text-[11px] tabular-nums">
        {done}
        <span className="text-muted-foreground">/{steps.length}</span>
      </span>
      <span className="flex h-1.5 min-w-0 flex-1 gap-[2px]" aria-hidden>
        {steps.map((s, i) => (
          <span
            key={i}
            className={cn(
              "flex-1 rounded-full",
              s.state === "done" && "bg-emerald-500/80",
              s.state === "current" && (s.phase ? PHASE[s.phase].fill : "bg-sky-500"),
              s.state === "blocked" && PHASE.blocked.fill,
              s.state === "pending" && "bg-muted-foreground/20",
            )}
          />
        ))}
      </span>
    </span>
  );
}

function Step({ a, now }: { a: AgentActivity; now: number }) {
  const steps = (a.steps ?? []).filter(shown);
  const cur = steps.find((s) => s.state === "current" || s.state === "blocked");
  const ph = current(a);
  const kind = cur?.phase ?? ph?.phase;
  const what = a.current?.target || cur?.summary || ph?.detail || "";
  const since = a.current ? now - ms(a.current.since) : cur ? stepDur(cur, now) : 0;
  if (!kind && !what) return <span className="text-[11px] text-muted-foreground">还没有步骤信号</span>;
  return (
    <span className="flex min-w-0 items-center gap-1.5 text-[11px]" title={what}>
      {kind && <span className={cn("size-1.5 shrink-0 rounded-full", PHASE[kind].fill)} />}
      {kind && <span className={cn("shrink-0", PHASE[kind].text)}>{PHASE[kind].label}</span>}
      <span className="min-w-0 flex-1 truncate font-mono text-muted-foreground">{what}</span>
      {since > 0 && <span className="shrink-0 tabular-nums">{elapsed(since)}</span>}
    </span>
  );
}

function Alerts({ a }: { a: AgentActivity }) {
  const fails = (a.steps ?? []).reduce((t, s) => t + stepFails(s), 0);
  const drift = (a.steps ?? []).filter((s) => s.drift?.length).length;
  return (
    <span className="flex items-center gap-1.5 text-[11px] tabular-nums">
      {a.spec?.pending && <MessageSquareWarning className="size-3.5 text-amber-600 dark:text-amber-400" aria-label="有用户输入还没修订计划" />}
      {drift > 0 && (
        <span className="inline-flex items-center gap-0.5 text-amber-700 dark:text-amber-300" title={`${drift} 项偏离计划`}>
          <TriangleAlert className="size-3.5" />
          {drift}
        </span>
      )}
      {fails > 0 && (
        <span className="text-destructive" title={`${fails} 次检查失败`}>
          ✗{fails}
        </span>
      )}
    </span>
  );
}

function SessionRow({ r, now, need, child, last }: { r: Row; now: number; need: boolean; child?: boolean; last?: boolean }) {
  const a = r.a;
  const L = LIVE[r.live];
  const steps = (a.steps ?? []).filter(shown);
  const cur = steps.find((s) => s.state === "current" || s.state === "blocked") ?? steps.filter((s) => s.state === "done").at(-1);
  // a step worked out from phases only repeats the 当前步 column, so the last checkpoint names the row instead
  const title = cur && cur.src !== "phase" ? stepTitle(cur) : a.ckpt?.decision;
  const link = byState(a.links ?? [])[0];
  const g = r.group;
  const hue = g ? agentHue(g.key) : 0;
  return (
    <div
      className={cn(COLS, "group relative h-9 rounded-md px-3 hover:bg-muted/50", r.live === "quiet" && "opacity-65")}
      style={g ? ({ "--link": `oklch(0.66 0.15 ${hue})` } as CSSProperties) : undefined}
    >
      <span className={cn("flex items-center gap-1.5 text-xs font-medium", L.text)} title={L.hint}>
        <span className={cn("size-2 shrink-0 rounded-full", L.dot, r.live === "doing" && "motion-safe:animate-pulse")} />
        {L.label}
      </span>
      <span className="flex min-w-0 items-center gap-2">
        {child && (
          <span aria-hidden className={cn(GUIDE, "h-9 w-3 shrink-0 before:left-0", last && "before:bottom-1/2")}>
            <span className="absolute top-1/2 left-0 h-px w-2.5 bg-border" />
          </span>
        )}
        {/* the overlay makes the whole row open the session; the issue chip sits above it */}
        <a
          href={laneHref(a.id, undefined, need)}
          onClick={saveScroll}
          title={`${title}\n${a.label}${a.agent ? "/" + a.agent : ""}${a.session ? " · 会话 " + a.session : ""} · 打开详情`}
          className="flex min-w-0 items-center gap-2 after:absolute after:inset-0 after:rounded-md"
        >
          <span className="shrink-0 rounded bg-muted px-1.5 py-px font-mono text-[10px] text-muted-foreground">{sessName(a)}</span>
          <span className={cn("min-w-0 truncate text-[13px]", !title && "text-muted-foreground")}>{title ?? "没有计划项"}</span>
        </a>
      </span>
      <Progress a={a} />
      <Step a={a} now={now} />
      <span className="relative z-10 flex min-w-0 items-center gap-1">
        {link ? <LinkChip l={link} repo={mainRepo(a.links)} compact /> : <span className="text-[11px] text-muted-foreground">-</span>}
        {g && (
          <span
            className="inline-flex shrink-0 items-center text-[10px] font-medium text-[var(--link)]"
            title={`和另外 ${g.ids.length - 1} 个会话同在 ${g.label}`}
          >
            <Link2 className="size-3" />
            {g.ids.length}
          </span>
        )}
      </span>
      <Alerts a={a} />
      <span className="text-right text-[11px] tabular-nums text-muted-foreground" title={a.last}>
        {ago(now - ms(a.last))}
      </span>
      {g && <span aria-hidden className="absolute inset-y-1 left-0 w-[3px] rounded-full bg-[var(--link)]" />}
    </div>
  );
}

function ConnBlock({ c, now, need, fold, toggle }: { c: Conn; now: number; need: boolean; fold: Set<string>; toggle: (k: string) => void }) {
  const open = !fold.has(c.key);
  return (
    <div className={cn(GUIDE, "ml-[0.95rem] pl-3 before:left-0")}>
      <div className="flex h-8 items-center gap-2 pr-3 text-xs">
        <Fold open={open} onClick={() => toggle(c.key)} label={c.label} />
        <KeyRound className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="font-medium">{c.label}</span>
        <span className="font-mono text-[11px] text-muted-foreground" title={`令牌 ${c.tok}`}>
          {c.client ? `v${c.client}` : "客户端 <2.18"}
        </span>
        {c.pstack && <span className="rounded bg-muted px-1.5 py-px text-[10px] text-muted-foreground">pstack {PSTACK[c.pstack] ?? c.pstack}</span>}
        {c.attach && (
          <span className="inline-flex items-center gap-0.5 text-[10px] text-muted-foreground" title="gh attach 开着">
            <Paperclip className="size-3" />
            附件
          </span>
        )}
        <Sum s={c.sum} />
      </div>
      {open && (
        <div className="grid">
          {c.rows.map((r) => (
            <div key={r.a.id}>
              <SessionRow r={r} now={now} need={need} />
              {r.kids.map((k, i) => (
                <SessionRow key={k.a.id} r={k} now={now} need={need} child last={i === r.kids.length - 1} />
              ))}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export default function ActivityTree({
  spaces,
  now,
  need,
  fold,
  toggle,
}: {
  spaces: Space[];
  now: number;
  need: boolean;
  fold: Set<string>;
  toggle: (k: string) => void;
}) {
  return (
    <div className="grid gap-1 rounded-xl border bg-card py-2">
      {/* same offsets as a session row: space padding, then the connection's guide indent */}
      <div className="px-1.5">
        <div className="ml-[0.95rem] pl-3">
          <Header />
        </div>
      </div>
      {spaces.map((sp) => {
        const open = !fold.has(sp.key);
        const Icon = sp.home ? Library : FolderGit2;
        return (
          <div key={sp.key} className="px-1.5">
            <div className="flex h-9 items-center gap-2 rounded-md px-1.5 text-sm hover:bg-muted/40">
              <Fold open={open} onClick={() => toggle(sp.key)} label={sp.name} />
              <Icon className="size-4 shrink-0 text-muted-foreground" />
              <span className="font-semibold">{sp.name}</span>
              {sp.root && (
                <span className="min-w-0 truncate font-mono text-[11px] text-muted-foreground" title={sp.root}>
                  {sp.root}
                </span>
              )}
              <span className="flex-1" />
              <Sum s={sp.sum} conns={sp.conns.length} />
            </div>
            {open && sp.conns.map((c) => <ConnBlock key={c.key} c={c} now={now} need={need} fold={fold} toggle={toggle} />)}
          </div>
        );
      })}
    </div>
  );
}
