// Global observability page: every session across all workspaces, rule coverage, skill usage and missed reads.
import * as React from "react";
import { AlertTriangle, Flag, Layers, ShieldCheck, Sparkles } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Mono } from "@/components/ui/mono";
import { base, CELL, COLUMNS, fetchSessions, RANGES, span, VERDICT, VERIFY, when, type Range, type Session } from "./model";

export function CellDot({ state, title }: { state: keyof typeof CELL; title?: string }) {
  return <span title={title ?? CELL[state].label} className={cn("inline-block size-3 rounded-full ring-2 ring-background", CELL[state].dot)} />;
}

function Stat({ icon, label, value, sub, tone }: { icon: React.ReactNode; label: string; value: React.ReactNode; sub?: string; tone?: "bad" | "ok" }) {
  return (
    <div className="bg-card flex flex-col gap-1 rounded-xl border px-4 py-3">
      <span className="text-muted-foreground flex items-center gap-1.5 text-xs [&_svg]:size-3.5">
        {icon}
        {label}
      </span>
      <span className={cn("text-2xl font-semibold tabular-nums", tone === "bad" && "text-destructive", tone === "ok" && "text-success")}>{value}</span>
      {sub && <span className="text-muted-foreground text-xs">{sub}</span>}
    </div>
  );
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
                    <Badge key={r} variant="outline" className="font-normal">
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
                {s.skills.some((k) => k.order !== "ok") && <span className="text-amber-500" title="有 skill 没先读 SKILL.md">*</span>}
              </td>
              <td className="px-2 py-2 text-center tabular-nums">{s.ckpts.length || <span className="text-muted-foreground">-</span>}</td>
              <td className="px-2 py-2 text-center">
                <CellDot state={VERIFY[s.verified ?? ""].state} title={VERIFY[s.verified ?? ""].label} />
              </td>
              <td className="px-3 py-2 text-right">
                <Badge variant={VERDICT[s.verdict].variant}>{VERDICT[s.verdict].label}</Badge>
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
    const m = new Map<string, { name: string; scope: string; sessions: number; files: number; late: number }>();
    for (const s of sessions)
      for (const k of s.skills) {
        const key = `${k.scope}\0${k.name}`;
        const r = m.get(key) ?? { name: k.name, scope: base(k.scope), sessions: 0, files: 0, late: 0 };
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
            没读: {c.layers.filter((l) => l.state === "missed").map((l) => l.layer).join(", ")} · 先写了 <Mono className="text-xs">{c.path}</Mono>
          </div>
        </li>
      ))}
    </ul>
  );
}

export default function ObserveView({ range, agent, onRange, onAgent, onOpen }: {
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
        .catch((e) => live && setErr((e as Error).message));
    load();
    const t = setInterval(load, 5000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [range]);

  const all = data?.sessions ?? [];
  const agents = [...new Set(all.map((s) => s.label))].sort();
  const ss = agent ? all.filter((s) => s.label === agent) : all;
  const writers = ss.filter((s) => s.chains.length);
  const ok = writers.filter((s) => s.verdict === "ok").length;
  const skillReads = ss.reduce((n, s) => n + s.skills.length, 0);
  const ckpts = ss.reduce((n, s) => n + s.ckpts.length, 0);
  const unverified = ss.filter((s) => s.verified === "none" || s.verified === "stale").length;

  return (
    <section className="grid gap-5">
      <div className="flex flex-wrap items-end gap-3">
        <div>
          <h1 className="text-xl font-semibold">观测</h1>
          <p className="text-muted-foreground mt-1 text-sm">所有工作区, 所有连接: 动手前读没读 AGENTS.md, rules 和 skill, 写了什么, 留没留存档点</p>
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
      {data && !data.dir && <p className="bg-card text-muted-foreground rounded-xl border px-4 py-6 text-center text-sm">观测日志没有开启</p>}

      <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <Stat icon={<Layers />} label="会话" value={ss.length} sub={`${writers.length} 个有写入`} />
        <Stat
          icon={<ShieldCheck />}
          label="按链读完再写"
          value={writers.length ? `${Math.round((ok / writers.length) * 100)}%` : "-"}
          sub={writers.length ? `${ok} / ${writers.length} 个写入会话` : "还没有写入"}
          tone={writers.length ? (ok === writers.length ? "ok" : "bad") : undefined}
        />
        <Stat icon={<Sparkles />} label="打开的 skill" value={skillReads} sub={`${new Set(ss.flatMap((s) => s.skills.map((k) => k.name))).size} 个不同的 skill`} />
        <Stat icon={<Flag />} label="存档点" value={ckpts} sub={unverified ? `${unverified} 个会话写后没 verify (只记录)` : "hxoa ckpt 上报"} />
      </div>

      <div className="grid gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">规则覆盖</h2>
          <Legend />
        </div>
        {ss.length ? <Matrix sessions={ss} onOpen={onOpen} /> : <p className="bg-card text-muted-foreground rounded-xl border px-4 py-6 text-center text-sm">这段时间没有会话</p>}
      </div>

      <div className="grid gap-4 md:grid-cols-2">
        <div className="bg-card rounded-xl border p-4">
          <h2 className="mb-3 flex items-center gap-1.5 text-sm font-semibold">
            <Sparkles className="size-4" /> skill 使用
          </h2>
          <SkillRank sessions={ss} />
        </div>
        <div className="bg-card rounded-xl border p-4">
          <h2 className="mb-2 flex items-center gap-1.5 text-sm font-semibold">
            <AlertTriangle className="size-4" /> 写之前漏读
          </h2>
          <Missed sessions={ss} onOpen={onOpen} />
        </div>
      </div>
      {data?.dir && <p className="text-muted-foreground text-xs">日志目录 <Mono className="text-xs">{data.dir}</Mono></p>}
    </section>
  );
}
