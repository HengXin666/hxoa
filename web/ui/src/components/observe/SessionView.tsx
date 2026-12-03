// One connection as a story: the tasks it did in order, each with its steps, outcome and problems.
import * as React from "react";
import { AlertTriangle, ArrowLeft, ChevronDown, ListChecks, ScrollText } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { Alert, AlertDescription, AlertTitle } from "@hx/ui/ui/alert";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@hx/ui/ui/collapsible";
import { ChipGroup, Chip } from "@hx/ui/ui/chip-group";
import { cn } from "@/lib/utils";
import { LABEL, Strip } from "@/components/flow/FlowView";
import { EventList, FILTERS, look, type Filter } from "./EventList";
import SessionDetails from "./SessionDetails";
import { EpisodeTrack, problemLabels } from "./Connections";
import { clock, fetchSession, OUTCOME, PROBLEM, problemCount, span, VERDICT, when, type Episode, type ObsEvent, type Session } from "./model";

function EpisodeCard({
  s,
  e,
  i,
  open,
  onToggle,
  tone,
}: {
  s: Session;
  e: Episode;
  i: number;
  open: boolean;
  onToggle: (o: boolean) => void;
  tone: (ws: string) => string;
}) {
  const [filter, setFilter] = React.useState<Filter>("all");
  const ref = React.useRef<HTMLDivElement>(null);
  const evs: ObsEvent[] = (s.events ?? []).slice(e.from, e.to);
  const shown = evs.filter((x) => filter === "all" || look(x).group === filter);
  const last = s.active && i === s.episodes.length - 1;
  React.useEffect(() => {
    if (open) ref.current?.scrollIntoView({ block: "nearest" });
  }, [open]);
  return (
    <Collapsible open={open} onOpenChange={onToggle}>
      <div ref={ref} className={cn("bg-card rounded-xl border", e.problems.length > 0 && "border-destructive/40")}>
        <CollapsibleTrigger className="hover:bg-accent/40 grid w-full cursor-pointer gap-2 rounded-xl px-4 py-3 text-left">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="bg-muted flex size-6 shrink-0 items-center justify-center rounded-full text-xs font-medium tabular-nums">{i + 1}</span>
            <span className="min-w-0 flex-1 truncate font-medium">{e.title}</span>
            {last && (
              <Badge variant="outline" dot="success" live>
                进行中
              </Badge>
            )}
            <Badge variant="outline" dot={OUTCOME[e.outcome].dot}>
              {OUTCOME[e.outcome].label}
            </Badge>
            {e.problems.length > 0 && (
              <Badge variant="destructive">
                <AlertTriangle /> {e.problems.length}
              </Badge>
            )}
            <ChevronDown className={cn("text-muted-foreground size-4 transition-transform", open && "rotate-180")} />
          </div>
          <div className="text-muted-foreground flex flex-wrap gap-x-3 text-xs tabular-nums">
            <span>
              {clock(e.start)} - {clock(e.end)} · {span(e.start, e.end)}
            </span>
            {e.playbook && <span>playbook {e.playbook}</span>}
            {e.repos.length > 0 && <span>{e.repos.join(", ")}</span>}
            <span>
              读 {(e.counts.read ?? 0) + (e.counts.exec ?? 0)} · 写 {e.counts.write ?? 0} · 检查 {e.counts.run ?? 0}
              {e.commits?.length ? ` · 提交 ${e.commits.join(" ")}` : ""}
            </span>
          </div>
          {e.steps.length > 0 && (
            <div className="grid gap-1">
              <Strip steps={e.steps} />
              <div className="text-muted-foreground flex flex-wrap gap-1 text-xs">
                {e.steps.map((st, k) => (
                  <span key={k} className={cn(st.fail && "text-destructive")}>
                    {k > 0 && "→ "}
                    {LABEL[st.stage]}
                    {st.fail ? ` (失败 ${st.fail})` : ""}
                  </span>
                ))}
              </div>
            </div>
          )}
          {!open && e.problems.length > 0 && <p className="text-destructive text-xs">{problemLabels(e).join(" · ")}</p>}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <div className="grid gap-3 border-t px-4 py-3">
            {e.problems.length > 0 && (
              <Alert variant="destructive">
                <AlertTriangle />
                <AlertTitle>这个任务里的问题</AlertTitle>
                <AlertDescription>
                  <ul className="grid gap-0.5">
                    {e.problems.map((p, k) => (
                      <li key={k}>
                        <span className="tabular-nums">{clock(p.at)}</span> {PROBLEM[p.kind] ?? p.kind}
                        {p.detail && <span className="text-muted-foreground"> · {p.detail}</span>}
                      </li>
                    ))}
                  </ul>
                </AlertDescription>
              </Alert>
            )}
            <ChipGroup size="sm" value={filter} onValueChange={(v) => setFilter(v as Filter)}>
              {(Object.keys(FILTERS) as Filter[]).map((f) => (
                <Chip key={f} value={f} count={evs.filter((x) => f === "all" || look(x).group === f).length}>
                  {FILTERS[f]}
                </Chip>
              ))}
            </ChipGroup>
            <div className="-mx-4 max-h-[28rem] overflow-y-auto">
              <EventList events={shown} tone={tone} />
            </div>
          </div>
        </CollapsibleContent>
      </div>
    </Collapsible>
  );
}

export default function SessionView({ id, ep, onBack, onEpisode }: { id: string; ep?: number; onBack: () => void; onEpisode: (ep?: number) => void }) {
  const [s, setS] = React.useState<Session | null | undefined>(undefined);
  const [details, setDetails] = React.useState(false);
  React.useEffect(() => {
    let live = true;
    const load = () =>
      fetchSession(id)
        .then((x) => live && setS(x))
        .catch(() => live && setS(null));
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
        <p className="text-muted-foreground text-sm">找不到这个会话, 可能已超出日志范围或在清空视图之前</p>
      </div>
    );

  const wsTone = (ws: string) => ["border-l-sky-500", "border-l-violet-500", "border-l-amber-500", "border-l-emerald-500"][s.workspaces.indexOf(ws) % 4];
  const problems = problemCount(s);

  return (
    <section className="grid gap-5">
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="ghost" size="icon-sm" onClick={onBack} title="返回观测">
          <ArrowLeft />
        </Button>
        <div className="min-w-0">
          <h1 className="flex items-center gap-2 text-xl font-semibold">
            {s.label}
            <Badge variant="outline" dot={s.active ? "success" : "muted"} live={s.active}>
              {s.active ? "活跃" : "已结束"}
            </Badge>
          </h1>
          <p className="text-muted-foreground text-sm tabular-nums">
            {when(s.start)} - {clock(s.end)} · {span(s.start, s.end)} · {s.workspaces.join(", ")} · 令牌 {s.tok}
          </p>
        </div>
        <div className="ml-auto flex items-center gap-2">
          <Badge
            variant="outline"
            dot={VERDICT[s.verdict].variant === "destructive" ? "destructive" : VERDICT[s.verdict].variant === "success" ? "success" : "muted"}
          >
            {VERDICT[s.verdict].label}
          </Badge>
          {problems > 0 && (
            <Badge variant="destructive">
              <AlertTriangle /> {problems} 个问题
            </Badge>
          )}
        </div>
      </div>

      <div className="grid gap-2">
        <h2 className="flex items-center gap-1.5 text-sm font-semibold">
          <ListChecks className="size-4" /> 做了 {s.episodes.length} 件事
          <span className="text-muted-foreground font-normal">· 按空闲超过 10 分钟, 提交后再动手, 重新进入 pstack 切分</span>
        </h2>
        <EpisodeTrack s={s} current={ep} onOpen={(_, i) => onEpisode(i === ep ? undefined : i)} />
      </div>

      <div className="grid gap-2">
        {s.episodes.map((e, i) => (
          <EpisodeCard key={i} s={s} e={e} i={i} open={ep === i} onToggle={(o) => onEpisode(o ? i : undefined)} tone={wsTone} />
        ))}
      </div>

      <Collapsible open={details} onOpenChange={setDetails}>
        <CollapsibleTrigger className="text-muted-foreground hover:text-foreground flex cursor-pointer items-center gap-1.5 text-sm font-semibold">
          <ScrollText className="size-4" /> 规则与 skill 细节
          <ChevronDown className={cn("size-4 transition-transform", details && "rotate-180")} />
        </CollapsibleTrigger>
        <CollapsibleContent className="pt-3">
          <SessionDetails s={s} />
        </CollapsibleContent>
      </Collapsible>
    </section>
  );
}
