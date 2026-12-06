// Shown when no agent has touched any workspace yet; explains how to tell parallel agents apart.
import { Radar } from "lucide-react";

export default function EmptyState() {
  return (
    <div className="flex flex-col items-center gap-4 rounded-xl border border-dashed bg-card/50 px-6 py-14 text-center">
      <span className="flex size-12 items-center justify-center rounded-full bg-muted">
        <Radar className="size-6 text-muted-foreground" />
      </span>
      <div className="space-y-1">
        <h2 className="text-base font-semibold">还没有 Agent 在干活</h2>
        <p className="max-w-md text-sm text-muted-foreground">Agent 通过 hxoa 连上工作区后, 它读写的文件, 跑的命令和检查点会实时出现在这里。</p>
      </div>
      <div className="w-full max-w-md space-y-2 rounded-lg bg-muted/60 p-4 text-left text-xs">
        <p className="text-muted-foreground">并行的子 Agent 共用一个令牌时, 给每个起个名字, 它们就会分开显示:</p>
        <pre className="overflow-x-auto rounded-md bg-background px-3 py-2 font-mono text-[12px] leading-5 ring-1 ring-inset ring-border">
          {"export HXOA_AGENT=ui-worker\n# 或者单条命令\nhxoa --as ui-worker exec 'npm run build'"}
        </pre>
        <p className="text-muted-foreground">
          再用 <code className="font-mono text-foreground">hxoa ckpt plan "步骤一; 步骤二"</code> 写下计划, 就能看到进度。
        </p>
      </div>
    </div>
  );
}
