// 同步到 HX-AIOA: hxoad reports every cloud-agent dispatch to AIOA's global ledger on the push AIOA registered.
// A switch and the push queue; re-reads every 10 s while visible.
import * as React from "react";
import { Badge } from "@hx/ui/ui/badge";
import { Switch } from "@hx/ui/ui/switch";
import { api, type AioaSync } from "@/lib/api";
import { ago } from "@/lib/utils";
import { Mono } from "@/components/ui/mono";
import type { Run } from "@/pages/Dashboard";

export default function AioaSyncCard({ run }: { run: Run }) {
  const [s, setS] = React.useState<AioaSync | null>(null);

  const load = React.useCallback(async () => {
    try {
      setS((await api<{ sync: AioaSync }>("GET", "api/cloud-agent/aioa-sync")).sync);
    } catch {
      // the next tick tries again; the page's own errors already show
    }
  }, []);
  React.useEffect(() => {
    load();
    const tick = () => {
      if (document.visibilityState === "visible") load();
    };
    const id = window.setInterval(tick, 10_000);
    document.addEventListener("visibilitychange", tick);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [load]);

  async function toggle(enabled: boolean) {
    await run(async () => {
      setS((await api<{ sync: AioaSync }>("PUT", "api/cloud-agent/aioa-sync", { enabled })).sync);
    }, enabled ? "AIOA 同步已打开" : "AIOA 同步已关闭");
  }

  const badge = !s ? null : !s.enabled ? (
    <Badge variant="secondary">已关闭</Badge>
  ) : !s.target ? (
    <Badge variant="outline" dot="warning">等 AIOA 登记</Badge>
  ) : s.error ? (
    <Badge variant="outline" dot="destructive">推送失败</Badge>
  ) : (
    <Badge variant="outline" dot="success">同步中</Badge>
  );

  return (
    <div className="bg-card grid gap-3 rounded-xl border p-5 text-sm">
      <div className="flex items-center gap-6">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <label htmlFor="aioa-sync-enabled" className="font-medium">
              同步到 HX-AIOA
            </label>
            {badge}
          </div>
          <p className="text-muted-foreground mt-1 leading-relaxed">派出的每条云 Agent 消息状态一变, hxoad 自己推到 AIOA 全局盘面; 派活人和云 Agent 不用做什么。走 AIOA 登记的推送, 不用另配地址和令牌。</p>
        </div>
        <Switch id="aioa-sync-enabled" checked={!!s?.enabled} disabled={!s} onCheckedChange={toggle} />
      </div>
      {s && (
        <div className="text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1 text-xs">
          <span className="min-w-0 truncate">推送 {s.target ? <Mono>{s.target}</Mono> : "AIOA 还没登记, 先排着"}</span>
          <span>
            排队 {s.queued} 条 · 已推 {s.pushed} 条 · 上次成功 {s.last_ok ? ago(new Date(s.last_ok).toISOString()) : "还没有"}
          </span>
        </div>
      )}
      {s?.error && (
        <p role="alert" className="text-destructive min-w-0 text-xs break-all">
          {s.error}
        </p>
      )}
    </div>
  );
}
