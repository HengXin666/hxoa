// One BotArk gateway's groups: which ones agents may dispatch, their accounts with quota, and the agents on them.
import * as React from "react";
import { Lock, RefreshCw, Users } from "lucide-react";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@hx/ui/ui/alert";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { Checkbox } from "@hx/ui/ui/checkbox";
import { Empty, EmptyDescription, EmptyMedia, EmptyTitle } from "@hx/ui/ui/empty";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { api, type CloudAccount, type CloudGateway, type CloudGroup, type CloudWorkspace } from "@/lib/api";
import { ago, useMinute } from "@/lib/utils";
import { QuotaMeter } from "./QuotaMeter";
import { AgentList } from "./AgentList";

const STATUS: Record<string, { label: string; dot: "success" | "warning" | "destructive" | "muted" }> = {
  active: { label: "正常", dot: "success" },
  ok: { label: "正常", dot: "success" },
  normal: { label: "正常", dot: "success" },
  enabled: { label: "正常", dot: "success" },
  limited: { label: "受限", dot: "warning" },
  cooldown: { label: "冷却中", dot: "warning" },
  paused: { label: "已暂停", dot: "muted" },
  disabled: { label: "已停用", dot: "muted" },
  expired: { label: "已过期", dot: "destructive" },
  banned: { label: "已封禁", dot: "destructive" },
  error: { label: "异常", dot: "destructive" },
};

export function statusOf(s: string) {
  return STATUS[s.toLowerCase()] ?? { label: s || "未知", dot: "warning" as const };
}

/** The allowlist to PUT after one group's box flips: null once every group is allowed */
export function nextAllowlist(groups: CloudGroup[], id: string, on: boolean): string[] | null {
  const ids = groups.filter((g) => (g.id === id ? on : g.allowed)).map((g) => g.id);
  return ids.length === groups.length ? null : ids;
}

export default function CloudGroupsView({ gateway }: { gateway: CloudGateway }) {
  const [ws, setWs] = React.useState<CloudWorkspace | null>(null);
  const [err, setErr] = React.useState("");
  const [loading, setLoading] = React.useState(false);
  const [saving, setSaving] = React.useState<string | null>(null);
  const [saveErr, setSaveErr] = React.useState("");
  useMinute();
  const top = React.useRef<HTMLDivElement>(null);
  // a deep link or a click on the gateway row lands here, below the add form
  React.useEffect(() => {
    const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    top.current?.scrollIntoView({ block: "start", behavior: still ? "auto" : "smooth" });
  }, []);
  const base = `api/cloud-agent/gateways/${encodeURIComponent(gateway.id)}`;

  const load = React.useCallback(
    async (refresh = false, quiet = false) => {
      if (!quiet) setLoading(true);
      if (!quiet) setErr("");
      try {
        setWs(await api<CloudWorkspace>("GET", `${base}/workspace${refresh ? "?refresh=1" : ""}`));
        if (quiet) setErr("");
      } catch (e) {
        if (!quiet) setErr((e as Error).message);
      } finally {
        if (!quiet) setLoading(false);
      }
    },
    [base],
  );
  React.useEffect(() => {
    setWs(null);
    load();
  }, [load]);
  // hxoad keeps quota fresh (a settled turn reads it again), so a quiet re-read while visible costs BotArk nothing extra
  React.useEffect(() => {
    const tick = () => {
      if (document.visibilityState === "visible") load(false, true);
    };
    const id = window.setInterval(tick, 30_000);
    document.addEventListener("visibilitychange", tick);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [load]);

  async function put(groups: string[] | null, key: string) {
    setSaving(key);
    setSaveErr("");
    try {
      setWs(await api<CloudWorkspace>("PUT", `${base}/groups`, { groups }));
    } catch (e) {
      setSaveErr((e as Error).message);
    } finally {
      setSaving(null);
    }
  }

  // a reconnect may move an agent to a new session; patch just that agent
  const onSession = React.useCallback((agent: string, session: string) => {
    const patch = (g: CloudGroup) => ({ ...g, agents: g.agents.map((x) => (x.id === agent ? { ...x, reconnect_session: session } : x)) });
    setWs((p) => p && { ...p, groups: p.groups.map(patch), ungrouped: patch(p.ungrouped) });
  }, []);

  const groups = ws?.groups ?? [];
  const allowed = groups.filter((g) => g.allowed).length;
  const all = allowed === groups.length;
  const ungrouped = ws?.ungrouped && (ws.ungrouped.accounts.length > 0 || ws.ungrouped.agents.length > 0) ? ws.ungrouped : null;

  return (
    <div ref={top} className="bg-card grid scroll-mt-4 gap-4 rounded-xl border p-5 text-sm" aria-busy={loading}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="font-medium">{gateway.name} 的分组与额度</h2>
        {ws && groups.length > 0 && (
          <Badge variant="outline" dot={all ? "success" : "warning"}>
            {all ? "全部分组可调度" : `限定 ${allowed} / ${groups.length} 个分组`}
          </Badge>
        )}
        <div className="ml-auto flex items-center gap-2">
          {ws && (
            <span className="text-muted-foreground text-xs" title={new Date(ws.quota_at * 1000).toLocaleString()}>
              额度获取于 {ago(new Date(ws.quota_at * 1000).toISOString())}
            </span>
          )}
          <Button size="sm" variant="outline" disabled={loading} onClick={() => load(true)}>
            <RefreshCw className={loading ? "motion-safe:animate-spin" : undefined} />
            刷新额度
          </Button>
        </div>
      </div>
      <p className="text-muted-foreground leading-relaxed">
        勾选的分组才允许 Agent 经 hxoa cloud 和 A2A 调度; 都不限定时全部分组可用。锁定远程的账号只能在 BotArk 本机用。
      </p>

      {err && (
        <Alert variant="destructive">
          <AlertTitle>读不到这条网关的分组</AlertTitle>
          <AlertDescription className="[overflow-wrap:anywhere]">{err}</AlertDescription>
          <AlertAction>
            <Button size="sm" variant="outline" onClick={() => load()}>
              重试
            </Button>
          </AlertAction>
        </Alert>
      )}
      {ws?.quota_error && (
        <Alert variant="warning">
          <AlertTitle>额度没有全部取到</AlertTitle>
          <AlertDescription className="[overflow-wrap:anywhere]">{ws.quota_error}</AlertDescription>
        </Alert>
      )}
      {saveErr && (
        <p role="alert" className="text-destructive min-w-0 text-sm [overflow-wrap:anywhere]">
          改调度范围失败: {saveErr}
        </p>
      )}

      {!ws ? (
        !err && <Skeleton className="h-48 w-full" />
      ) : groups.length === 0 && !ungrouped ? (
        <Empty size="compact" variant="muted">
          <EmptyMedia variant="icon">
            <Users />
          </EmptyMedia>
          <EmptyTitle>这条网关还没有分组和账号</EmptyTitle>
          <EmptyDescription>在 BotArk 里建分组并添加账号后, 点刷新额度</EmptyDescription>
        </Empty>
      ) : (
        <>
          {!all && (
            <div className="flex items-center gap-2">
              <Button size="sm" variant="ghost" disabled={saving !== null} onClick={() => put(null, "*")}>
                全部放开
              </Button>
              <span className="text-muted-foreground text-xs">清掉白名单, 所有分组都能调度</span>
            </div>
          )}
          <ul className="grid gap-4">
            {groups.map((g) => (
              <GroupBlock
                key={g.id}
                g={g}
                gateway={gateway.id}
                onSession={onSession}
                busy={saving !== null}
                onToggle={(on) => put(nextAllowlist(groups, g.id, on), g.id)}
              />
            ))}
            {ungrouped && <GroupBlock g={ungrouped} gateway={gateway.id} onSession={onSession} />}
          </ul>
        </>
      )}
    </div>
  );
}

type SessionPatch = (agent: string, session: string) => void;

function GroupBlock({
  g,
  gateway,
  onSession,
  busy,
  onToggle,
}: {
  g: CloudGroup;
  gateway: string;
  onSession: SessionPatch;
  busy?: boolean;
  onToggle?: (on: boolean) => void;
}) {
  const boxId = `cloud-group-${g.id}`;
  // agents whose account is not listed in this group still show, under the group
  const known = new Set(g.accounts.map((a) => a.id));
  const loose = g.agents.filter((a) => !known.has(a.account));
  return (
    <li className="grid gap-3 rounded-lg border p-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        {onToggle ? (
          <div className="flex items-center gap-2">
            <Checkbox id={boxId} checked={g.allowed} disabled={busy} onCheckedChange={(v) => onToggle(v === true)} aria-describedby={`${boxId}-hint`} />
            <label htmlFor={boxId} className="cursor-pointer font-medium">
              {g.name}
            </label>
          </div>
        ) : (
          <span className="font-medium">{g.name}</span>
        )}
        <span id={`${boxId}-hint`} className="text-muted-foreground text-xs">
          {onToggle ? (g.allowed ? "允许 Agent 调度" : "Agent 不能调度") : g.allowed ? "可调度, 不受分组白名单控制" : "Agent 不能调度"} · {g.accounts.length}{" "}
          个账号 · {g.agents.length} 个 Agent
        </span>
        {!g.allowed && (
          <Badge variant="secondary" className="ml-auto">
            已排除
          </Badge>
        )}
      </div>
      <div className={"grid gap-3 transition-opacity duration-200 sm:grid-cols-2 xl:grid-cols-3 " + (g.allowed ? "" : "opacity-60")}>
        {g.accounts.map((a) => (
          <AccountCard key={a.id} a={a} gateway={gateway} onSession={onSession} agents={g.agents.filter((x) => x.account === a.id)} />
        ))}
      </div>
      {g.accounts.length === 0 && <p className="text-muted-foreground text-xs">这个分组没有账号</p>}
      {loose.length > 0 && <AgentList gateway={gateway} agents={loose} label="其他 Agent" onSession={onSession} />}
    </li>
  );
}

function AccountCard({ a, gateway, onSession, agents }: { a: CloudAccount; gateway: string; onSession: SessionPatch; agents: CloudGroup["agents"] }) {
  const st = statusOf(a.status);
  return (
    <div className={"bg-background grid min-w-0 grid-cols-1 content-start gap-3 rounded-lg border p-3 " + (a.locked_remote ? "border-destructive/50" : "")}>
      <div className="flex items-center gap-1.5">
        <span className="min-w-0 flex-1 truncate font-medium" title={a.platform ? `${a.name} · ${a.platform}` : a.name}>
          {a.name}
          {a.platform && <span className="text-muted-foreground ml-1.5 text-xs font-normal">{a.platform}</span>}
        </span>
        <Badge variant="outline" dot={st.dot} className="shrink-0">
          {st.label}
        </Badge>
      </div>
      {a.locked_remote && (
        <div className="flex items-center gap-2 text-xs">
          <Badge variant="destructive">
            <Lock />
            远程已锁定
          </Badge>
          <span className="text-muted-foreground min-w-0 truncate">不可远程调度</span>
        </div>
      )}
      {a.quota.length > 0 && (
        <div className="grid gap-2.5">
          {a.quota.map((q) => (
            <QuotaMeter key={q.id} q={q} />
          ))}
        </div>
      )}
      {a.quota_error ? (
        <p role="status" className="text-destructive min-w-0 text-xs [overflow-wrap:anywhere]">
          额度读取失败: {a.quota_error}
        </p>
      ) : (
        a.quota.length === 0 && <p className="text-muted-foreground text-xs">没有额度信息</p>
      )}
      {agents.length > 0 && (
        <div className="grid gap-2 border-t pt-2">
          <AgentList gateway={gateway} agents={agents} onSession={onSession} />
        </div>
      )}
    </div>
  );
}
