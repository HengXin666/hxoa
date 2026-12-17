// 「已移除」 of the observe page: sessions, connections and workspaces out of the list, each restorable; a session row still opens its page.
import { Archive, EyeOff, FolderGit2, KeyRound, RotateCcw } from "lucide-react";
import type { Monitor } from "@/components/activity/monitor";
import { cn } from "@/lib/utils";
import { clock, when, type Session } from "./model";
import { OBS_WHY, obsKey, removedObs } from "./prune";

const COLS = "grid grid-cols-[minmax(0,1fr)_minmax(0,13rem)_7rem_7rem_4.5rem] items-center gap-x-3";

function Restore({ onClick, label }: { onClick: () => void; label: string }) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={"恢复 " + label}
      className="relative z-10 inline-flex items-center justify-end gap-1 justify-self-end rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
    >
      <RotateCcw className="size-3.5" />
      恢复
    </button>
  );
}

function Row({ s, mon, onOpen, inset }: { s: Session; mon: Monitor; onOpen: (id: string) => void; inset?: boolean }) {
  const last = s.episodes[s.episodes.length - 1];
  return (
    <div className={cn(COLS, "relative h-9 rounded-md px-3 hover:bg-muted/50", inset && "pl-8")}>
      <button type="button" onClick={() => onOpen(s.id)} title="打开详情" className="flex min-w-0 items-center gap-2 text-left after:absolute after:inset-0 after:rounded-md">
        <span className="shrink-0 text-[13px] font-medium">{s.label}</span>
        <span className={cn("min-w-0 truncate text-[13px]", !last && "text-muted-foreground")}>{last?.title ?? "没有任务"}</span>
      </button>
      <span className="truncate text-[11px] text-muted-foreground">{s.workspaces.join(", ")}</span>
      <span className="truncate text-[11px]">{OBS_WHY[s.fate?.why ?? ""] ?? ""}</span>
      <span className="text-right text-[11px] tabular-nums text-muted-foreground">
        {when(s.start)} - {clock(s.end)}
      </span>
      <Restore onClick={() => void mon.restore([obsKey(s)], s.label)} label={s.label} />
    </div>
  );
}

function Group({ icon: Icon, title, hint, all, children }: { icon: typeof EyeOff; title: string; hint: string; all: () => void; children: React.ReactNode }) {
  return (
    <div className="grid gap-0.5 rounded-xl border bg-card py-2">
      <div className="flex h-8 items-center gap-2 px-4 text-sm">
        <Icon className="size-4 text-muted-foreground" />
        <span className="font-semibold">{title}</span>
        <span className="text-[11px] text-muted-foreground">{hint}</span>
        <span className="flex-1" />
        <button type="button" onClick={all} className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground">
          <RotateCcw className="size-3.5" />
          全部恢复
        </button>
      </div>
      <div className={cn(COLS, "mx-1.5 border-b px-3 pb-1.5 text-[11px] font-medium text-muted-foreground")}>
        <span>连接 · 最后的任务</span>
        <span>工作区</span>
        <span>原因</span>
        <span className="text-right">时间</span>
        <span />
      </div>
      <div className="grid px-1.5">{children}</div>
    </div>
  );
}

export default function ObsRemoved({ sessions, hidden, mon, onOpen }: { sessions: Session[]; hidden: { key: string; at: string }[]; mon: Monitor; onOpen: (id: string) => void }) {
  const r = removedObs(sessions, hidden);
  if (!r.count)
    return <p className="rounded-xl border bg-card px-4 py-6 text-center text-sm text-muted-foreground">没有移除的会话; 在 连接与任务 里悬停一行点 移除, 或勾选几行批量移除</p>;
  return (
    <div className="grid gap-3">
      {(r.scopes.length > 0 || r.manual.length > 0) && (
        <Group icon={EyeOff} title="手动移除" hint="有新动作的会话会自动回来" all={() => void mon.restore([...r.scopes.map((s) => s.key), ...r.manual.map(obsKey)], "全部手动移除的")}>
          {r.scopes.map((g) => {
            const Icon = g.scope === "oconn" ? KeyRound : FolderGit2;
            const what = `${g.scope === "oconn" ? "连接" : "工作区"} ${g.label}`;
            return (
              <div key={g.key}>
                <div className={cn(COLS, "h-9 rounded-md px-3 hover:bg-muted/50")}>
                  <span className="flex min-w-0 items-center gap-2 text-[13px]">
                    <Icon className="size-3.5 shrink-0 text-muted-foreground" />
                    <span className="truncate font-medium">{what}</span>
                    <span className="shrink-0 text-[11px] text-muted-foreground">{g.items.length} 个会话</span>
                  </span>
                  <span className="truncate text-[11px] text-muted-foreground">整组移除</span>
                  <span className="text-[11px]">{OBS_WHY[g.scope]}</span>
                  <span className="text-right text-[11px] tabular-nums text-muted-foreground">{when(g.at)}</span>
                  <Restore onClick={() => void mon.restore([g.key], what)} label={what} />
                </div>
                {g.items.map((s) => (
                  <Row key={s.id} s={s} mon={mon} onOpen={onOpen} inset />
                ))}
              </div>
            );
          })}
          {r.manual.map((s) => (
            <Row key={s.id} s={s} mon={mon} onOpen={onOpen} />
          ))}
        </Group>
      )}
      {r.auto.length > 0 && (
        <Group icon={Archive} title="自动清理" hint="结束后过了收起时间; 恢复后重新计时" all={() => void mon.restore(r.auto.map(obsKey), `${r.auto.length} 个自动清理的会话`)}>
          {r.auto.map((s) => (
            <Row key={s.id} s={s} mon={mon} onOpen={onOpen} />
          ))}
        </Group>
      )}
    </div>
  );
}
