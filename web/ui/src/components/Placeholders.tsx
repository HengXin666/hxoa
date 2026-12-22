// Placeholders (docs/SYNC.md 占位与懒同步): workspaces a sync client has and
// this hub lacks, and the settings rows for mapping and a mirror's fetch.
import { CloudDownload, Plus, RefreshCw } from "lucide-react";
import { api, type Mirror, type Placeholder, type WorkspaceView as WS } from "@/lib/api";
import { ago } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Switch } from "@/components/ui/switch";
import { SettingRow } from "@/components/SettingRow";

const STATE: Record<Mirror["state"], { label: string; tone: "secondary" | "outline" | "destructive" | "success" }> = {
  placeholder: { label: "占位 · 用到时同步", tone: "outline" },
  fetching: { label: "按需拉取中", tone: "secondary" },
  ready: { label: "已映射", tone: "success" },
  error: { label: "拉取失败", tone: "destructive" },
};

export function MirrorBadge({ m }: { m?: Mirror }) {
  if (!m) return null;
  const s = STATE[m.state];
  return <Badge variant={s.tone}>{s.label}</Badge>;
}

/** Sidebar block on a hub: each placeholder with a button that creates it empty. */
export function PlaceholderList({ list, run }: { list?: Placeholder[]; run: Run }) {
  if (!list?.length) return null;
  return (
    <div className="pt-4">
      <div className="text-muted-foreground flex items-center gap-1.5 px-2 pb-1 text-xs font-medium" title="同步客户端有, 这台还没有的工作区; 新建只建空目录, 第一次用到才克隆和同步">
        <CloudDownload className="size-3.5" />
        远端占位
      </div>
      {list.map((p) => (
        <div key={p.name} className="hover:bg-accent/50 flex items-center gap-2 rounded-md px-2 py-1.5">
          <div className="min-w-0 flex-1">
            <div className="truncate text-sm">{p.name}</div>
            <div className="text-muted-foreground truncate text-xs">
              {p.branch ? `${p.branch} · ` : ""}
              {ago(p.seen)}上报
            </div>
          </div>
          <Button
            size="icon-sm"
            variant="ghost"
            title={`在这台新建 ${p.name} (空目录, 用到时才同步)`}
            onClick={() => run(() => api("POST", `api/placeholders/${encodeURIComponent(p.name)}`, {}), `已新建 ${p.name}, 第一次用到时同步`)}
          >
            <Plus />
          </Button>
        </div>
      ))}
    </div>
  );
}

/** Settings rows: the mapping switch on every workspace, the fetch state on a mirror. */
export function MappingRows({ ws, run }: { ws: WS; run: Run }) {
  const m = ws.mirror;
  return (
    <>
      <SettingRow
        title="映射到远端"
        desc="默认开启, 这台连着 VPS 同步时, 把这个工作区报给 VPS, 在那边列成占位; 那边新建并第一次用到后才同步。代码不能离开本机的工作区关掉, VPS 看不到它, 也不会自动同步。"
      >
        <Switch checked={!ws.no_map} onCheckedChange={(v) => run(() => api("PATCH", `api/workspaces/${ws.id}`, { map: v }))} />
      </SettingRow>
      {m && (
        <SettingRow
          title="占位映射"
          desc={
            m.state === "ready"
              ? `从 ${m.from} 的占位新建, 已检出 ${m.used || "工作树"}, 和它同步中。`
              : m.state === "error"
                ? `按需拉取失败: ${m.error}。下次被连接用到会再试, 也可以现在重试。`
                : "从本机占位新建, 还没拉代码; 第一次被连接用到时才克隆并同步, 也可以现在就同步。"
          }
        >
          <div className="flex items-center gap-2">
            <MirrorBadge m={m} />
            {m.state !== "ready" && (
              <Button size="sm" variant="outline" disabled={m.state === "fetching"} onClick={() => run(() => api("POST", `api/workspaces/${ws.id}/mirror`, {}))}>
                <RefreshCw />
                立即同步
              </Button>
            )}
          </div>
        </SettingRow>
      )}
    </>
  );
}
