// Event rows of a session: icon, time and what happened, failures marked.
import * as React from "react";
import {
  AlertTriangle,
  BookOpen,
  FileText,
  Flag,
  GitCommitHorizontal,
  PenLine,
  Plug,
  ScrollText,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  SquareTerminal,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { Mono } from "@/components/ui/mono";
import { clock, type ObsEvent } from "./model";

export const FILTERS = {
  all: "全部",
  rules: "规则与 skill",
  writes: "写入与提交",
  ckpt: "存档点",
} as const;
export type Filter = keyof typeof FILTERS;

export function look(e: ObsEvent): {
  icon: React.ReactNode;
  tone: string;
  text: string;
  group: Filter;
} {
  const k = e.class?.kind;
  if (e.op === "connect")
    return {
      icon: <Plug />,
      tone: "text-muted-foreground",
      text: `连接 ${e.ws}${e.via === "login" ? " (login)" : ""}`,
      group: "all",
    };
  if (e.op === "ckpt")
    return {
      icon: <Flag />,
      tone: "text-primary",
      text: `${e.ckpt?.phase} · ${e.ckpt?.decision}`,
      group: "ckpt",
    };
  if (e.op === "commit")
    return {
      icon: <GitCommitHorizontal />,
      tone: e.code ? "text-destructive" : "text-success",
      text: e.sha ? `提交 ${e.sha.slice(0, 7)}` : `提交 (退出码 ${e.code ?? "?"})`,
      group: "writes",
    };
  if (e.op === "gate")
    return {
      icon: <ShieldCheck />,
      tone: e.ok ? "text-success" : "text-destructive",
      text: e.ok ? "提交检查通过" : `提交检查未过: ${(e.failed ?? []).join(", ")}`,
      group: "writes",
    };
  if (e.op === "pstack")
    return {
      icon: <ShieldAlert />,
      tone: e.via === "hint" ? "text-amber-600 dark:text-amber-400" : "text-destructive",
      text: `pstack ${e.via === "hint" ? "提示" : "拒绝"}: ${PSTACK_RULE[e.act ?? ""] ?? e.act}${e.path ? ` ${e.path}` : ""}`,
      group: "writes",
    };
  if (e.op === "conflict")
    return {
      icon: <AlertTriangle />,
      tone: "text-destructive",
      text: `写入冲突 ${e.path}`,
      group: "writes",
    };
  if (e.op === "run")
    return {
      icon: <SquareTerminal />,
      tone: e.code ? "text-destructive" : "text-muted-foreground",
      text: `${RUN[e.act ?? ""] ?? e.act}${e.code ? ` 失败 (退出码 ${e.code})` : ""}`,
      group: "writes",
    };
  if (e.op === "write")
    return {
      icon: <PenLine />,
      tone: "text-amber-600 dark:text-amber-400",
      text: `${e.act ?? "写入"} ${e.path}`,
      group: "writes",
    };
  const via = e.op === "exec" ? " (exec)" : e.via === "login" ? " (login 送达)" : "";
  if (k === "agents_md")
    return {
      icon: <FileText />,
      tone: "text-sky-600 dark:text-sky-400",
      text: `AGENTS.md · ${e.class?.layer}${via}`,
      group: "rules",
    };
  if (k === "rules")
    return {
      icon: <ScrollText />,
      tone: "text-sky-600 dark:text-sky-400",
      text: `rules${via}`,
      group: "rules",
    };
  if (k === "skill")
    return {
      icon: <Sparkles />,
      tone: "text-violet-600 dark:text-violet-400",
      text: `skill ${e.class?.skill} · ${e.class?.role === "skill_md" ? "SKILL.md" : e.class?.role}${via}`,
      group: "rules",
    };
  if (k === "wiki")
    return {
      icon: <BookOpen />,
      tone: "text-muted-foreground",
      text: `wiki${via}`,
      group: "rules",
    };
  return {
    icon: <SquareTerminal />,
    tone: "text-muted-foreground",
    text: e.op,
    group: "all",
  };
}

const PSTACK_RULE: Record<string, string> = {
  mode: "记 mode 之前写入",
  push_main: "直推主分支",
  pr_issue: "PR 没引用 issue",
};

const RUN: Record<string, string> = {
  verify: "检查",
  ship: "推送",
  commit: "提交命令",
};

export const failed = (e: ObsEvent) => (e.code ?? 0) !== 0 || e.ok === false || e.op === "conflict" || e.op === "pstack";

export function EventList({ events, showWs }: { events: ObsEvent[]; showWs?: boolean }) {
  if (!events.length) return <p className="text-muted-foreground px-4 py-3 text-center text-sm">没有这类事件</p>;
  return (
    <ol className="py-1">
      {events.map((e, i) => {
        const l = look(e);
        return (
          <li key={i} className="hover:bg-muted/40 flex items-start gap-3 px-4 py-1.5 text-sm">
            <span className="text-muted-foreground w-16 shrink-0 pt-0.5 text-xs tabular-nums">{clock(e.ts)}</span>
            <span className={cn("pt-0.5 [&_svg]:size-4", l.tone)}>{l.icon}</span>
            <span className="min-w-0 flex-1">
              <span className={cn(failed(e) && "text-destructive")}>{l.text}</span>
              {e.op !== "write" && e.op !== "conflict" && e.path && e.path !== "." && (
                <Mono className="text-muted-foreground block truncate text-xs">{e.path}</Mono>
              )}
              {(e.op === "exec" || e.op === "run" || e.op === "pstack") && e.cmd && (
                <Mono className="text-muted-foreground block truncate text-xs">$ {e.cmd}</Mono>
              )}
              {e.op === "ckpt" && e.ckpt?.evidence && <Mono className="text-muted-foreground block truncate text-xs">证据 {e.ckpt.evidence}</Mono>}
            </span>
            {showWs && <span className="text-muted-foreground shrink-0 text-xs">{e.ws}</span>}
          </li>
        );
      })}
    </ol>
  );
}
