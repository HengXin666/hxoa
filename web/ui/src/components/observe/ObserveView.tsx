// Observe page: connections and their tasks, rule coverage and pstack statistics over one fetch.
import * as React from "react";
import { Mono } from "@/components/ui/mono";
import { ChipGroup, Chip } from "@hx/ui/ui/chip-group";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@hx/ui/ui/tabs";
import { Empty, EmptyDescription, EmptyTitle } from "@hx/ui/ui/empty";
import { FlowStats } from "@/components/flow/FlowView";
import BaselineBar from "./BaselineBar";
import Connections from "./Connections";
import RulesView from "./RulesView";
import { fetchSessions, RANGES, type Overview, type Range } from "./model";

export const TABS = {
  tasks: "连接与任务",
  rules: "规则覆盖",
  flow: "pstack 统计",
} as const;
export type Tab = keyof typeof TABS;

export default function ObserveView({
  range,
  agent,
  tab,
  onRange,
  onAgent,
  onTab,
  onOpen,
}: {
  range: Range;
  agent: string;
  tab: Tab;
  onRange: (r: Range) => void;
  onAgent: (a: string) => void;
  onTab: (t: Tab) => void;
  onOpen: (id: string, ep?: number) => void;
}) {
  const [data, setData] = React.useState<Overview | null>(null);
  const [err, setErr] = React.useState("");
  const load = React.useCallback(
    () =>
      fetchSessions(range)
        .then((d) => (setData(d), setErr("")))
        .catch((e) => setErr((e as Error).message)),
    [range],
  );
  React.useEffect(() => {
    load();
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  }, [load]);

  const all = data?.sessions ?? [];
  const agents = [...new Set(all.map((s) => s.label))].sort();
  const ss = agent ? all.filter((s) => s.label === agent) : all;

  return (
    <section className="grid gap-4">
      <div className="flex flex-wrap items-end gap-3">
        <div>
          <h1 className="text-xl font-semibold">观测</h1>
          <p className="text-muted-foreground mt-1 text-sm">每个连接做了哪几件事, 每件事走到哪一步, 哪里出了问题</p>
        </div>
        <ChipGroup className="ml-auto" size="sm" value={range} onValueChange={(v) => onRange(v as Range)}>
          {(Object.keys(RANGES) as Range[]).map((r) => (
            <Chip key={r} value={r}>
              {RANGES[r]}
            </Chip>
          ))}
        </ChipGroup>
      </div>

      {data && <BaselineBar baseline={data.baseline ?? {}} onChange={() => load()} />}

      {agents.length > 1 && (
        <ChipGroup size="sm" variant="outline" value={agent || "*"} onValueChange={(v) => onAgent(v === "*" ? "" : v)}>
          <Chip value="*" count={all.length}>
            全部身份
          </Chip>
          {agents.map((a) => (
            <Chip key={a} value={a} count={all.filter((s) => s.label === a).length}>
              {a}
            </Chip>
          ))}
        </ChipGroup>
      )}

      {err && <p className="text-destructive text-sm">{err}</p>}
      {data && !data.dir && <p className="bg-card text-muted-foreground rounded-xl border px-4 py-6 text-center text-sm">观测日志没有开启</p>}

      <Tabs value={tab} onValueChange={(v) => onTab(v as Tab)}>
        <TabsList variant="line">
          {(Object.keys(TABS) as Tab[]).map((t) => (
            <TabsTrigger key={t} value={t}>
              {TABS[t]}
            </TabsTrigger>
          ))}
        </TabsList>
        {data && !ss.length ? (
          <Empty variant="outline" size="compact" className="mt-3">
            <EmptyTitle>这段时间没有会话</EmptyTitle>
            <EmptyDescription>{data.baseline?.cutoff ? "清空视图之后还没有新的记录" : "换一个时间范围试试"}</EmptyDescription>
          </Empty>
        ) : (
          <>
            <TabsContent value="tasks" className="mt-3">
              <Connections sessions={ss} onOpen={onOpen} />
            </TabsContent>
            <TabsContent value="rules" className="mt-3">
              <RulesView sessions={ss} onOpen={(id) => onOpen(id)} />
            </TabsContent>
            <TabsContent value="flow" className="mt-3">
              <FlowStats sessions={ss} />
            </TabsContent>
          </>
        )}
      </Tabs>
      {data?.dir && (
        <p className="text-muted-foreground text-xs">
          日志目录 <Mono className="text-xs">{data.dir}</Mono>
        </p>
      )}
    </section>
  );
}
