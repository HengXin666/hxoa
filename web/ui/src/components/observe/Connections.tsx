// Overview tab: every connection at a glance, what it is on now, its tasks and where the problems are.
import { AlertTriangle, CircleCheck, FolderGit2, GitCommitHorizontal, KeyRound, ListChecks, Plug } from "lucide-react";
import { HideBtn, Pick } from "@/components/activity/ActivityTree";
import type { Monitor } from "@/components/activity/monitor";
import { Badge } from "@hx/ui/ui/badge";
import { StatTile } from "@hx/ui/data";
import { cn } from "@/lib/utils";
import { LABEL } from "@/components/flow/stages";
import { clock, OUTCOME, PROBLEM, problemCount, span, when, type Episode, type Session } from "./model";
import { obsKey, oconnKey, ospaceKey } from "./prune";

type Open = (id: string, ep?: number) => void;

const ms = (a: string, b: string) => new Date(b).getTime() - new Date(a).getTime();

export const problemLabels = (e: Episode) => [...new Set(e.problems.map((p) => PROBLEM[p.kind] ?? p.kind))];

// One pill per task, width by duration; a small red dot when it has problems.
export function EpisodeTrack({ s, onOpen, current }: { s: Session; onOpen?: Open; current?: number }) {
  const total = Math.max(1, ...s.episodes.map((e) => Math.max(ms(e.start, e.end), 60000)));
  return (
    <div className="flex flex-wrap items-center gap-1">
      {s.episodes.map((e, i) => (
        <span
          key={i}
          role={onOpen ? "button" : undefined}
          title={`任务 ${i + 1}: ${e.title}\n${clock(e.start)} · ${span(e.start, e.end)} · ${OUTCOME[e.outcome].label}${e.problems.length ? "\n" + problemLabels(e).join(", ") : ""}`}
          onClick={(ev) => {
            ev.stopPropagation();
            onOpen?.(s.id, i);
          }}
          style={{
            width: `${Math.max(14, (Math.max(ms(e.start, e.end), 60000) / total) * 120)}px`,
          }}
          className={cn(
            "relative h-2 rounded-full",
            OUTCOME[e.outcome].bar,
            current === i && "outline-foreground outline-2 outline-offset-2",
            onOpen && "cursor-pointer hover:opacity-80",
          )}
        >
          {e.problems.length > 0 && <span className="bg-destructive ring-card absolute -top-1 -right-0.5 size-2 rounded-full ring-2" />}
        </span>
      ))}
    </div>
  );
}

function ScopeBtn({ icon: Icon, label, onClick }: { icon: typeof KeyRound; label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      title={"移除整组: " + label}
      aria-label={"移除整组 " + label}
      className="relative z-10 rounded p-1 text-muted-foreground opacity-0 hover:bg-muted hover:text-foreground group-hover:opacity-100 focus-visible:opacity-100"
    >
      <Icon className="size-3.5" />
    </button>
  );
}

function ConnectionRow({ s, onOpen, mon }: { s: Session; onOpen: Open; mon?: Monitor }) {
  const last = s.episodes[s.episodes.length - 1];
  const stage = last?.steps[last.steps.length - 1]?.stage;
  const problems = problemCount(s);
  return (
    <div
      role="button"
      tabIndex={0}
      onClick={() => onOpen(s.id)}
      onKeyDown={(e) => e.key === "Enter" && onOpen(s.id)}
      className={cn("group hover:bg-accent/50 grid w-full cursor-pointer gap-2 px-4 py-3 text-left", mon?.sel.has(obsKey(s)) && "bg-primary/5")}
    >
      <div className="flex flex-wrap items-center gap-2 text-sm">
        {mon && (
          <span onClick={(e) => e.stopPropagation()} className="flex">
            <Pick k={obsKey(s)} mon={mon} label={s.label} />
          </span>
        )}
        <Badge variant="outline" dot={s.active ? "success" : "muted"} live={s.active}>
          {s.active ? "活跃" : "已结束"}
        </Badge>
        <span className="font-medium">{s.label}</span>
        <span className="text-muted-foreground text-xs">
          {s.workspaces.join(", ")} · {when(s.start)} - {clock(s.end)} · {span(s.start, s.end)}
        </span>
        <span className="ml-auto flex items-center gap-1.5">
          <span className="text-muted-foreground text-xs">{s.episodes.length} 个任务</span>
          {problems > 0 && (
            <Badge variant="outline" dot="destructive">
              {problems} 个问题
            </Badge>
          )}
          {mon && (
            <span onClick={(e) => e.stopPropagation()} className="flex items-center">
              <HideBtn onClick={() => void mon.hide([obsKey(s)], s.label)} label={s.label} />
              <ScopeBtn icon={KeyRound} label={"连接 " + s.label} onClick={() => void mon.hide([oconnKey(s.tok)], "连接 " + s.label)} />
              {s.workspaces.map((w) => (
                <ScopeBtn key={w} icon={FolderGit2} label={"工作区 " + w} onClick={() => void mon.hide([ospaceKey(w)], "工作区 " + w)} />
              ))}
            </span>
          )}
        </span>
      </div>
      {last && (
        <div className="flex min-w-0 items-center gap-2 text-sm">
          <span className="text-muted-foreground shrink-0 text-xs">{s.active ? "正在做" : "最后做的"}</span>
          <span className="truncate">{last.title}</span>
          {stage && <span className="text-muted-foreground shrink-0 text-xs">· {LABEL[stage]}</span>}
          <Badge variant="outline" dot={OUTCOME[last.outcome].dot} className="shrink-0">
            {OUTCOME[last.outcome].label}
          </Badge>
        </div>
      )}
      <EpisodeTrack s={s} onOpen={onOpen} />
    </div>
  );
}

function Attention({ sessions, onOpen }: { sessions: Session[]; onOpen: Open }) {
  const rows = sessions
    .flatMap((s) => s.episodes.map((e, i) => ({ s, e, i })))
    .filter((r) => r.e.problems.length > 0)
    .sort((a, b) => ms(a.e.end, b.e.end))
    .slice(0, 8);
  if (!rows.length) return null;
  return (
    <div className="grid gap-2">
      <h2 className="flex items-center gap-1.5 text-sm font-semibold">
        <AlertTriangle className="text-muted-foreground size-4" /> 需要看一眼
      </h2>
      <div className="bg-card divide-y rounded-xl border">
        {rows.map(({ s, e, i }) => (
          <button key={s.id + i} onClick={() => onOpen(s.id, i)} className="hover:bg-accent/50 grid w-full cursor-pointer gap-1 px-4 py-2.5 text-left">
            <div className="flex min-w-0 items-center gap-2 text-sm">
              <span className="shrink-0 font-medium">{s.label}</span>
              <span className="truncate">{e.title}</span>
              <span className="text-muted-foreground ml-auto shrink-0 text-xs tabular-nums">{when(e.end)}</span>
            </div>
            <div className="flex flex-wrap gap-1">
              {problemLabels(e).map((l) => (
                <Badge key={l} variant="outline" dot="destructive">
                  {l}
                </Badge>
              ))}
            </div>
          </button>
        ))}
      </div>
    </div>
  );
}

export default function Connections({ sessions, onOpen, mon }: { sessions: Session[]; onOpen: Open; mon?: Monitor }) {
  const ordered = [...sessions].sort((a, b) => Number(b.active) - Number(a.active) || ms(a.end, b.end));
  const eps = sessions.flatMap((s) => s.episodes);
  const bad = eps.filter((e) => e.problems.length).length;
  const commits = eps.reduce((n, e) => n + (e.commits?.length ?? 0), 0);
  const active = sessions.filter((s) => s.active).length;
  return (
    <div className="grid gap-5">
      <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <StatTile icon={<Plug />} label="活跃连接" value={active} extra={`/ ${sessions.length} 个连接`} color="var(--success)" />
        <StatTile icon={<ListChecks />} label="任务" value={eps.length} extra={`${eps.filter((e) => e.outcome !== "read_only").length} 个动过手`} />
        <StatTile icon={<AlertTriangle />} label="有问题的任务" value={bad} color="var(--destructive)" extra={bad ? "红点标出" : "没有"} />
        <StatTile icon={<GitCommitHorizontal />} label="提交" value={commits} color="var(--chart-2)" />
      </div>
      <Attention sessions={sessions} onOpen={onOpen} />
      <div className="grid gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="flex items-center gap-1.5 text-sm font-semibold">
            <CircleCheck className="size-4" /> 连接
          </h2>
          <div className="text-muted-foreground flex flex-wrap gap-x-3 gap-y-1 text-xs">
            {(Object.keys(OUTCOME) as (keyof typeof OUTCOME)[]).map((k) => (
              <span key={k} className="flex items-center gap-1">
                <span className={cn("h-2 w-4 rounded-full", OUTCOME[k].bar)} />
                {OUTCOME[k].label}
              </span>
            ))}
            <span className="flex items-center gap-1">
              <span className="bg-destructive size-2 rounded-full" />
              有问题
            </span>
          </div>
        </div>
        <div className="bg-card divide-y rounded-xl border">
          {ordered.map((s) => (
            <ConnectionRow key={s.id} s={s} onOpen={onOpen} mon={mon} />
          ))}
        </div>
      </div>
    </div>
  );
}
