// "自上次查看以来": checkpoints, failures and file changes across every lane since the owner last looked.
import { Eye } from "lucide-react";
import { Button } from "@hx/ui/ui/button";
import { cn } from "@/lib/utils";
import type { AgentActivity } from "@/lib/api";
import { digest, type Seen } from "./model";

export default function SinceDigest({ agents, seen, onMark }: { agents: AgentActivity[]; seen: Record<string, Seen>; onMark: () => void }) {
  const t = { ckpts: 0, fails: 0, writes: 0, lanes: 0 };
  for (const a of agents) {
    const d = digest(a, seen[a.id]);
    t.ckpts += d.ckpts;
    t.fails += d.fails;
    t.writes += d.writes;
    if (d.ckpts || d.fails || d.writes) t.lanes++;
  }
  const quiet = !t.ckpts && !t.fails && !t.writes;
  const stat = (n: number, label: string, bad = false) => (
    <span className={cn("tabular-nums", n ? (bad ? "font-medium text-destructive" : "font-medium text-foreground") : "text-muted-foreground")}>
      {n} {label}
    </span>
  );
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border bg-card px-4 py-2 text-xs">
      <Eye className="size-3.5 text-muted-foreground" />
      <span className="text-muted-foreground">自上次查看以来</span>
      {quiet ? (
        <span className="text-muted-foreground">没有新变化</span>
      ) : (
        <>
          {stat(t.ckpts, "个检查点")}
          {stat(t.fails, "次失败", true)}
          {stat(t.writes, "个文件改动")}
          <span className="text-muted-foreground">来自 {t.lanes} 个 Agent</span>
        </>
      )}
      <Button variant="outline" size="xs" className="ml-auto" disabled={quiet} onClick={onMark}>
        全部标为已看
      </Button>
    </div>
  );
}
