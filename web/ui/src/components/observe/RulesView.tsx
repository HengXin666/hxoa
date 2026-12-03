// Rule coverage tab: AGENTS.md chain per session, skills opened and missed reads.
import * as React from "react";
import { AlertTriangle, Sparkles } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { cn } from "@/lib/utils";
import { Mono } from "@/components/ui/mono";
import { base, CELL, COLUMNS, span, VERDICT, VERIFY, when, type Session } from "./model";

const VERDICT_DOT = {
  success: "success",
  destructive: "destructive",
  secondary: "muted",
  outline: "muted",
} as const;

export function CellDot({ state, title }: { state: keyof typeof CELL; title?: string }) {
  return <span title={title ?? CELL[state].label} className={cn("inline-block size-3 rounded-full ring-2 ring-background", CELL[state].dot)} />;
}

function Legend() {
  return (
    <div className="text-muted-foreground flex flex-wrap gap-x-4 gap-y-1 text-xs">
      {(Object.keys(CELL) as (keyof typeof CELL)[]).map((k) => (
        <span key={k} className="flex items-center gap-1.5">
          <CellDot state={k} />
          {CELL[k].label}
        </span>
      ))}
    </div>
  );
}

function Matrix({ sessions, onOpen }: { sessions: Session[]; onOpen: (id: string) => void }) {
  return (
    <div className="bg-card overflow-x-auto rounded-xl border">
      <table className="w-full text-sm">
        <thead>
          <tr className="text-muted-foreground border-b text-xs">
            <th className="px-3 py-2 text-left font-medium">会话</th>
            <th className="px-3 py-2 text-left font-medium">碰过的仓库</th>
            {COLUMNS.map((c) => (
              <th key={c.key} title={c.hint} className="px-2 py-2 text-center font-medium">
                {c.label}
              </th>
            ))}
            <th className="px-2 py-2 text-center font-medium">skill</th>
            <th className="px-2 py-2 text-center font-medium">存档点</th>
            <th className="px-2 py-2 text-center font-medium" title="规则 (只记录不拦截): 最后一次写入之后要有 phase 为 verify 的存档点">
              verify
            </th>
            <th className="px-3 py-2 text-right font-medium">结论</th>
          </tr>
        </thead>
        <tbody>
          {sessions.map((s) => (
            <tr key={s.id} onClick={() => onOpen(s.id)} className="hover:bg-accent/60 cursor-pointer border-b last:border-0">
              <td className="px-3 py-2">
                <div className="font-medium">{s.label}</div>
                <div className="text-muted-foreground text-xs tabular-nums">
                  {when(s.start)} · {span(s.start, s.end)}
                </div>
              </td>
              <td className="max-w-56 px-3 py-2">
                <div className="flex flex-wrap gap-1">
                  {(s.repos.length ? s.repos.map((r) => base(r)) : s.workspaces).slice(0, 4).map((r) => (
                    <Badge key={r} variant="outline">
                      {r}
                    </Badge>
                  ))}
                  {s.repos.length > 4 && <span className="text-muted-foreground text-xs">+{s.repos.length - 4}</span>}
                </div>
              </td>
              {COLUMNS.map((c) => (
                <td key={c.key} className="px-2 py-2 text-center">
                  <CellDot state={s.cells[c.key] ?? "none"} title={`${c.hint}: ${CELL[s.cells[c.key] ?? "none"].label}`} />
                </td>
              ))}
              <td className="px-2 py-2 text-center tabular-nums">
                {s.skills.length || <span className="text-muted-foreground">-</span>}
                {s.skills.some((k) => k.order !== "ok") && (
                  <span className="text-amber-500" title="有 skill 没先读 SKILL.md">
                    *
                  </span>
                )}
              </td>
              <td className="px-2 py-2 text-center tabular-nums">{s.ckpts.length || <span className="text-muted-foreground">-</span>}</td>
              <td className="px-2 py-2 text-center">
                <CellDot state={VERIFY[s.verified ?? ""].state} title={VERIFY[s.verified ?? ""].label} />
              </td>
              <td className="px-3 py-2 text-right">
                <Badge variant="outline" dot={VERDICT_DOT[VERDICT[s.verdict].variant]}>
                  {VERDICT[s.verdict].label}
                </Badge>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function SkillRank({ sessions }: { sessions: Session[] }) {
  const rows = React.useMemo(() => {
    const m = new Map<
      string,
      {
        name: string;
        scope: string;
        sessions: number;
        files: number;
        late: number;
      }
    >();
    for (const s of sessions)
      for (const k of s.skills) {
        const key = `${k.scope}\0${k.name}`;
        const r = m.get(key) ?? {
          name: k.name,
          scope: base(k.scope),
          sessions: 0,
          files: 0,
          late: 0,
        };
        r.sessions += 1;
        r.files += k.files.length;
        r.late += k.order === "ok" ? 0 : 1;
        m.set(key, r);
      }
    return [...m.values()].sort((a, b) => b.sessions - a.sessions || b.files - a.files);
  }, [sessions]);
  const max = Math.max(1, ...rows.map((r) => r.sessions));
  if (!rows.length) return <p className="text-muted-foreground px-1 py-4 text-sm">这段时间没有会话打开过 skill</p>;
  return (
    <ul className="space-y-2.5">
      {rows.slice(0, 12).map((r) => (
        <li key={r.scope + r.name} className="grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1">
          <span className="truncate text-sm">
            <span className="font-medium">{r.name}</span>
            <span className="text-muted-foreground text-xs"> · {r.scope}</span>
            {r.late > 0 && (
              <span className="ml-1.5 text-xs text-amber-600 dark:text-amber-400" title="没先读 SKILL.md 就读了引用文件, 或只读了引用文件">
                {r.late} 次跳过 SKILL.md
              </span>
            )}
          </span>
          <span className="text-muted-foreground text-xs tabular-nums">
            {r.sessions} 会话 · {r.files} 文件
          </span>
          <span className="bg-muted col-span-2 h-1.5 overflow-hidden rounded-full">
            <span className="bg-primary block h-full rounded-full" style={{ width: `${(r.sessions / max) * 100}%` }} />
          </span>
        </li>
      ))}
    </ul>
  );
}

function Missed({ sessions, onOpen }: { sessions: Session[]; onOpen: (id: string) => void }) {
  const rows = sessions.flatMap((s) => s.chains.filter((c) => !c.ok).map((c) => ({ s, c })));
  if (!rows.length) return <p className="text-success px-1 py-4 text-sm">每次写入前, 链上的 AGENTS.md 都读过了</p>;
  return (
    <ul className="divide-y">
      {rows.slice(0, 10).map(({ s, c }) => (
        <li key={s.id + c.repo.root} onClick={() => onOpen(s.id)} className="hover:bg-accent/60 -mx-2 cursor-pointer rounded-md px-2 py-2">
          <div className="flex items-center gap-2 text-sm">
            <span className="font-medium">{c.repo.name || base(c.repo.root)}</span>
            <span className="text-muted-foreground text-xs">
              {s.label} · {when(c.first_write)}
            </span>
          </div>
          <div className="text-muted-foreground mt-0.5 text-xs">
            没读:{" "}
            {c.layers
              .filter((l) => l.state === "missed")
              .map((l) => l.layer)
              .join(", ")}{" "}
            · 先写了 <Mono className="text-xs">{c.path}</Mono>
          </div>
        </li>
      ))}
    </ul>
  );
}

export default function RulesView({ sessions, onOpen }: { sessions: Session[]; onOpen: (id: string) => void }) {
  return (
    <div className="grid gap-5">
      <div className="grid gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">规则覆盖</h2>
          <Legend />
        </div>
        {sessions.length ? (
          <Matrix sessions={sessions} onOpen={onOpen} />
        ) : (
          <p className="bg-card text-muted-foreground rounded-xl border px-4 py-6 text-center text-sm">没有会话</p>
        )}
      </div>
      <div className="grid gap-4 md:grid-cols-2">
        <div className="bg-card rounded-xl border p-4">
          <h2 className="mb-3 flex items-center gap-1.5 text-sm font-semibold">
            <Sparkles className="size-4" /> skill 使用
          </h2>
          <SkillRank sessions={sessions} />
        </div>
        <div className="bg-card rounded-xl border p-4">
          <h2 className="mb-2 flex items-center gap-1.5 text-sm font-semibold">
            <AlertTriangle className="size-4" /> 写之前漏读
          </h2>
          <Missed sessions={sessions} onOpen={onOpen} />
        </div>
      </div>
    </div>
  );
}
