// Prompt template editor: one tab per section in a monaco editor, live preview of every mix.
import * as React from "react";
import { toast } from "sonner";
import { Copy, FolderGit2, HardDrive, RotateCcw, Save, Undo2 } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { copyToClipboard } from "@hx/ui/ui/copy-field";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { Tabs, TabsList, TabsTrigger } from "@hx/ui/ui/tabs";
import { api } from "@/lib/api";
import { CodeEditor } from "@/components/ui/code-editor";
import { Mono } from "@/components/ui/mono";

type Section = { name: string; label: string; hint: string; text: string; shipped: string };
type Var = { key: string; desc: string; sample: string };
type Store = { mode: "source" | "data"; dir: string; dirty?: string[] };
type PromptState = { sections: Section[]; vars: Var[]; store: Store };
type Preview = { key: string; label: string; text: string };

export const PROMPT_SECTIONS = ["base", "copy", "standalone", "home", "pstack", "parallel", "cloud"];
export const PROMPT_PREVIEWS = ["solo", "solo-parallel", "home", "home-parallel", "home-pstack", "home-pstack-parallel", "home-nocopy"];

export default function PromptsView({
  section,
  preview,
  onSection,
  onPreview,
}: {
  section: string;
  preview: string;
  onSection: (s: string) => void;
  onPreview: (p: string) => void;
}) {
  const [state, setState] = React.useState<PromptState | null>(null);
  const [draft, setDraft] = React.useState<Record<string, string>>({});
  const [previews, setPreviews] = React.useState<Preview[]>([]);
  const [saving, setSaving] = React.useState(false);

  const adopt = React.useCallback((s: PromptState) => {
    setState(s);
    setDraft(Object.fromEntries(s.sections.map((x) => [x.name, x.text])));
  }, []);

  React.useEffect(() => {
    api<PromptState>("GET", "api/prompts").then(adopt, (e) => toast.error((e as Error).message));
  }, [adopt]);

  React.useEffect(() => {
    if (!state) return;
    const t = setTimeout(() => {
      api<{ previews: Preview[] }>("POST", "api/prompts/preview", { sections: draft }).then(
        (r) => setPreviews(r.previews),
        () => {},
      );
    }, 200);
    return () => clearTimeout(t);
  }, [draft, state]);

  if (!state) return <Skeleton className="h-96 w-full" />;

  const changed = state.sections.filter((s) => draft[s.name] !== s.text).map((s) => s.name);
  const cur = state.sections.find((s) => s.name === section) ?? state.sections[0];
  const shown = previews.find((p) => p.key === preview) ?? previews[0];
  async function save() {
    setSaving(true);
    try {
      adopt(await api<PromptState>("PUT", "api/prompts", { sections: draft }));
      toast.success("提示词已保存");
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="grid gap-4">
      <div className="flex flex-wrap items-center gap-3">
        <div className="grid gap-1">
          <h1 className="text-xl font-semibold">连接提示词</h1>
          <p className="text-muted-foreground text-sm">每个连接的提示由几段拼成: 基础 + (单独工作区 或 接入 home 库) + (开了并行编辑时再加并行段)。</p>
        </div>
        <div className="ml-auto flex items-center gap-2">
          {changed.length > 0 && <Badge dot="warning">{changed.length} 段未保存</Badge>}
          <Button variant="outline" disabled={!changed.length || saving} onClick={() => adopt(state)}>
            <Undo2 />
            放弃修改
          </Button>
          <Button disabled={!changed.length || saving} onClick={save}>
            <Save />
            保存
          </Button>
        </div>
      </div>

      <StoreNote store={state.store} />

      <div className="grid items-start gap-4 xl:grid-cols-2">
        <Panel>
          <Tabs value={cur.name} onValueChange={onSection}>
            <PanelHead title="编辑">
              <TabsList variant="line">
                {state.sections.map((s) => (
                  <TabsTrigger key={s.name} value={s.name}>
                    {s.label}
                    {draft[s.name] !== s.text && <span className="bg-warning size-1.5 rounded-full" aria-label="未保存" />}
                  </TabsTrigger>
                ))}
              </TabsList>
            </PanelHead>
          </Tabs>
          <div className="flex min-h-9 items-center gap-2 border-b px-4 py-1">
            <p className="text-muted-foreground min-w-0 flex-1 truncate text-xs">{cur.hint}</p>
            {draft[cur.name] !== cur.shipped && <Badge variant="secondary">已改过默认</Badge>}
            <Button
              size="xs"
              variant="ghost"
              disabled={draft[cur.name] === cur.shipped}
              onClick={() => setDraft({ ...draft, [cur.name]: cur.shipped })}
              title="编辑框换回随版本发布的默认文本, 保存后生效"
            >
              <RotateCcw />
              恢复默认
            </Button>
          </div>
          <CodeEditor
            key={cur.name}
            aria-label={cur.label}
            value={draft[cur.name] ?? ""}
            onChange={(v) => setDraft((d) => ({ ...d, [cur.name]: v }))}
            minHeight={360}
            maxHeight={680}
          />
          <div className="text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 border-t px-4 py-2 text-xs">
            <span>占位符</span>
            {state.vars.map((v) => (
              <span key={v.key} title={`示例: ${v.sample}`}>
                <Mono className="text-foreground text-xs">{`{{${v.key}}}`}</Mono> {v.desc}
              </span>
            ))}
          </div>
        </Panel>

        <Panel>
          <Tabs value={shown?.key ?? preview} onValueChange={onPreview}>
            <PanelHead title="预览">
              <TabsList variant="line">
                {previews.map((p) => (
                  <TabsTrigger key={p.key} value={p.key}>
                    {p.label}
                  </TabsTrigger>
                ))}
              </TabsList>
              <Button
                size="icon-xs"
                variant="ghost"
                className="ml-auto"
                disabled={!shown}
                onClick={() => shown && copyToClipboard(shown.text).then(() => toast.success("已复制"))}
                title="复制这份预览"
                aria-label="复制这份预览"
              >
                <Copy />
              </Button>
            </PanelHead>
          </Tabs>
          <p className="text-muted-foreground flex min-h-9 items-center border-b px-4 py-1 text-xs">用示例值拼出的完整提示, 跟着编辑实时更新。</p>
          {shown ? (
            <CodeEditor aria-label={`${shown.label} 预览`} value={shown.text} readOnly lineNumbers={false} minHeight={360} maxHeight={760} />
          ) : (
            <Skeleton className="m-4 h-72" />
          )}
        </Panel>
      </div>
    </section>
  );
}

function Panel({ children }: { children: React.ReactNode }) {
  return <div className="bg-card min-w-0 overflow-hidden rounded-xl border">{children}</div>;
}

function PanelHead({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 items-center gap-4 border-b px-4">
      <h2 className="shrink-0 text-sm font-semibold">{title}</h2>
      {children}
    </div>
  );
}

function StoreNote({ store }: { store: Store }) {
  const dirty = store.dirty?.map((d) => d.slice(3)) ?? [];
  return (
    <p className="text-muted-foreground flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs">
      {store.mode === "source" ? <FolderGit2 className="size-3.5" /> : <HardDrive className="size-3.5" />}
      <span>{store.mode === "source" ? "保存到源码仓库" : "保存到本机数据目录"}</span>
      <Mono className="text-foreground text-xs">{store.dir}</Mono>
      {store.mode === "source" ? (
        dirty.length ? (
          <span>
            · 还没提交 <Mono className="text-xs">{dirty.join(", ")}</Mono>
          </span>
        ) : (
          <span>· 和仓库里提交的一致, 用 git 提交推送就能分发到别的机器</span>
        )
      ) : (
        <span>· 没找到 hxoa 的源码仓库, 只在这台机器生效, 和默认一样的段不单独存</span>
      )}
    </p>
  );
}
