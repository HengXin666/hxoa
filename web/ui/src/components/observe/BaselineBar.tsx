// Display baseline: hide everything before a stored cutoff, lock it, or show history again.
import { Eraser, History, Lock, LockOpen } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@hx/ui/ui/button";
import { ConfirmDialog } from "@hx/ui/ui/confirm-dialog";
import { setBaseline, when, type Baseline } from "./model";

export default function BaselineBar({ baseline, onChange }: { baseline: Baseline; onChange: (b: Baseline) => void }) {
  const act = (a: Parameters<typeof setBaseline>[0]) =>
    setBaseline(a)
      .then(onChange)
      .catch((e) => toast.error((e as Error).message));
  const clear = (
    <ConfirmDialog
      trigger={
        <Button size="sm" variant="outline" disabled={baseline.locked}>
          <Eraser /> 清空视图
        </Button>
      }
      title="清空视图"
      description="观测页从现在起只显示新的记录。旧记录仍留在日志里, 随时可以恢复显示。"
      confirmLabel="清空"
      onConfirm={() => act("clear")}
    />
  );
  if (!baseline.cutoff)
    return (
      <div className="text-muted-foreground flex flex-wrap items-center gap-2 text-xs">
        <History className="size-3.5" /> 显示全部历史
        <span className="ml-auto">{clear}</span>
      </div>
    );
  return (
    <div className="bg-muted/50 flex flex-wrap items-center gap-2 rounded-lg border px-3 py-1.5 text-xs">
      {baseline.locked ? <Lock className="size-3.5" /> : <History className="size-3.5" />}
      <span>
        只显示 <span className="font-medium tabular-nums">{when(baseline.cutoff)}</span> 之后的记录, 之前的仍保存在日志里
        {baseline.locked && " · 已锁定"}
      </span>
      <span className="ml-auto flex gap-1.5">
        {clear}
        <Button size="sm" variant="ghost" disabled={baseline.locked} onClick={() => act("show")} title={baseline.locked ? "先解锁" : undefined}>
          <History /> 恢复显示历史
        </Button>
        <Button size="sm" variant="ghost" onClick={() => act(baseline.locked ? "unlock" : "lock")} title="锁定后不能清空或恢复, 防止误操作">
          {baseline.locked ? <LockOpen /> : <Lock />}
          {baseline.locked ? "解锁" : "锁定"}
        </Button>
      </span>
    </div>
  );
}
