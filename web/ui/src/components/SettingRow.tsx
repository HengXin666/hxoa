// One row of the workspace settings, and the row that moves a workspace to another directory.
import * as React from "react";
import { FolderInput } from "lucide-react";
import { api, type WorkspaceView as WS } from "@/lib/api";
import type { Run } from "@/pages/Dashboard";
import { useConfirm } from "@/components/confirm";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

export function SettingRow({ title, desc, children }: { title: string; desc: string; children: React.ReactNode }) {
  return (
    <div className="flex items-center gap-6 px-4 py-4">
      <div className="min-w-0 flex-1">
        <div className="text-sm font-medium">{title}</div>
        <p className="text-muted-foreground mt-1 text-sm leading-relaxed">{desc}</p>
      </div>
      {children}
    </div>
  );
}

export function WorkspacePathRow({ ws, run }: { ws: WS; run: Run }) {
  const confirm = useConfirm();
  const [path, setPath] = React.useState(ws.path);
  React.useEffect(() => setPath(ws.path), [ws.path]);
  const next = path.trim();
  const changed = next !== "" && next !== ws.path;
  async function move() {
    const ok = await confirm({
      title: `把 ${ws.name} 指向新目录?`,
      description: `${ws.path} → ${next}。连接和令牌不变, 下一次请求起就读写新目录; 目录要已经存在。`,
      confirm: "移动",
    });
    if (ok) run(() => api("PATCH", `api/workspaces/${ws.id}`, { path: next }), "已改到新目录");
  }
  return (
    <div className="grid gap-3 px-4 py-4">
      <div>
        <div className="text-sm font-medium">工作区目录</div>
        <p className="text-muted-foreground mt-1 text-sm leading-relaxed">仓库搬家后在这里改成新位置, 不用重启 hxoad。workers 的工作树会一起修好指向。</p>
      </div>
      <div className="flex items-center gap-2">
        <Input
          aria-label="工作区目录"
          className="font-mono text-xs"
          value={path}
          onChange={(e) => setPath(e.target.value)}
          onKeyDown={(e) => e.key === "Enter" && changed && move()}
        />
        <Button variant="outline" disabled={!changed} onClick={move}>
          <FolderInput />
          移动
        </Button>
      </div>
    </div>
  );
}
