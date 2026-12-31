import * as React from "react";
import {
  AlertTriangle,
  BookOpen,
  BookPlus,
  FolderLock,
  GitBranch,
  GitMerge,
  History,
  Lock,
  MessageSquareText,
  Plus,
  Settings2,
  Trash2,
  Undo2,
  Users,
} from "lucide-react";
import { api, type Op, type TokenView, type WorkspaceView as WS } from "@/lib/api";
import { ago, cn, useMinute } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { useConfirm } from "@/components/confirm";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Checkbox } from "@/components/ui/checkbox";
import { Switch } from "@/components/ui/switch";
import { Mono } from "@/components/ui/mono";
import { Tip } from "@/components/ui/tooltip";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Select, SelectAction } from "@/components/ui/select";
import OpsTable from "@/components/OpsCard";
import HomeLibConnections from "@/components/HomeLibConnections";
import { splitTemp, TempFold } from "@/components/TempFold";
import { PstackBadge, PstackSelect } from "@/components/PstackLevel";
import { SettingRow, WorkspacePathRow } from "@/components/SettingRow";
import { MappingRows, MirrorBadge } from "@/components/Placeholders";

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
          <MirrorBadge m={ws.mirror} />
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

function Tokens({ ws, all, run, onPrompt }: { ws: WS; all: WS[]; run: Run; onPrompt: (label: string, text: string) => void }) {
  const homeWs = ws.home ? all.find((w) => w.id === ws.home) : undefined;
  const homeLabel = (t: TokenView) => homeWs?.tokens.find((h) => h.id === t.home)?.label;
  const [label, setLabel] = React.useState("");
  const [pstack, setPstack] = React.useState("");
  const [paths, setPaths] = React.useState("");
  const [ro, setRo] = React.useState(false);
  const minute = useMinute();
  async function addToken() {
    const l = label.trim();
    if (!l) return;
    await run(async () => {
      const r = await api<{ prompt: string }>("POST", `api/workspaces/${ws.id}/tokens`, { label: l, pstack, paths: splitPaths(paths), ro });
      setLabel("");
      setPstack("");
      setPaths("");
      setRo(false);
      onPrompt(l, r.prompt);
    });
  }
  const form = (
    <form
      className="flex flex-wrap items-center gap-2 px-4 py-3"
      onSubmit={(e) => {
        e.preventDefault();
        addToken();
      }}
    >
      <Input placeholder="新身份名, 如 hark" value={label} onChange={(e) => setLabel(e.target.value)} className="max-w-60" />
      {!ws.home_lib && <PstackSelect className="w-36" value={pstack} resolved={ws.pstack_default} inherit="继承" onChange={setPstack} />}
      <Tip content="只开放这些目录, 用逗号分开; 留空是整个工作区。设了就不能执行命令">
        <Input placeholder="只开放目录, 如 docs" value={paths} onChange={(e) => setPaths(e.target.value)} className="w-48" aria-label="只开放的目录" />
      </Tip>
      <label className="text-muted-foreground flex cursor-pointer items-center gap-1.5 text-sm">
        <Checkbox checked={ro} onCheckedChange={(v) => setRo(v === true)} />
        只读
      </label>
      <Button type="submit" disabled={!label.trim()}>
        <Plus />
        新建连接
      </Button>
    </form>
  );
  const intro = <p className="text-muted-foreground text-sm">每个连接是一个身份 (一个 AI 或一台机器), 有自己的令牌。删掉它, 那个身份立刻断开。</p>;
  if (ws.home_lib)
    return (
      <div className="grid gap-4">
        {intro}
        <HomeLibConnections ws={ws} all={all} run={run} onPrompt={onPrompt}>
          {form}
        </HomeLibConnections>
      </div>
    );
  const { shown, folded } = splitTemp(ws.tokens);
  const row = (t: TokenView) => (
    <TokenRow
      key={t.id}
      t={t}
      minute={minute}
      wsDefault={ws.pstack_default}
      run={run}
      onPrompt={onPrompt}
      home={homeWs && t.home ? `${homeWs.name} 里的 ${homeLabel(t) ?? "?"}` : undefined}
    />
  );
  return (
    <div className="grid gap-4">
      {intro}
      <div className="bg-card divide-y rounded-xl border">
        {ws.tokens.length === 0 && <p className="text-muted-foreground px-4 py-6 text-center text-sm">还没有连接。在下面给 AI 起个名字, 新建一个。</p>}
        {shown.map(row)}
        <TempFold count={folded.length}>
          <div className="divide-y border-t">{folded.map(row)}</div>
        </TempFold>
        {form}
      </div>
    </div>
  );
}

// memo: a poll re-renders only the rows whose token changed (minute keeps "x 分钟前" fresh)
const TokenRow = React.memo(function TokenRow({
  t,
  wsDefault,
  run,
  onPrompt,
  home,
}: {
  t: TokenView;
  wsDefault: TokenView["pstack_level"];
  run: Run;
  onPrompt: (label: string, text: string) => void;
  home?: string;
  minute: number;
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
          <PstackBadge level={t.pstack_level} />
        </div>
        {(home || t.ro || !!t.paths?.length) && (
          <div className="mt-1 flex flex-wrap gap-1 pl-4">
            {t.ro && (
              <Badge variant="outline" title="只能读: 不能写, 删, 移动, 建目录, 执行命令或合并">
                <Lock />
                只读
              </Badge>
            )}
            {!!t.paths?.length && (
              <Badge variant="outline" title="只能碰这些目录, 不能执行命令">
                <FolderLock />
                只开放 {t.paths.join(", ")}
              </Badge>
            )}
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
        <PstackSelect
          className="h-8 w-32"
          value={t.pstack ?? ""}
          resolved={wsDefault}
          inherit="继承"
          onChange={(v) => run(() => api("PATCH", `api/tokens/${t.id}`, { pstack: v }), "已更新 pstack 级别")}
        />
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
});

function SettingsPane({ ws, all, run, onAddHome }: { ws: WS; all: WS[]; run: Run; onAddHome: () => void }) {
  const confirm = useConfirm();
  const homeOf = all.filter((w) => w.home === ws.id);
  // only registered home libraries can be linked; they are leaves
  const choices = all.filter((w) => w.home_lib && w.id !== ws.id);
  async function setFlag(b: { workers?: boolean; exec?: boolean; attach?: boolean; copy_hint?: boolean; home?: string; home_lib?: boolean; pstack?: string; strict?: boolean }) {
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
        <WorkspacePathRow ws={ws} run={run} />
        <SettingRow title="允许执行命令" desc="AI 可以在这个目录里跑 shell 命令 (编译、测试、git)。关掉后只能读写文件。">
          <Switch checked={ws.exec} onCheckedChange={(v) => setFlag({ exec: v })} />
        </SettingRow>
        <SettingRow
          title="允许 gh attach"
          desc="默认开启, 每个连接都能用 hxoa gh attach 借你本机浏览器的 github.com 登录, 把图片上传成 issue / PR 附件 (每个 issue 要一张 SVG 图)。只开放部分目录的连接只能传那些目录里的文件。关掉后这个工作区的连接都不能用。"
        >
          <Switch checked={!ws.no_attach} onCheckedChange={(v) => setFlag({ attach: v })} />
        </SettingRow>
        <SettingRow
          title="提示 Agent 用容器副本"
          desc="默认开启, 连接提示词带一段: Agent 有自己的机器或容器时, 用 hxoa pull 建副本, 在那边改和跑测试, 再推回本机。代码不能离开本机的仓库关掉, 提示词就不带这段, Agent 直接读写你的目录。"
        >
          <Switch checked={!ws.no_copy_hint} onCheckedChange={(v) => setFlag({ copy_hint: v })} />
        </SettingRow>
        <MappingRows ws={ws} run={run} />
        <SettingRow
          title="严格模式"
          desc="给不放心的连接用: 脱敏的拒绝和提示一律换成普通的报错, AI 看不出有脱敏; 命令执行只放行 git 和 gh (外加 cd, echo 等), 在 bwrap 沙箱里跑, 看不到 hxoad 的数据目录和别的工作区, 也连不上面板和 agent 接口。本机没有 bwrap 或不是 Linux 时这个工作区的命令执行全部拒绝。-H 进 home 库的连接跟着登录的工作区走。"
        >
          <Switch checked={!!ws.strict} onCheckedChange={(v) => setFlag({ strict: v })} />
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
        {!ws.home_lib && (
          <SettingRow
            title="pstack 流程"
            desc="这里连接的默认级别, 每个连接可以单独改。强制: 每个任务记 hxoa ckpt mode 之前不能写, 不能直推主分支, PR 要引用 issue。提示: 同样的规则只在 # 提示里提醒。两者都在连接提示里带上流程说明。自动: 关联的 home 库带 pstack 时强制, 否则关。"
          >
            <PstackSelect value={ws.pstack ?? ""} resolved={ws.pstack_default} inherit="自动" onChange={(v) => setFlag({ pstack: v })} />
          </SettingRow>
        )}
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

// splitPaths turns "docs, src/api" into ["docs", "src/api"]; the server cleans them.
function splitPaths(s: string): string[] {
  return s
    .split(/[,，\s]+/)
    .map((p) => p.trim())
    .filter(Boolean);
}
