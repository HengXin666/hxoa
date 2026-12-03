// Connections of a home library: its own block, then a tree home -> project -> session.
import * as React from "react";
import { BookOpen, FolderGit2, GitMerge, MessageSquareText, Trash2, Unlink } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@hx/ui/ui/card";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemMedia, ItemSeparator, ItemTitle } from "@hx/ui/ui/item";
import { Tree, type TreeNode } from "@hx/ui/ui/tree";
import { api, type TokenView, type WorkspaceView as WS } from "@/lib/api";
import { ago, cn } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { useConfirm } from "@/components/confirm";

type Prompt = (label: string, text: string) => void;

// Which project sessions reach each home token, and what is left over.
function split(ws: WS, all: WS[]) {
  const users = new Map<string, { ws: WS; tok: TokenView }[]>();
  for (const w of all) {
    if (w.id === ws.id) continue;
    for (const t of w.tokens) if (t.home) users.set(t.home, [...(users.get(t.home) ?? []), { ws: w, tok: t }]);
  }
  return {
    users,
    own: ws.tokens.filter((t) => !users.has(t.id) && !t.auto),
    orphan: ws.tokens.filter((t) => !users.has(t.id) && t.auto),
    projects: all.filter((w) => w.home === ws.id),
  };
}

function status(t: TokenView) {
  return `${t.online ? "在线" : t.bye ? "已断开" : "离线"} · ${ago(t.last_seen)} · ${t.ops} 次操作`;
}

function useTokenActions(run: Run, onPrompt: Prompt) {
  const confirm = useConfirm();
  return {
    prompt: (t: TokenView) =>
      run(async () => {
        const r = await api<{ prompt: string }>("GET", `api/tokens/${t.id}/prompt`);
        onPrompt(t.label, r.prompt);
      }),
    merge: async (t: TokenView) => {
      if (await confirm({ title: `合并 ${t.label} 的改动?`, description: `把 ${t.worker?.branch} 合并到你当前的分支。`, confirm: "合并" }))
        run(() => api("POST", `api/tokens/${t.id}/merge`), `${t.label} 的改动已合并`);
    },
    remove: async (t: TokenView) => {
      if (await confirm({ title: `删除连接 ${t.label}?`, description: "它会立刻失去访问权。", confirm: "删除", destructive: true }))
        run(() => api("DELETE", `api/tokens/${t.id}`), "已删除");
    },
  };
}

function Actions({ t, run, onPrompt }: { t: TokenView; run: Run; onPrompt: Prompt }) {
  const a = useTokenActions(run, onPrompt);
  // keep clicks and keys off the tree row underneath
  const stop = (e: React.SyntheticEvent) => e.stopPropagation();
  const k = t.worker;
  return (
    <span className="flex gap-1" onClick={stop} onKeyDown={stop} onDoubleClick={stop}>
      <Button size="xs" variant="outline" onClick={() => a.prompt(t)}>
        <MessageSquareText />
        连接提示
      </Button>
      {k && (
        <Button size="xs" variant="outline" disabled={!k.exists || (!Number(k.ahead || 0) && !(k.dirty ?? []).length)} onClick={() => a.merge(t)}>
          <GitMerge />
          合并
        </Button>
      )}
      <Button size="icon-xs" variant="ghost" className="text-destructive" onClick={() => a.remove(t)} title="删除连接" aria-label={`删除连接 ${t.label}`}>
        <Trash2 />
      </Button>
    </span>
  );
}

function Dot({ on, className }: { on: boolean; className?: string }) {
  return <span className={cn("size-2 shrink-0 rounded-full", on ? "bg-success" : "bg-muted-foreground/30", className)} />;
}

function TokenItems({ tokens, run, onPrompt }: { tokens: TokenView[]; run: Run; onPrompt: Prompt }) {
  return (
    <ItemGroup size="sm">
      {tokens.map((t, i) => (
        <React.Fragment key={t.id}>
          {i > 0 && <ItemSeparator />}
          <Item>
            <ItemMedia>
              <Dot on={t.online} />
            </ItemMedia>
            <ItemContent>
              <ItemTitle>{t.label}</ItemTitle>
              <ItemDescription>
                {status(t)}
                {t.last_ip && ` · ${t.last_ip}`}
                {t.worker?.exists && ` · ${t.worker.branch} 领先 ${t.worker.ahead || 0} 落后 ${t.worker.behind || 0}`}
              </ItemDescription>
            </ItemContent>
            <ItemActions reveal="always">
              <Actions t={t} run={run} onPrompt={onPrompt} />
            </ItemActions>
          </Item>
        </React.Fragment>
      ))}
    </ItemGroup>
  );
}

export default function HomeLibConnections({
  ws,
  all,
  run,
  onPrompt,
  children,
}: {
  ws: WS;
  all: WS[];
  run: Run;
  onPrompt: Prompt;
  children?: React.ReactNode;
}) {
  const { users, own, orphan, projects } = split(ws, all);
  const byId = new Map(ws.tokens.map((t) => [t.id, t]));

  const nodes: TreeNode[] = [
    {
      id: "home",
      label: ws.name,
      icon: <BookOpen className="text-brand" />,
      trailing: <Badge variant="outline">{projects.length} 个项目</Badge>,
      children: projects.map((p) => ({
        id: "p:" + p.id,
        label: p.name,
        textValue: p.name,
        icon: <FolderGit2 className="text-chart-2" />,
        trailing: (
          <Badge variant="outline" dot={p.online ? "success" : "muted"}>
            {p.online} 在线 / {p.tokens.length}
          </Badge>
        ),
        children: p.tokens.length
          ? p.tokens.map((pt) => {
              const ht = pt.home ? byId.get(pt.home) : undefined;
              const shared = ht ? (users.get(ht.id)?.length ?? 0) > 1 : false;
              return {
                id: "t:" + pt.id,
                textValue: pt.label,
                icon: <Dot on={pt.online} />,
                label: (
                  <span className="flex min-w-0 items-baseline gap-2">
                    <span className="truncate font-medium">{pt.label}</span>
                    <span className="text-muted-foreground truncate text-xs">
                      {ht ? `home 侧${ht.label !== pt.label ? " " + ht.label : ""} ${status(ht)}` : "还没读写过 home 库"}
                    </span>
                  </span>
                ),
                trailing: ht ? (
                  <span className="flex items-center gap-1">
                    {shared && (
                      <Badge variant="secondary" title="多个项目的连接共用这一个 home 令牌, 观测里分不开它们">
                        共用
                      </Badge>
                    )}
                    <Actions t={ht} run={run} onPrompt={onPrompt} />
                  </span>
                ) : undefined,
              } satisfies TreeNode;
            })
          : [{ id: "e:" + p.id, label: <span className="text-muted-foreground">还没有连接</span>, textValue: "还没有连接", disabled: true }],
      })),
    },
  ];
  const branches = ["home", ...projects.map((p) => "p:" + p.id)];

  return (
    <div className="grid gap-4">
      <Card className="border-l-brand gap-3 border-l-4 py-4">
        <CardHeader className="px-4">
          <CardTitle className="flex items-center gap-2 text-sm">
            <BookOpen className="text-brand size-4" />
            home 库自己的连接
          </CardTitle>
          <CardDescription>直接用 {ws.name} 的令牌登录的会话, 不经过任何项目。</CardDescription>
          <CardAction>
            <Badge variant="outline" dot={own.some((t) => t.online) ? "success" : "muted"}>
              {own.length} 个
            </Badge>
          </CardAction>
        </CardHeader>
        <CardContent className="grid gap-2 px-2">
          {own.length ? (
            <TokenItems tokens={own} run={run} onPrompt={onPrompt} />
          ) : (
            <p className="text-muted-foreground px-2 text-sm">还没有。在下面新建一个。</p>
          )}
          {children}
        </CardContent>
      </Card>

      <Card className="border-l-chart-2 gap-3 border-l-4 py-4">
        <CardHeader className="px-4">
          <CardTitle className="flex items-center gap-2 text-sm">
            <FolderGit2 className="text-chart-2 size-4" />
            来自项目的连接
          </CardTitle>
          <CardDescription>关联了这个 home 库的项目, 它们的每个会话在这里自动有一个同名连接。按 home 库 → 项目 → 会话展开。</CardDescription>
        </CardHeader>
        <CardContent className="px-2">
          {projects.length ? (
            <Tree aria-label="来自项目的连接" nodes={nodes} defaultExpanded={branches} selectionMode="none" expandOnClick lines />
          ) : (
            <p className="text-muted-foreground px-2 text-sm">还没有项目关联它。在项目工作区的「设置 → 关联 home 库」里选它。</p>
          )}
        </CardContent>
      </Card>

      {orphan.length > 0 && (
        <Card className="gap-3 border-dashed py-4">
          <CardHeader className="px-4">
            <CardTitle className="text-muted-foreground flex items-center gap-2 text-sm">
              <Unlink className="size-4" />
              已无项目使用
            </CardTitle>
            <CardDescription>取消关联或删掉项目连接后留下的自动连接, 可以删掉。</CardDescription>
          </CardHeader>
          <CardContent className="px-2">
            <TokenItems tokens={orphan} run={run} onPrompt={onPrompt} />
          </CardContent>
        </Card>
      )}
    </div>
  );
}
