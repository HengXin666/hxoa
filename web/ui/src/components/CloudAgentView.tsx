// 云 Agent: the optional, global plugin that drives BotArk cloud agents (docs/CLOUD_AGENT.md).
// Turns it on or off, keeps the BotArk gateways with a health check, and links to its init prompt.
import * as React from "react";
import { toast } from "sonner";
import { Bot, Check, ChevronRight, Pencil, Plus, RefreshCw, ScrollText, Trash2, X } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { Empty, EmptyDescription, EmptyMedia, EmptyTitle } from "@hx/ui/ui/empty";
import { Field } from "@hx/ui/ui/field";
import { Input } from "@hx/ui/ui/input";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { Switch } from "@hx/ui/ui/switch";
import { api, type CloudAgent, type CloudGateway } from "@/lib/api";
import { hrefOf, navigate } from "@/lib/routes";
import { PROMPT_PREVIEWS, PROMPT_SECTIONS } from "@/components/prompts/PromptsView";
import { useConfirm } from "@/components/confirm";
import CloudGroupsView from "@/components/cloud/CloudGroupsView";
import AioaSyncCard from "@/components/cloud/AioaSyncCard";
import { Mono } from "@/components/ui/mono";
import type { Run } from "@/pages/Dashboard";

type Health = Pick<CloudGateway, "health" | "error">;

export default function CloudAgentView({ run, gateway }: { run: Run; gateway?: string }) {
  const [v, setV] = React.useState<CloudAgent | null>(null);
  // probe results by gateway id; missing while a probe runs
  const [health, setHealth] = React.useState<Record<string, Health>>({});
  const [probing, setProbing] = React.useState(false);
  const confirm = useConfirm();

  const probe = React.useCallback(async () => {
    setProbing(true);
    try {
      const r = await api<CloudAgent>("GET", "api/cloud-agent?health=1");
      setV({ enabled: r.enabled, gateways: r.gateways });
      setHealth(Object.fromEntries(r.gateways.map((g) => [g.id, { health: g.health, error: g.error }])));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setProbing(false);
    }
  }, []);

  // the plain list first so the page shows at once, then the probes (each up to 20 s upstream)
  const load = React.useCallback(async () => {
    try {
      setV(await api<CloudAgent>("GET", "api/cloud-agent"));
    } catch (e) {
      toast.error((e as Error).message);
    }
    await probe();
  }, [probe]);
  React.useEffect(() => {
    load();
  }, [load]);

  async function toggle(enabled: boolean) {
    await run(async () => {
      const r = await api<CloudAgent>("PUT", "api/cloud-agent", { enabled });
      setV((p) => ({ enabled: r.enabled ?? enabled, gateways: r.gateways ?? p?.gateways ?? [] }));
    }, enabled ? "云 Agent 已打开" : "云 Agent 已关闭");
  }

  async function rename(g: CloudGateway, name: string) {
    await run(async () => {
      await api("PATCH", `api/cloud-agent/gateways/${encodeURIComponent(g.id)}`, { name });
      setV((p) => p && { ...p, gateways: p.gateways.map((x) => (x.id === g.id ? { ...x, name } : x)) });
    }, "已改名");
  }

  async function remove(g: CloudGateway) {
    const ok = await confirm({
      title: `删除网关 ${g.name}?`,
      description: "删掉它的地址和令牌。Agent 和远端 AI 经它调度的云 Agent 之后会拿到 404; 已在 BotArk 上的会话不受影响。",
      confirm: "删除",
      destructive: true,
    });
    if (!ok) return;
    await run(async () => {
      await api("DELETE", `api/cloud-agent/gateways/${encodeURIComponent(g.id)}`);
      setV((p) => p && { ...p, gateways: p.gateways.filter((x) => x.id !== g.id) });
      if (g.id === gateway) navigate({ kind: "cloud" });
    }, "已删除");
  }

  const selected = v?.gateways.find((g) => g.id === gateway);
  const promptHref = hrefOf({ kind: "prompts", section: PROMPT_SECTIONS[0], preview: PROMPT_PREVIEWS[0] });

  return (
    <section className="grid gap-6">
      <div className="flex items-center gap-2">
        <h1 className="text-xl font-semibold">云 Agent</h1>
        {v && (v.enabled ? <Badge variant="outline" dot="success">已打开</Badge> : <Badge variant="secondary">已关闭</Badge>)}
        <Button size="icon-sm" variant="ghost" className="ml-auto" title="刷新并检查网关" aria-label="刷新并检查网关" disabled={probing} onClick={load}>
          <RefreshCw className={probing ? "motion-safe:animate-spin" : undefined} />
        </Button>
      </div>
      <p className="text-muted-foreground text-sm">
        可选插件: 把 BotArk 上的云 Agent (Hark, Grok, Dot, Mmai, Hermes) 接进来, 本机 Agent 用 hxoa cloud, 远端 AI 用 A2A 端点调度它们。
      </p>

      {!v ? (
        <Skeleton className="h-64 w-full" />
      ) : (
        <>
          <div className="bg-card flex items-center gap-6 rounded-xl border p-5">
            <div className="min-w-0 flex-1">
              <label htmlFor="cloud-agent-enabled" className="text-sm font-medium">
                启用云 Agent 插件
              </label>
              <p className="text-muted-foreground mt-1 text-sm leading-relaxed">
                默认关。开关在 hxoad 全局, 打开后对所有工作区和连接生效; 关着时 /v1/cloud 与 /a2a 一律 404。
              </p>
            </div>
            <Switch id="cloud-agent-enabled" checked={v.enabled} onCheckedChange={toggle} />
          </div>

          <div className="bg-card grid gap-4 rounded-xl border p-5 text-sm">
            <div className="flex items-center gap-2">
              <div className="font-medium">BotArk 网关</div>
              <span className="text-muted-foreground">{v.gateways.length} / 20</span>
            </div>
            {v.gateways.length === 0 ? (
              <Empty size="compact" variant="muted">
                <EmptyMedia variant="icon">
                  <Bot />
                </EmptyMedia>
                <EmptyTitle>还没有网关</EmptyTitle>
                <EmptyDescription>在下面填 BotArk 的地址和 API 密钥; 只有一条网关时, 命令里的 -g 可以省。</EmptyDescription>
              </Empty>
            ) : (
              <ul className="grid divide-y rounded-lg border">
                {v.gateways.map((g) => (
                  <GatewayRow key={g.id} g={g} selected={g.id === gateway} health={health[g.id]} probing={probing} onRename={(n) => rename(g, n)} onRemove={() => remove(g)} />
                ))}
              </ul>
            )}
            {v.gateways.length < 20 && <AddGateway onAdded={load} />}
          </div>

          {gateway &&
            (selected ? (
              <CloudGroupsView key={selected.id} gateway={selected} />
            ) : (
              <p role="alert" className="text-muted-foreground text-sm">
                没有 id 为 <Mono>{gateway}</Mono> 的网关, 可能已删除;{" "}
                <a className="text-primary underline" href={hrefOf({ kind: "cloud" })}>
                  回到网关列表
                </a>
              </p>
            ))}

          <AioaSyncCard run={run} />

          <div className="bg-card flex flex-wrap items-center gap-4 rounded-xl border p-5 text-sm">
            <div className="min-w-0 flex-1">
              <div className="font-medium">新会话的第一条消息</div>
              <p className="text-muted-foreground mt-1 leading-relaxed">
                就是给它新建的令牌的连接提示 (和在面板上建令牌时给的一样), 空一行后接任务; <Mono>--no-workspace</Mono> 时只有任务。
              </p>
            </div>
            <Button variant="outline" asChild>
              <a href={promptHref}>
                <ScrollText />
                编辑连接提示
              </a>
            </Button>
          </div>
        </>
      )}
    </section>
  );
}

function HealthBadge({ h, probing }: { h?: Health; probing: boolean }) {
  if (!h || (!h.health && !h.error)) return probing ? <Badge variant="outline" dot="muted">检查中</Badge> : <Badge variant="outline">未检查</Badge>;
  if (h.health?.ok) return <Badge variant="outline" dot="success">正常{h.health.version ? ` · ${h.health.version}` : ""}</Badge>;
  return <Badge variant="outline" dot="destructive">不通</Badge>;
}

function GatewayRow({
  g,
  selected,
  health,
  probing,
  onRename,
  onRemove,
}: {
  g: CloudGateway;
  selected: boolean;
  health?: Health;
  probing: boolean;
  onRename: (name: string) => Promise<void>;
  onRemove: () => void;
}) {
  const [draft, setDraft] = React.useState<string | null>(null);
  const next = draft?.trim() ?? "";
  const save = async () => {
    if (!next || next === g.name) return setDraft(null);
    await onRename(next);
    setDraft(null);
  };
  const err = health?.error || (health?.health && !health.health.ok ? "健康检查没通过" : "");
  return (
    <li className={"grid gap-1.5 px-4 py-3 transition-colors " + (selected ? "bg-accent/50" : "")}>
      <div className="flex items-center gap-2">
        {draft === null ? (
          <>
            <span className="min-w-0 truncate font-medium">{g.name}</span>
            <HealthBadge h={health} probing={probing} />
            <div className="ml-auto flex shrink-0 items-center gap-1">
              <Button size="sm" variant={selected ? "secondary" : "ghost"} asChild>
                <a href={hrefOf(selected ? { kind: "cloud" } : { kind: "cloud", gateway: g.id })} aria-current={selected ? "page" : undefined}>
                  分组与额度
                  <ChevronRight className={"transition-transform motion-reduce:transition-none " + (selected ? "rotate-90" : "")} />
                </a>
              </Button>
              <Button size="icon-sm" variant="ghost" title="改名" aria-label={`给 ${g.name} 改名`} onClick={() => setDraft(g.name)}>
                <Pencil />
              </Button>
              <Button size="icon-sm" variant="ghost" title="删除" aria-label={`删除 ${g.name}`} onClick={onRemove}>
                <Trash2 />
              </Button>
            </div>
          </>
        ) : (
          <>
            <Input
              size="sm"
              autoFocus
              aria-label="网关名"
              className="max-w-xs"
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") save();
                if (e.key === "Escape") setDraft(null);
              }}
            />
            <Button size="icon-sm" variant="ghost" title="保存" aria-label="保存名字" disabled={!next} onClick={save}>
              <Check />
            </Button>
            <Button size="icon-sm" variant="ghost" title="取消" aria-label="取消改名" onClick={() => setDraft(null)}>
              <X />
            </Button>
          </>
        )}
      </div>
      <Mono className="text-muted-foreground min-w-0 text-xs break-all">{g.base}</Mono>
      {err && <p className="text-destructive min-w-0 text-xs break-all">{err}</p>}
    </li>
  );
}

function AddGateway({ onAdded }: { onAdded: () => Promise<void> }) {
  const [name, setName] = React.useState("botark");
  const [base, setBase] = React.useState("");
  const [token, setToken] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [err, setErr] = React.useState("");
  const ready = !!name.trim() && !!base.trim() && !!token.trim() && !busy;

  async function add(e: React.FormEvent) {
    e.preventDefault();
    if (!ready) return;
    setBusy(true);
    setErr("");
    try {
      // hxoad probes /api/v1/health and /api/v1/workspace before it saves, so a bad base or token fails here
      await api("POST", "api/cloud-agent/gateways", { name: name.trim(), base: base.trim(), token: token.trim() });
      setBase("");
      setToken("");
      toast.success("已添加网关");
      await onAdded();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={add} className="grid gap-3 border-t pt-4">
      <div className="font-medium">添加网关</div>
      <div className="grid items-start gap-3 sm:grid-cols-[10rem_1fr]">
        <Field label="名字">
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="botark" />
        </Field>
        <Field label="地址" description="http 或 https, 可以带路径前缀">
          <Input className="font-mono text-xs" value={base} onChange={(e) => setBase(e.target.value)} placeholder="http://127.0.0.1:17170" />
        </Field>
      </div>
      <Field label="API 密钥" description="BotArk 的 API 密钥; 存在本机 cloud-agent.json, 之后不再显示">
        <Input type="password" autoComplete="off" className="font-mono text-xs" value={token} onChange={(e) => setToken(e.target.value)} placeholder="BotArk API 密钥" />
      </Field>
      {err && (
        <p role="alert" className="text-destructive min-w-0 text-sm break-all">
          {err}
        </p>
      )}
      <div className="flex items-center gap-2">
        <Button type="submit" disabled={!ready}>
          <Plus />
          {busy ? "检查中..." : "检查并添加"}
        </Button>
        <span className="text-muted-foreground text-xs">先探 /api/v1/health 与 /api/v1/workspace, 通了才保存</span>
      </div>
    </form>
  );
}
