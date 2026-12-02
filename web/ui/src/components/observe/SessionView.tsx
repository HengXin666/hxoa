// One session: the AGENTS.md chain of every repo it wrote to, skills it opened, checkpoints and the full timeline.
import * as React from "react";
import { ArrowLeft, BookOpen, ChevronRight, FileText, Flag, GitCommitHorizontal, PenLine, Plug, ScrollText, ShieldCheck, Sparkles, SquareTerminal } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Mono } from "@/components/ui/mono";
import { base, CELL, clock, fetchSession, span, VERDICT, VERIFY, when, type Chain, type ObsEvent, type Session } from "./model";

const FILTERS = { all: "全部", rules: "规则与 skill", writes: "写入与提交", ckpt: "存档点" } as const;
type Filter = keyof typeof FILTERS;

function look(e: ObsEvent): { icon: React.ReactNode; tone: string; text: string; group: Filter } {
  const k = e.class?.kind;
  if (e.op === "connect") return { icon: <Plug />, tone: "text-muted-foreground", text: `连接 ${e.ws}${e.via === "login" ? " (login)" : ""}`, group: "all" };
  if (e.op === "ckpt") return { icon: <Flag />, tone: "text-primary", text: `${e.ckpt?.phase} · ${e.ckpt?.decision}`, group: "ckpt" };
  if (e.op === "commit") return { icon: <GitCommitHorizontal />, tone: e.code ? "text-destructive" : "text-success", text: e.sha ? `提交 ${e.sha.slice(0, 7)}` : `提交 (退出码 ${e.code ?? "?"})`, group: "writes" };
  if (e.op === "gate") return { icon: <ShieldCheck />, tone: e.ok ? "text-success" : "text-destructive", text: e.ok ? "提交检查通过" : `提交检查未过: ${(e.failed ?? []).join(", ")}`, group: "writes" };
  if (e.op === "write") return { icon: <PenLine />, tone: "text-amber-600 dark:text-amber-400", text: `${e.act ?? "写入"} ${e.path}`, group: "writes" };
  const via = e.op === "exec" ? " (exec)" : e.via === "login" ? " (login 送达)" : "";
  if (k === "agents_md") return { icon: <FileText />, tone: "text-sky-600 dark:text-sky-400", text: `AGENTS.md · ${e.class?.layer}${via}`, group: "rules" };
  if (k === "rules") return { icon: <ScrollText />, tone: "text-sky-600 dark:text-sky-400", text: `rules${via}`, group: "rules" };
  if (k === "skill") return { icon: <Sparkles />, tone: "text-violet-600 dark:text-violet-400", text: `skill ${e.class?.skill} · ${e.class?.role === "skill_md" ? "SKILL.md" : e.class?.role}${via}`, group: "rules" };
  if (k === "wiki") return { icon: <BookOpen />, tone: "text-muted-foreground", text: `wiki${via}`, group: "rules" };
  return { icon: <SquareTerminal />, tone: "text-muted-foreground", text: e.op, group: "all" };
}

function ChainCard({ c }: { c: Chain }) {
  const first = new Date(c.first_write).getTime();
  return (
    <div className={cn("bg-card rounded-xl border p-4", !c.ok && "border-destructive/40")}>
      <div className="mb-3 flex items-baseline gap-2">
        <span className="font-medium">{c.repo.name || base(c.repo.root)}</span>
        <span className="text-muted-foreground text-xs">{c.repo.area}</span>
        <span className="text-muted-foreground ml-auto text-xs">
          第一次写入 {clock(c.first_write)} <Mono className="text-xs">{c.path}</Mono>
        </span>
      </div>
      <ol className="flex flex-wrap items-center gap-1.5">
        {c.layers.map((l, i) => {
          const lead = l.at ? Math.round((first - new Date(l.at).getTime()) / 60000) : null;
          return (
            <React.Fragment key={l.real}>
              {i > 0 && <ChevronRight className="text-muted-foreground size-4" />}
              <li className="bg-muted/50 flex items-center gap-2 rounded-lg px-2.5 py-1.5 text-xs" title={l.real}>
                <span className={cn("size-2.5 rounded-full", CELL[l.state].dot)} />
                <span className="font-medium">{l.layer}</span>
                <span className={CELL[l.state].text}>
                  {CELL[l.state].label}
                  {lead !== null && l.state !== "missed" && ` · 写前 ${lead < 1 ? "<1" : lead} 分`}
                </span>
              </li>
            </React.Fragment>
          );
        })}
        <li className="text-muted-foreground flex items-center gap-1.5 text-xs">
          <ChevronRight className="size-4" />
          <PenLine className="size-3.5" /> 写入
        </li>
      </ol>
    </div>
  );
}

function Section({ title, icon, children }: { title: string; icon: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="grid gap-2">
      <h2 className="flex items-center gap-1.5 text-sm font-semibold [&_svg]:size-4">
        {icon}
        {title}
      </h2>
      {children}
    </div>
  );
}

export default function SessionView({ id, onBack }: { id: string; onBack: () => void }) {
  const [s, setS] = React.useState<Session | null | undefined>(undefined);
  const [filter, setFilter] = React.useState<Filter>("all");
  React.useEffect(() => {
    let live = true;
    const load = () => fetchSession(id).then((x) => live && setS(x)).catch(() => live && setS(null));
    load();
    const t = setInterval(load, 5000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [id]);

  if (s === undefined) return <p className="text-muted-foreground text-sm">加载中</p>;
  if (s === null)
    return (
      <div className="grid gap-3">
        <Button variant="ghost" size="sm" className="w-fit" onClick={onBack}>
          <ArrowLeft /> 返回
        </Button>
        <p className="text-muted-foreground text-sm">找不到这个会话, 可能已超出日志范围</p>
      </div>
    );

  const evs = (s.events ?? []).filter((e) => filter === "all" || look(e).group === filter);
  const wsTone = (ws: string) => ["border-l-sky-500", "border-l-violet-500", "border-l-amber-500", "border-l-emerald-500"][s.workspaces.indexOf(ws) % 4];

  return (
    <section className="grid gap-5">
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="ghost" size="icon-sm" onClick={onBack} title="返回观测">
          <ArrowLeft />
        </Button>
        <div>
          <h1 className="text-xl font-semibold">{s.label}</h1>
          <p className="text-muted-foreground text-sm tabular-nums">
            {when(s.start)} - {clock(s.end)} · {span(s.start, s.end)} · 令牌 {s.tok}
          </p>
        </div>
        {s.verified && (
          <span className={cn("ml-auto flex items-center gap-1.5 text-xs", CELL[VERIFY[s.verified].state].text)}>
            <span className={cn("size-2 rounded-full", CELL[VERIFY[s.verified].state].dot)} />
            {VERIFY[s.verified].label}
          </span>
        )}
        <Badge variant={VERDICT[s.verdict].variant} className={s.verified ? "" : "ml-auto"}>
          {VERDICT[s.verdict].label}
        </Badge>
      </div>

      <div className="flex flex-wrap gap-1.5 text-xs">
        {s.workspaces.map((w) => (
          <span key={w} className={cn("bg-card rounded-md border border-l-4 px-2 py-0.5", wsTone(w))}>
            {w}
          </span>
        ))}
        <span className="text-muted-foreground ml-auto">
          读 {s.counts.read ?? 0} · exec {s.counts.exec ?? 0} · 写 {s.counts.write ?? 0} · 提交 {s.counts.commit ?? 0}
        </span>
      </div>

      <Section title="写入前的 AGENTS.md 链" icon={<FileText />}>
        {s.chains.length ? s.chains.map((c) => <ChainCard key={c.repo.root} c={c} />) : <p className="text-muted-foreground text-sm">这个会话没有写入</p>}
      </Section>

      <Section title="打开的 skill" icon={<Sparkles />}>
        {s.skills.length ? (
          <div className="grid gap-2 sm:grid-cols-2">
            {s.skills.map((k) => (
              <div key={k.scope + k.name} className="bg-card rounded-xl border px-4 py-3">
                <div className="flex items-center gap-2">
                  <span className="font-medium">{k.name}</span>
                  <span className="text-muted-foreground text-xs">{base(k.scope)}</span>
                  <Badge variant={k.order === "ok" ? "success" : "destructive"} className="ml-auto">
                    {k.order === "ok" ? "先读 SKILL.md" : k.order === "late" ? "SKILL.md 读晚了" : "没读 SKILL.md"}
                  </Badge>
                </div>
                <ul className="text-muted-foreground mt-2 space-y-0.5 text-xs">
                  {k.files.map((f) => (
                    <li key={f.path} className="flex gap-2">
                      <span className="tabular-nums">{clock(f.at)}</span>
                      <Mono className="truncate text-xs">{f.path.split(`/${k.name}/`).pop()}</Mono>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        ) : (
          <p className="text-muted-foreground text-sm">没有打开 skill</p>
        )}
      </Section>

      {s.ckpts.length > 0 && (
        <Section title="存档点" icon={<Flag />}>
          <div className="bg-card overflow-x-auto rounded-xl border">
            <table className="w-full text-sm">
              <thead>
                <tr className="text-muted-foreground border-b text-xs">
                  {["时间", "阶段", "决定", "理由", "证据", "结果"].map((h) => (
                    <th key={h} className="px-3 py-2 text-left font-medium">
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {s.ckpts.map((c, i) => (
                  <tr key={i} className="border-b last:border-0">
                    <td className="text-muted-foreground px-3 py-2 tabular-nums">{clock(c.at)}</td>
                    <td className="px-3 py-2 font-medium">{c.phase}</td>
                    <td className="px-3 py-2">{c.decision}</td>
                    <td className="text-muted-foreground px-3 py-2">{c.why}</td>
                    <td className="px-3 py-2">
                      <Mono className="text-xs">{c.evidence}</Mono>
                    </td>
                    <td className="px-3 py-2">{c.result}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Section>
      )}

      <Section title="时间线" icon={<GitCommitHorizontal />}>
        <div className="bg-muted flex w-fit rounded-lg p-0.5 text-xs">
          {(Object.keys(FILTERS) as Filter[]).map((f) => (
            <button key={f} onClick={() => setFilter(f)} className={cn("cursor-pointer rounded-md px-2.5 py-1", f === filter ? "bg-background font-medium shadow-xs" : "text-muted-foreground")}>
              {FILTERS[f]}
            </button>
          ))}
        </div>
        <ol className="bg-card rounded-xl border py-1">
          {evs.map((e, i) => {
            const l = look(e);
            return (
              <li key={i} className={cn("flex items-start gap-3 border-l-4 px-3 py-1.5 text-sm", wsTone(e.ws))}>
                <span className="text-muted-foreground w-16 shrink-0 pt-0.5 text-xs tabular-nums">{clock(e.ts)}</span>
                <span className={cn("pt-0.5 [&_svg]:size-4", l.tone)}>{l.icon}</span>
                <span className="min-w-0 flex-1">
                  <span>{l.text}</span>
                  {e.op !== "write" && e.path && e.path !== "." && <Mono className="text-muted-foreground block truncate text-xs">{e.path}</Mono>}
                  {e.op === "exec" && e.cmd && <Mono className="text-muted-foreground block truncate text-xs">$ {e.cmd}</Mono>}
                  {e.op === "ckpt" && e.ckpt?.evidence && <Mono className="text-muted-foreground block truncate text-xs">证据 {e.ckpt.evidence}</Mono>}
                </span>
                <span className="text-muted-foreground shrink-0 text-xs">{e.ws}</span>
              </li>
            );
          })}
          {!evs.length && <li className="text-muted-foreground px-4 py-4 text-center text-sm">没有这类事件</li>}
        </ol>
      </Section>
    </section>
  );
}
