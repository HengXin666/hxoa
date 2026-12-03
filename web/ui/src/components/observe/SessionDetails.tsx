// Rule details of a session: the AGENTS.md chain per repo, skills it opened and its checkpoints.
import * as React from "react";
import { ChevronRight, FileText, Flag, PenLine, Sparkles } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { cn } from "@/lib/utils";
import { Mono } from "@/components/ui/mono";
import { base, CELL, clock, type Chain, type Session } from "./model";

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

export function Section({ title, icon, children }: { title: string; icon: React.ReactNode; children: React.ReactNode }) {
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

export default function SessionDetails({ s }: { s: Session }) {
  return (
    <div className="grid gap-5">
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
                  <Badge variant="outline" dot={k.order === "ok" ? "success" : "destructive"} className="ml-auto">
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
    </div>
  );
}
