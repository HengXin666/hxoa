// The overview as an aligned tree: workspace and connection header rows with rollups, then one fixed-column row per session.
import type { CSSProperties, ReactNode } from "react";
import { ColumnResizeHandle, useColumnWidths, type ColumnWidthsApi } from "@hx/ui/ui/column-resize";
import type { ColumnSpec } from "@hx/ui/ui/column-resize-model";
import {
  CheckCircle2,
  ChevronRight,
  EyeOff,
  FolderGit2,
  KeyRound,
  Library,
  Link2,
  MessageSquareWarning,
  Paperclip,
  RotateCcw,
  TriangleAlert,
} from "lucide-react";
import { cn } from "@/lib/utils";
import type { AgentActivity, Remote } from "@/lib/api";
import CIChip from "./CIChip";
import { byState, LinkChip, mainRepo } from "./LinkChips";
import RepoChip from "./RepoChip";
import { connKey, laneKey, spaceKey, whyOf, type Monitor } from "./monitor";
import { laneHref, saveScroll } from "./model";
import { headline } from "./headline";
import { agentHue } from "./ops";
import { elapsed, PHASE, current } from "./phases";
import { stepDur, stepFails } from "./steps";
import { ago, ms } from "./time";
import { LIVE, PSTACK, sessName, shown, type Conn, type Rollup, type Row, type Space } from "./tree";

/** Every row reads the one template in --hx-cols (set on the tree root), so the columns line up down the whole tree. */
export const COLS = "grid items-center gap-x-3 [grid-template-columns:var(--hx-cols)]";

/** Column widths in px; each column is dragged wider on its header edge and remembered per browser. */
const COLUMNS: ColumnSpec[] = [
  { id: "pick", width: 16, min: 16, resizable: false },
  { id: "state", width: 72, min: 56, max: 200 },
  { id: "sess", flex: true, min: 140 },
  { id: "prog", width: 88, min: 56, max: 280 },
  { id: "step", width: 160, min: 80, max: 640 },
  { id: "link", width: 104, min: 64, max: 360 },
  { id: "ci", width: 88, min: 48, max: 240 },
  { id: "alert", width: 56, min: 32, max: 200 },
  { id: "last", width: 72, min: 48, max: 200 },
  { id: "end", width: 24, min: 24, resizable: false },
];
const HEAD: Record<string, string> = {
  state: "状态",
  sess: "会话 · 当前计划项",
  prog: "进度",
  step: "当前步",
  link: "issue / PR",
  ci: "CI",
  alert: "告警",
  last: "最后活动",
};
const COLS_KEY = "hxoa.activity.cols";

/** A grid cell that clips to its column; data-col lets a double-click on the header edge measure the widest one. */
function Cell({ col, children, className }: { col: string; children: ReactNode; className?: string }) {
  return (
    <span data-col={col} className={cn("grid min-w-0 overflow-hidden", className)}>
      {children}
    </span>
  );
}

/** Hover-only controls stay visible while something is selected or focused. */
const HOVER = "opacity-0 group-hover:opacity-100 focus-visible:opacity-100";

export function Pick({ k, mon, label }: { k: string; mon: Monitor; label: string }) {
  const on = mon.sel.has(k);
  return (
    <input
      type="checkbox"
      checked={on}
      onChange={() => mon.toggle(k)}
      aria-label={"选中 " + label}
      className={cn("relative z-10 size-3.5 cursor-pointer accent-primary", !on && mon.sel.size === 0 && HOVER)}
    />
  );
}

export function HideBtn({ onClick, label, text }: { onClick: () => void; label: string; text?: boolean }) {
  return (
    <button
      type="button"
      onClick={onClick}
      title={"移除监控: " + label}
      aria-label={"移除监控 " + label}
      className={cn("relative z-10 inline-flex items-center gap-1 rounded p-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground", HOVER)}
    >
      <EyeOff className="size-3.5" />
      {text && "移除监控"}
    </button>
  );
}

const GUIDE = "relative before:absolute before:inset-y-0 before:w-px before:bg-border";

function Header({ cols }: { cols: ColumnWidthsApi }) {
  return (
    <div className={cn(COLS, "border-b px-3 pb-1.5 text-[11px] font-medium text-muted-foreground")}>
      {COLUMNS.map((c) =>
        c.id === "end" ? (
          <span key={c.id} data-col={c.id} className="flex justify-center">
            {cols.custom && (
              <button
                type="button"
                onClick={cols.reset}
                title="重置列宽"
                aria-label="重置列宽"
                className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <RotateCcw className="size-3" />
              </button>
            )}
          </span>
        ) : (
          <span key={c.id} data-col={c.id} className={cn("relative min-w-0", c.id === "last" && "text-right")}>
            {HEAD[c.id] && (
              <>
                <span className="block truncate" title={HEAD[c.id]}>
                  {HEAD[c.id]}
                </span>
                <ColumnResizeHandle {...cols.handle(c.id, HEAD[c.id])} />
              </>
            )}
          </span>
        ),
      )}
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
      {s.done > 0 && <span className={LIVE.done.text}>{s.done} 已完成</span>}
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

type RowProps = { r: Row; now: number; need: boolean; mon: Monitor; child?: boolean; last?: boolean; conn?: string };

function SessionRow({ r, now, need, mon, child, last, conn }: RowProps) {
  const a = r.a;
  const L = LIVE[r.live];
  const h = headline(a);
  const title = h.title;
  const link = byState(a.links ?? [])[0];
  const g = r.group;
  const hue = g ? agentHue(g.key) : 0;
  return (
    <div
      className={cn(
        COLS,
        "group relative grid-rows-[1.75rem_1rem] rounded-md px-3 py-1 hover:bg-muted/50",
        mon.sel.has(laneKey(a)) && "bg-primary/5",
        (r.live === "quiet" || r.live === "done") && "opacity-70",
      )}
      style={g ? ({ "--link": `oklch(0.66 0.15 ${hue})` } as CSSProperties) : undefined}
    >
      <Pick k={laneKey(a)} mon={mon} label={sessName(a)} />
      <span data-col="state" className={cn("flex min-w-0 items-center gap-1.5 text-xs font-medium", L.text)} title={r.live === "done" ? whyOf(a) || L.hint : L.hint}>
        <span className={cn("size-2 shrink-0 rounded-full", L.dot, r.live === "doing" && "motion-safe:animate-pulse")} />
        <span className="truncate">{L.label}</span>
      </span>
      <span data-col="sess" className="flex min-w-0 items-center gap-2">
        {child && (
          <span aria-hidden className={cn(GUIDE, "h-7 w-3 shrink-0 before:left-0", last && "before:bottom-1/2")}>
            <span className="absolute top-1/2 left-0 h-px w-2.5 bg-border" />
          </span>
        )}
        {/* the overlay makes the whole row open the session; the issue chip sits above it */}
        <a
          href={laneHref(a.id, undefined, need)}
          onClick={saveScroll}
          title={`${title ?? ""}${h.prev ? "\n上一步 ✓ " + h.prev.title + (h.prev.note ? " · " + h.prev.note : "") : ""}${h.next ? "\n下一步 → " + h.next : ""}\n${a.label}${a.agent ? "/" + a.agent : ""}${a.session ? " · 会话 " + a.session : ""} · 打开详情`}
          className="flex min-w-0 items-center gap-2 after:absolute after:inset-0 after:rounded-md"
        >
          <span className={cn("min-w-0 truncate text-[13px] font-medium", !title && "font-normal text-muted-foreground")}>{title ?? "没有计划项"}</span>
          {h.planned ? (
            h.pos && <span className="shrink-0 font-mono text-[10px] text-muted-foreground">{h.pos}</span>
          ) : (
            <span className="shrink-0 rounded bg-amber-500/15 px-1.5 py-px text-[10px] text-amber-700 dark:text-amber-300" title="没有 hxoa plan, 标题取自最近的 ckpt">
              未声明计划
            </span>
          )}
          {a.fate?.revived && (
            <span
              className="inline-flex shrink-0 items-center gap-0.5 rounded bg-amber-500/15 px-1.5 py-px text-[10px] font-medium text-amber-700 dark:text-amber-300"
              title="移除监控后又有了新动作, 自动回到总览"
            >
              <RotateCcw className="size-2.5" />
              重新活跃
            </span>
          )}
        </a>
      </span>
      <Cell col="prog">
        <Progress a={a} />
      </Cell>
      <Cell col="step">
        <Step a={a} now={now} />
      </Cell>
      <span data-col="link" className="relative z-10 flex min-w-0 items-center gap-1 overflow-hidden">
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
      <Cell col="ci" className="justify-items-start">
        <CIChip ci={a.ci} />
      </Cell>
      <Cell col="alert">
        <Alerts a={a} />
      </Cell>
      <span data-col="last" className="min-w-0 truncate text-right text-[11px] tabular-nums text-muted-foreground" title={a.last}>
        {ago(now - ms(a.last))}
      </span>
      <HideBtn onClick={() => void mon.hide([laneKey(a)], sessName(a))} label={sessName(a)} />
          <span className={cn("flex min-w-0 items-center gap-2 text-[11px] leading-4 text-muted-foreground", child && "pl-5")} style={{ gridColumn: "3 / 8" }}>
            <span className="shrink-0 rounded bg-muted px-1 font-mono text-[10px]">{conn ? `${conn} · ${sessName(a)}` : sessName(a)}</span>
            {h.prev && (
              <span className="min-w-0 truncate">
                上一步 <span className="text-emerald-600 dark:text-emerald-400">✓</span> {h.prev.title}
                {h.prev.note && <span className="opacity-70"> · {h.prev.note}</span>}
              </span>
            )}
            {h.next && <span className="min-w-0 shrink-0 truncate">下一步 → {h.next}</span>}
          </span>
      {g && <span aria-hidden className="absolute inset-y-1 left-0 w-[3px] rounded-full bg-[var(--link)]" />}
    </div>
  );
}

type Folds = { fold: Set<string>; toggle: (k: string) => void };

function ConnBlock({ c, now, need, fold, toggle, mon }: { c: Conn; now: number; need: boolean; mon: Monitor } & Folds) {
  const open = !fold.has(c.key);
  return (
    <div className={cn(GUIDE, "ml-[0.95rem] pl-3 before:left-0")}>
      <div className="group flex h-8 items-center gap-2 pr-3 text-xs">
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
        <Ends k={connKey(c.tok)} mon={mon} label={`连接 ${c.label}`} />
      </div>
      {open && (
        <div className="grid">
          {c.rows.map((r) => (
            <div key={r.a.id}>
              <SessionRow r={r} now={now} need={need} mon={mon} />
              {r.kids.map((k, i) => (
                <SessionRow key={k.a.id} r={k} now={now} need={need} mon={mon} child last={i === r.kids.length - 1} />
              ))}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

/** Pick and dismiss for a header row, in a fixed-width slot so the rollup never shifts on hover. */
function Ends({ k, mon, label }: { k: string; mon: Monitor; label: string }) {
  return (
    <span className="flex w-[6.5rem] shrink-0 items-center justify-end gap-1">
      <HideBtn onClick={() => void mon.hide([k], label)} label={label} text />
      <Pick k={k} mon={mon} label={label} />
    </span>
  );
}

/** Finished sessions at the bottom of a workspace, folded until opened; the fold set holds the key while open. */
function DoneBlock({ sp, now, fold, toggle, mon, hideMin }: { sp: Space; now: number; mon: Monitor; hideMin: number } & Folds) {
  const key = `done:${sp.name}`;
  const open = fold.has(key);
  return (
    <div className="ml-[0.95rem] pl-3">
      <div className="group flex h-8 items-center gap-2 pr-3 text-xs">
        <Fold open={open} onClick={() => toggle(key)} label={`${sp.name} 已完成`} />
        <CheckCircle2 className={cn("size-3.5 shrink-0", LIVE.done.text)} />
        <span className="font-medium">已完成</span>
        <span className="tabular-nums text-muted-foreground">{sp.done.length}</span>
        <span className="text-[11px] text-muted-foreground">
          · 没有新动作 {hideMin >= 60 ? `${+(hideMin / 60).toFixed(1)} 小时` : `${hideMin} 分钟`}后自动收进 已移除
        </span>
        <span className="flex-1" />
        <button
          type="button"
          onClick={() =>
            void mon.hide(
              sp.done.map((r) => laneKey(r.a)),
              `${sp.name} 的 ${sp.done.length} 个已完成会话`,
            )
          }
          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <EyeOff className="size-3.5" />
          全部移除
        </button>
      </div>
      {open && (
        <div className="grid">
          {sp.done.map((r) => (
            <SessionRow key={r.a.id} r={r} now={now} need={false} mon={mon} conn={r.a.label} />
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
  mon,
  hideMin,
  remotes,
}: {
  spaces: Space[];
  now: number;
  need: boolean;
  mon: Monitor;
  hideMin: number;
  remotes?: Record<string, Remote[]>;
} & Folds) {
  const cols = useColumnWidths({ columns: COLUMNS, storageKey: COLS_KEY });
  return (
    <div ref={cols.rootRef} style={cols.style} className="grid gap-1 overflow-x-auto rounded-xl border bg-card py-2">
      {/* same offsets as a session row: space padding, then the connection's guide indent */}
      <div className="px-1.5">
        <div className="ml-[0.95rem] pl-3">
          <Header cols={cols} />
        </div>
      </div>
      {spaces.map((sp) => {
        const open = !fold.has(sp.key);
        const Icon = sp.home ? Library : FolderGit2;
        return (
          <div key={sp.key} className="px-1.5">
            <div className="group flex h-9 items-center gap-2 rounded-md pr-3 pl-1.5 text-sm hover:bg-muted/40">
              <Fold open={open} onClick={() => toggle(sp.key)} label={sp.name} />
              <Icon className="size-4 shrink-0 text-muted-foreground" />
              <span className="font-semibold">{sp.name}</span>
              <RepoChip remotes={remotes?.[sp.name]} compact className="max-w-[18rem] shrink-0" />
              {sp.root && (
                <span className="min-w-0 truncate font-mono text-[11px] text-muted-foreground" title={sp.root}>
                  {sp.root}
                </span>
              )}
              <span className="flex-1" />
              <Sum s={sp.sum} conns={sp.conns.length} />
              <Ends k={spaceKey(sp.name)} mon={mon} label={`工作区 ${sp.name}`} />
            </div>
            {open && sp.conns.map((c) => <ConnBlock key={c.key} c={c} now={now} need={need} fold={fold} toggle={toggle} mon={mon} />)}
            {open && sp.done.length > 0 && <DoneBlock sp={sp} now={now} fold={fold} toggle={toggle} mon={mon} hideMin={hideMin} />}
          </div>
        );
      })}
    </div>
  );
}
