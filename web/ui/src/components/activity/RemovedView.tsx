// 「已移除」: sessions, connections and workspaces out of the overview, by the owner's hand or the auto rules, each restorable; a session row still opens its page.
import { Archive, EyeOff, FolderGit2, KeyRound, RotateCcw } from "lucide-react";
import type { AgentActivity } from "@/lib/api";
import { cn } from "@/lib/utils";
import { laneHref, saveScroll } from "./model";
import { laneKey, removed, whyOf, type Monitor } from "./monitor";
import { stepTitle } from "./steps";
import { ago, ms } from "./time";
import { sessName, shown, spaceOf } from "./tree";

const COLS = "grid grid-cols-[minmax(0,1fr)_minmax(0,13rem)_6.5rem_5rem_4.5rem] items-center gap-x-3";

function Restore({ onClick, label }: { onClick: () => void; label: string }) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={"恢复监控 " + label}
      className="relative z-10 inline-flex items-center justify-end gap-1 justify-self-end rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
    >
      <RotateCcw className="size-3.5" />
      恢复
    </button>
  );
}

function title(a: AgentActivity) {
  const steps = (a.steps ?? []).filter(shown);
  const cur = steps.find((s) => s.state === "current" || s.state === "blocked") ?? steps.filter((s) => s.state === "done").at(-1);
  return cur && cur.src !== "phase" ? stepTitle(cur) : a.ckpt?.decision;
}

function LaneRow({ a, now, mon, inset }: { a: AgentActivity; now: number; mon: Monitor; inset?: boolean }) {
  const t = title(a);
  return (
    <div className={cn(COLS, "relative h-9 rounded-md px-3 hover:bg-muted/50", inset && "pl-8")}>
      <a href={laneHref(a.id)} onClick={saveScroll} title="打开详情" className="flex min-w-0 items-center gap-2 after:absolute after:inset-0 after:rounded-md">
        <span className="shrink-0 rounded bg-muted px-1.5 py-px font-mono text-[10px] text-muted-foreground">{sessName(a)}</span>
        <span className={cn("min-w-0 truncate text-[13px]", !t && "text-muted-foreground")}>{t ?? "没有计划项"}</span>
      </a>
      <span className="min-w-0 truncate text-[11px] text-muted-foreground" title={`${spaceOf(a)} › ${a.label}`}>
        {spaceOf(a)} › {a.label}
      </span>
      <span className="truncate text-[11px]">{whyOf(a)}</span>
      <span className="text-right text-[11px] tabular-nums text-muted-foreground" title={a.last}>
        {ago(now - ms(a.last))}
      </span>
      <Restore onClick={() => void mon.restore([laneKey(a)], sessName(a))} label={sessName(a)} />
    </div>
  );
}

function Group({ icon: Icon, title, hint, children, all }: { icon: typeof EyeOff; title: string; hint: string; children: React.ReactNode; all?: () => void }) {
  return (
    <div className="grid gap-0.5 rounded-xl border bg-card py-2">
      <div className="flex h-8 items-center gap-2 px-4 text-sm">
        <Icon className="size-4 text-muted-foreground" />
        <span className="font-semibold">{title}</span>
        <span className="text-[11px] text-muted-foreground">{hint}</span>
        <span className="flex-1" />
        {all && (
          <button
            type="button"
            onClick={all}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <RotateCcw className="size-3.5" />
            全部恢复
          </button>
        )}
      </div>
      <div className={cn(COLS, "border-b px-3 pb-1.5 mx-1.5 text-[11px] font-medium text-muted-foreground")}>
        <span>会话 · 计划项</span>
        <span>工作区 › 连接</span>
        <span>原因</span>
        <span className="text-right" title="会话是最后活动, 整组是移除时间">
          时间
        </span>
        <span />
      </div>
      <div className="grid px-1.5">{children}</div>
    </div>
  );
}

export default function RemovedView({
  agents,
  hidden,
  now,
  mon,
}: {
  agents: AgentActivity[];
  hidden: { key: string; at: string }[];
  now: number;
  mon: Monitor;
}) {
  const r = removed(agents, hidden);
  if (!r.count)
    return (
      <p className="rounded-xl border bg-card px-4 py-6 text-center text-sm text-muted-foreground">
        没有移除的会话; 在总览里悬停一行点 移除监控, 或勾选几行批量移除
      </p>
    );
  return (
    <div className="grid gap-3">
      {(r.scopes.length > 0 || r.manual.length > 0) && (
        <Group
          icon={EyeOff}
          title="手动移除"
          hint="有新动作的会话会自动回到总览, 标 重新活跃"
          all={() => void mon.restore([...r.scopes.map((s) => s.key), ...r.manual.map(laneKey)], "全部手动移除的")}
        >
          {r.scopes.map((s) => {
            const Icon = s.scope === "conn" ? KeyRound : FolderGit2;
            const what = `${s.scope === "conn" ? "连接" : "工作区"} ${s.label}`;
            return (
              <div key={s.key}>
                <div className={cn(COLS, "h-9 rounded-md px-3 hover:bg-muted/50")}>
                  <span className="flex min-w-0 items-center gap-2 text-[13px]">
                    <Icon className="size-3.5 shrink-0 text-muted-foreground" />
                    <span className="truncate font-medium">{what}</span>
                    <span className="shrink-0 text-[11px] text-muted-foreground">{s.lanes.length} 个会话</span>
                  </span>
                  <span className="truncate text-[11px] text-muted-foreground">整组移除</span>
                  <span className="text-[11px]">{s.scope === "conn" ? "连接已移除" : "工作区已移除"}</span>
                  <span className="text-right text-[11px] tabular-nums text-muted-foreground" title={s.at}>
                    {ago(now - ms(s.at))}
                  </span>
                  <Restore onClick={() => void mon.restore([s.key], what)} label={what} />
                </div>
                {s.lanes.map((a) => (
                  <LaneRow key={a.id} a={a} now={now} mon={mon} inset />
                ))}
              </div>
            );
          })}
          {r.manual.map((a) => (
            <LaneRow key={a.id} a={a} now={now} mon={mon} />
          ))}
        </Group>
      )}
      {r.auto.length > 0 && (
        <Group
          icon={Archive}
          title="自动收起"
          hint="做完后过了收起时间, 或无信号太久; 恢复后重新计时"
          all={() => void mon.restore(r.auto.map(laneKey), `${r.auto.length} 个自动收起的会话`)}
        >
          {r.auto.map((a) => (
            <LaneRow key={a.id} a={a} now={now} mon={mon} />
          ))}
        </Group>
      )}
    </div>
  );
}
