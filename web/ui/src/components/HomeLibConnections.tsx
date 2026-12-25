// Connections of a home library: its own block, then a tree home -> project -> session.
import * as React from "react";
import { BookOpen, FolderGit2, GitMerge, MessageSquareText, Trash2, Unlink } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemMedia, ItemSeparator, ItemTitle } from "@hx/ui/ui/item";
import { Tree, type TreeNode } from "@hx/ui/ui/tree";
import { api, type TokenView, type WorkspaceView as WS } from "@/lib/api";
import { ago, cn } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { useConfirm } from "@/components/confirm";
import { splitTemp, TempFold, tempLabel } from "@/components/TempFold";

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
  const { shown, folded } = splitTemp(tokens);
  return (
    <>
      <TokenList tokens={shown} run={run} onPrompt={onPrompt} />
      <TempFold count={folded.length} className="rounded-md border">
        <div className="border-t p-1">
          <TokenList tokens={folded} run={run} onPrompt={onPrompt} />
        </div>
      </TempFold>
    </>
  );
}

function TokenList({ tokens, run, onPrompt }: { tokens: TokenView[]; run: Run; onPrompt: Prompt }) {
  if (!tokens.length) return null;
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

  // a project's sessions; offline temp ones under one collapsed child
  const sessionNode = (pt: TokenView): TreeNode => {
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
    };
  };
  const sessionNodes = (p: WS): TreeNode[] => {
    const { shown, folded } = splitTemp(p.tokens);
    const nodes = shown.map(sessionNode);
    if (folded.length)
      nodes.push({
        id: "f:" + p.id,
        label: <span className="text-muted-foreground">{tempLabel(folded.length)}</span>,
        textValue: tempLabel(folded.length),
        children: folded.map(sessionNode),
      });
    return nodes;
  };

  const nodes: TreeNode[] = [
    {
      id: "home",
      label: ws.name,
      icon: <BookOpen className="text-muted-foreground" />,
      trailing: <Badge variant="outline">{projects.length} 个项目</Badge>,
      children: projects.map((p) => ({
        id: "p:" + p.id,
        label: p.name,
        textValue: p.name,
        icon: <FolderGit2 className="text-muted-foreground" />,
        trailing: (
          <Badge variant="outline" dot={p.online ? "success" : "muted"}>
            {p.online} 在线 / {p.tokens.length}
          </Badge>
        ),
        children: p.tokens.length
          ? sessionNodes(p)
          : [{ id: "e:" + p.id, label: <span className="text-muted-foreground">还没有连接</span>, textValue: "还没有连接", disabled: true }],
      })),
    },
  ];
  const branches = ["home", ...projects.map((p) => "p:" + p.id)];

  return (
    <div className="grid gap-4">
      <Section
        icon={<BookOpen />}
        title="home 库自己的连接"
        hint={`直接用 ${ws.name} 的令牌登录的会话, 不经过任何项目`}
        count={
          <Badge variant="outline" dot={own.some((t) => t.online) ? "success" : "muted"}>
            {own.length} 个
          </Badge>
        }
      >
        {own.length ? (
          <TokenItems tokens={own} run={run} onPrompt={onPrompt} />
        ) : (
          <p className="text-muted-foreground px-2 py-1 text-sm">还没有。在下面新建一个。</p>
        )}
        {children && <div className="border-t px-2 pt-3">{children}</div>}
      </Section>

      <Section
        icon={<FolderGit2 />}
        title="来自项目的连接"
        hint="关联了这个 home 库的项目, 它们的每个会话在这里自动有一个同名连接, 按 home 库 → 项目 → 会话展开"
        count={<Badge variant="outline">{projects.length} 个项目</Badge>}
      >
        {projects.length ? (
          <Tree aria-label="来自项目的连接" nodes={nodes} defaultExpanded={branches} selectionMode="none" expandOnClick lines />
        ) : (
          <p className="text-muted-foreground px-2 py-1 text-sm">还没有项目关联它。在项目工作区的「设置 → 关联 home 库」里选它。</p>
        )}
      </Section>

      {orphan.length > 0 && (
        <Section
          icon={<Unlink />}
          title="已无项目使用"
          hint="取消关联或删掉项目连接后留下的自动连接, 可以删掉"
          count={<Badge variant="outline">{orphan.length} 个</Badge>}
        >
          <TokenItems tokens={orphan} run={run} onPrompt={onPrompt} />
        </Section>
      )}
    </div>
  );
}

// One bordered panel: a quiet header row, then the list.
function Section({
  icon,
  title,
  hint,
  count,
  children,
}: {
  icon: React.ReactNode;
  title: string;
  hint: string;
  count: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <section className="bg-card overflow-hidden rounded-xl border">
      <header className="flex flex-wrap items-center gap-x-2 gap-y-0.5 border-b px-4 py-2.5">
        <span className="text-muted-foreground [&_svg]:size-4">{icon}</span>
        <h3 className="text-sm font-semibold">{title}</h3>
        {count}
        <p className="text-muted-foreground basis-full pl-6 text-xs">{hint}</p>
      </header>
      <div className="grid gap-3 p-2">{children}</div>
    </section>
  );
}
