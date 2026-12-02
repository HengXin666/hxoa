import * as React from "react";
import { AlertTriangle, BookOpen, BookPlus, GitBranch, GitMerge, History, MessageSquareText, Plus, Settings2, Trash2, Undo2, Users } from "lucide-react";
import { api, type Op, type TokenView, type WorkspaceView as WS } from "@/lib/api";
import { ago, cn } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { useConfirm } from "@/components/confirm";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Mono } from "@/components/ui/mono";
import { Tip } from "@/components/ui/tooltip";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Select, SelectAction } from "@/components/ui/select";
import OpsTable from "@/components/OpsCard";

export default function WorkspaceView({
  ws,
  all,
  ops,
  publicReady,
  run,
  onPrompt,
  onOpenNet,
  onAddHome,
}: {
  ws: WS;
  all: WS[];
  ops: Op[];
  publicReady: boolean;
  run: Run;
  onPrompt: (label: string, text: string) => void;
  onOpenNet: () => void;
  onAddHome: () => void;
}) {
  const home = ws.home ? all.find((w) => w.id === ws.home) : undefined;
  const homeOf = all.filter((w) => w.home === ws.id);
  return (
    <section className="grid gap-5">
      <div className="grid gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className="text-xl font-semibold">{ws.name}</h1>
          <Badge variant={ws.online ? "success" : "secondary"}>
            <Users />
            {ws.online} 在线 / {ws.tokens.length}
          </Badge>
          {ws.git && (
            <Badge variant="outline">
              <GitBranch />
              <Mono className="text-xs">{ws.branch || "无提交"}</Mono>
            </Badge>
          )}
          {ws.workers && <Badge variant="secondary">并行编辑</Badge>}
          {ws.home_lib && (
            <Badge variant="secondary">
              <BookOpen />
              home 库
            </Badge>
          )}
          {home && (
            <Badge variant="outline" title="这个工作区的连接提示会同时带上 home 库的登录">
              <BookOpen />
              home 库: {home.name}
            </Badge>
          )}
          {homeOf.length > 0 && (
            <Badge variant="outline" title={homeOf.map((w) => w.name).join(", ")}>
              {homeOf.length} 个项目关联
            </Badge>
          )}
        </div>
        <Mono className="text-muted-foreground break-all">{ws.path}</Mono>
      </div>

      {!publicReady && (
        <button
          onClick={onOpenNet}
          className="flex cursor-pointer items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/5 px-4 py-2.5 text-left text-sm"
        >
          <AlertTriangle className="size-4 shrink-0 text-amber-600" />
          公网地址还没就绪, AI 暂时连不进来。点这里查看公网访问。
        </button>
      )}

      <Tabs defaultValue="tokens">
        <TabsList>
          <TabsTrigger value="tokens">
            <Users />
            连接
          </TabsTrigger>
          <TabsTrigger value="settings">
            <Settings2 />
            设置
          </TabsTrigger>
          <TabsTrigger value="ops">
            <History />
            记录
          </TabsTrigger>
        </TabsList>
        <TabsContent value="tokens">
          <Tokens ws={ws} all={all} run={run} onPrompt={onPrompt} />
        </TabsContent>
        <TabsContent value="settings">
          <SettingsPane ws={ws} all={all} run={run} onAddHome={onAddHome} />
        </TabsContent>
        <TabsContent value="ops">
          <OpsTable ops={ops} hideWorkspace />
        </TabsContent>
      </Tabs>
    </section>
  );
}

// Link is one project connection that reaches a home library through a paired token.
type Link = { ws: WS; tok: TokenView };

// groupHomeTokens splits a home library's connections into its own and those
// each paired project brings, so a shared auto token shows every source.
function groupHomeTokens(ws: WS, all: WS[]) {
  const from = new Map<string, Link[]>();
  for (const w of all) {
    if (w.id === ws.id) continue;
    for (const o of w.tokens) if (o.home) from.set(o.home, [...(from.get(o.home) ?? []), { ws: w, tok: o }]);
  }
  const own = ws.tokens.filter((t) => !from.has(t.id) && !t.auto);
  const orphan = ws.tokens.filter((t) => !from.has(t.id) && t.auto);
  const groups: { ws: WS; tokens: TokenView[] }[] = [];
  for (const t of ws.tokens) {
    const first = from.get(t.id)?.[0];
    if (!first) continue;
    let g = groups.find((x) => x.ws.id === first.ws.id);
    if (!g) groups.push((g = { ws: first.ws, tokens: [] }));
    g.tokens.push(t);
  }
  return { own, orphan, groups, from };
}

function GroupHead({ title, hint }: { title: string; hint?: string }) {
  return (
    <div className="bg-muted/40 flex items-center gap-2 px-4 py-2 text-xs font-medium">
      {title}
      {hint && <span className="text-muted-foreground font-normal">{hint}</span>}
    </div>
  );
}

function Tokens({ ws, all, run, onPrompt }: { ws: WS; all: WS[]; run: Run; onPrompt: (label: string, text: string) => void }) {
  const lib = ws.home_lib ? groupHomeTokens(ws, all) : undefined;
  const homeWs = ws.home ? all.find((w) => w.id === ws.home) : undefined;
  const homeLabel = (t: TokenView) => homeWs?.tokens.find((h) => h.id === t.home)?.label;
  const [label, setLabel] = React.useState("");
  async function addToken() {
    const l = label.trim();
    if (!l) return;
    await run(async () => {
      const r = await api<{ prompt: string }>("POST", `api/workspaces/${ws.id}/tokens`, { label: l });
      setLabel("");
      onPrompt(l, r.prompt);
    });
  }
  return (
    <div className="grid gap-4">
      <p className="text-muted-foreground text-sm">每个连接是一个身份 (一个 AI 或一台机器), 有自己的令牌。删掉它, 那个身份立刻断开。</p>
      <div className="bg-card divide-y rounded-xl border">
        {ws.tokens.length === 0 && <p className="text-muted-foreground px-4 py-6 text-center text-sm">还没有连接。在下面给 AI 起个名字, 新建一个。</p>}
        {!lib && ws.tokens.map((t) => <TokenRow key={t.id} t={t} run={run} onPrompt={onPrompt} home={homeWs && t.home ? `${homeWs.name} 里的 ${homeLabel(t) ?? "?"}` : undefined} />)}
        {lib && (
          <>
            <GroupHead title="home 库自己的连接" hint={lib.own.length ? "直接用这个 home 库的令牌登录" : "没有"} />
            {lib.own.map((t) => (
              <TokenRow key={t.id} t={t} run={run} onPrompt={onPrompt} />
            ))}
            {lib.groups.map((g) => (
              <React.Fragment key={g.ws.id}>
                <GroupHead title={`来自项目 ${g.ws.name}`} hint="项目里的连接在这里自动配的同名连接" />
                {g.tokens.map((t) => (
                  <TokenRow key={t.id} t={t} run={run} onPrompt={onPrompt} from={lib.from.get(t.id)} />
                ))}
              </React.Fragment>
            ))}
            {lib.orphan.length > 0 && <GroupHead title="已无项目使用" hint="关联取消后留下的自动连接" />}
            {lib.orphan.map((t) => (
              <TokenRow key={t.id} t={t} run={run} onPrompt={onPrompt} />
            ))}
          </>
        )}
        <form
          className="flex gap-2 px-4 py-3"
          onSubmit={(e) => {
            e.preventDefault();
            addToken();
          }}
        >
          <Input placeholder="新身份的名字, 如 hark / claude-local" value={label} onChange={(e) => setLabel(e.target.value)} className="max-w-80" />
          <Button type="submit" disabled={!label.trim()}>
            <Plus />
            新建连接
          </Button>
        </form>
      </div>
    </div>
  );
}

function TokenRow({
  t,
  run,
  onPrompt,
  from,
  home,
}: {
  t: TokenView;
  run: Run;
  onPrompt: (label: string, text: string) => void;
  from?: Link[];
  home?: string;
}) {
  const confirm = useConfirm();
  const k = t.worker;
  const canMerge = !!k?.exists && (Number(k.ahead || 0) > 0 || (k.dirty ?? []).length > 0);
  return (
    <div className="flex flex-wrap items-center gap-4 px-4 py-3">
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2 text-sm font-medium">
          <span className={cn("size-2 shrink-0 rounded-full", t.online ? "bg-success" : "bg-muted-foreground/30")} />
          {t.label}
          <span className="text-muted-foreground text-xs font-normal">
            {t.online ? "在线" : t.bye ? "已断开" : "离线"} · {ago(t.last_seen)}
            {t.last_ip && " · "}
            {t.last_ip && <Mono className="text-xs">{t.last_ip}</Mono>}
            {" · "}
            {t.ops} 次操作
          </span>
        </div>
        {(from?.length || home) && (
          <div className="mt-1 flex flex-wrap gap-1 pl-4">
            {from?.map((l) => (
              <Badge key={l.tok.id} variant="outline" title={`${l.ws.path} 的连接 ${l.tok.label} 经它读写这个 home 库`}>
                <BookOpen />
                {l.ws.name} / {l.tok.label}
              </Badge>
            ))}
            {from && from.length > 1 && <Badge variant="secondary" title="多个项目的连接共用这一个令牌, 观测里分不开它们">共用</Badge>}
            {home && (
              <Badge variant="outline" title="这个连接读写 home 库时用的同名连接">
                <BookOpen />
                home: {home}
              </Badge>
            )}
          </div>
        )}
        {k && (
          <div className="text-muted-foreground mt-1 pl-4 text-xs">
            {k.exists ? (
              <>
                <Mono className="text-xs">{k.branch}</Mono> · 领先 {k.ahead || 0} · 落后 {k.behind || 0}
                {k.dirty?.length ? ` · 未提交 ${k.dirty.length}` : ""}
              </>
            ) : (
              "首次连接时创建工作树"
            )}
          </div>
        )}
        {t.check && (
          <div className="mt-1 pl-4">
            <Badge variant={t.check.ok && !t.check.skipped ? "success" : "destructive"} title={`最近一次 commit 检查, ${ago(t.check.at)}`}>
              {t.check.skipped ? "跳过了 checks" : t.check.ok ? "checks 通过" : `checks 没过: ${(t.check.failed ?? []).join(" ")}`}
            </Badge>
          </div>
        )}
      </div>
      <div className="flex gap-1">
        <Button
          size="sm"
          variant="outline"
          onClick={() =>
            run(async () => {
              const r = await api<{ prompt: string }>("GET", `api/tokens/${t.id}/prompt`);
              onPrompt(t.label, r.prompt);
            })
          }
        >
          <MessageSquareText />
          连接提示
        </Button>
        {k && (
          <Button
            size="sm"
            variant="outline"
            disabled={!canMerge}
            onClick={async () => {
              if (await confirm({ title: `合并 ${t.label} 的改动?`, description: `把 ${k.branch} 合并到你当前的分支。`, confirm: "合并" }))
                run(() => api("POST", `api/tokens/${t.id}/merge`), `${t.label} 的改动已合并`);
            }}
          >
            <GitMerge />
            合并
          </Button>
        )}
        <Tip content="删除连接">
          <Button
            size="icon-sm"
            variant="ghost-destructive"
            onClick={async () => {
              if (
                await confirm({
                  title: `删除连接 ${t.label}?`,
                  description: "它会立刻失去访问权。没合并的 worker 分支会保留。",
                  confirm: "删除",
                  destructive: true,
                })
              )
                run(() => api("DELETE", `api/tokens/${t.id}`), "已删除");
            }}
          >
            <Trash2 />
          </Button>
        </Tip>
      </div>
    </div>
  );
}

function SettingsPane({ ws, all, run, onAddHome }: { ws: WS; all: WS[]; run: Run; onAddHome: () => void }) {
  const confirm = useConfirm();
  const homeOf = all.filter((w) => w.home === ws.id);
  // only registered home libraries can be linked; they are leaves
  const choices = all.filter((w) => w.home_lib && w.id !== ws.id);
  async function setFlag(b: { workers?: boolean; exec?: boolean; home?: string; home_lib?: boolean }) {
    if (b.workers === false) {
      const ok = await confirm({
        title: "关闭并行编辑?",
        description: "之后的修改会直接写到你的目录。已有的 worker 分支会保留, 记得先合并。",
        confirm: "关闭",
      });
      if (!ok) return;
    }
    run(() => api("PATCH", `api/workspaces/${ws.id}`, b));
  }
  return (
    <div className="grid gap-5">
      <div className="bg-card divide-y rounded-xl border">
        <SettingRow title="允许执行命令" desc="AI 可以在这个目录里跑 shell 命令 (编译、测试、git)。关掉后只能读写文件。">
          <Switch checked={ws.exec} onCheckedChange={(v) => setFlag({ exec: v })} />
        </SettingRow>
        <SettingRow
          title="并行编辑 (workers)"
          desc={
            ws.git
              ? "每个连接在自己的 git 工作树和分支里改, 互不撞车; 有提交进了你的当前分支时, 读过那些文件的连接会收到提示。可以在「连接」里一键合并。只让一个 AI 改时关掉, 改动直接出现在你的目录。"
              : "需要这个目录是 git 仓库。"
          }
        >
          <Switch checked={ws.workers} disabled={!ws.git} onCheckedChange={(v) => setFlag({ workers: v })} />
        </SettingRow>
        {ws.home_lib ? (
          <SettingRow
            title="home 库"
            desc={
              homeOf.length
                ? `这是登记过的 home 库, 关联它的项目: ${homeOf.map((w) => w.name).join(", ")}。这些项目的每个连接在这里自动有一个同名连接。要改回普通工作区, 先在那些项目里取消关联。`
                : "这是登记过的 home 库, 还没有项目关联它。在项目工作区的「设置 → 关联 home 库」里选它。"
            }
          >
            <Button
              variant="outline"
              disabled={homeOf.length > 0}
              onClick={() => run(() => api("PATCH", `api/workspaces/${ws.id}`, { home_lib: false }), "已改回普通工作区")}
            >
              <Undo2 />
              改回普通工作区
            </Button>
          </SettingRow>
        ) : (
          <>
            <SettingRow
              title="关联 home 库"
              desc="选一个登记过的 home 库 (架构说明, 接口契约, 各模块注意事项)。关联后这里每个连接在 home 库里自动有一个同名连接, 连接提示里同时带上两个登录, AI 用 HXOA_PROFILE=home 读写 home 库。"
            >
              <Select
                aria-label="关联 home 库"
                value={ws.home ?? ""}
                onValueChange={(v) => v !== (ws.home ?? "") && setFlag({ home: v })}
                options={[{ value: "", label: "不关联" }, ...choices.map((w) => ({ value: w.id, label: w.name, hint: w.path }))]}
                footer={
                  <SelectAction onSelect={onAddHome}>
                    <BookPlus />
                    登记新的 home 库…
                  </SelectAction>
                }
              />
            </SettingRow>
            <SettingRow
              title="登记为 home 库"
              desc={
                ws.home
                  ? "这个工作区关联了 home 库, 先取消关联才能把它自己登记成 home 库。"
                  : "把这个目录当作共享上下文给别的项目用。登记后它出现在左侧「home 库」里, 不再能关联别的 home 库。"
              }
            >
              <Button
                variant="outline"
                disabled={!!ws.home}
                onClick={async () => {
                  if (
                    await confirm({
                      title: `把 ${ws.name} 登记为 home 库?`,
                      description: "它会移到左侧「home 库」里, 项目工作区可以关联它。已有的连接不受影响。",
                      confirm: "登记",
                    })
                  )
                    run(() => api("PATCH", `api/workspaces/${ws.id}`, { home_lib: true }), "已登记为 home 库");
                }}
              >
                <BookPlus />
                登记为 home 库
              </Button>
            </SettingRow>
          </>
        )}
      </div>
      <div className="border-destructive/30 rounded-xl border">
        <SettingRow title="移除工作区" desc="所有连接令牌立即失效。目录里的文件不受影响。">
          <Button
            variant="outline"
            className="text-destructive"
            onClick={async () => {
              if (
                await confirm({
                  title: `移除工作区 ${ws.name}?`,
                  description: "所有连接令牌立即失效, 目录里的文件不受影响。",
                  confirm: "移除",
                  destructive: true,
                })
              )
                run(() => api("DELETE", `api/workspaces/${ws.id}`), "已移除");
            }}
          >
            <Trash2 />
            移除
          </Button>
        </SettingRow>
      </div>
    </div>
  );
}

function SettingRow({ title, desc, children }: { title: string; desc: string; children: React.ReactNode }) {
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
