// Prompt template editor: one tab per section, live preview of every mix.
import * as React from "react";
import { toast } from "sonner";
import { FolderGit2, HardDrive, RotateCcw, Save, Undo2 } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@hx/ui/ui/alert";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@hx/ui/ui/card";
import { CopyField } from "@hx/ui/ui/copy-field";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@hx/ui/ui/tabs";
import { Textarea } from "@hx/ui/ui/textarea";
import { api } from "@/lib/api";

type Section = { name: string; label: string; hint: string; text: string; shipped: string };
type Var = { key: string; desc: string; sample: string };
type Store = { mode: "source" | "data"; dir: string; dirty?: string[] };
type PromptState = { sections: Section[]; vars: Var[]; store: Store };
type Preview = { key: string; label: string; text: string };

export const PROMPT_SECTIONS = ["base", "standalone", "home", "parallel"];
export const PROMPT_PREVIEWS = ["solo", "solo-parallel", "home", "home-parallel"];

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
    <section className="grid gap-5">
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

      <div className="grid gap-5 xl:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>编辑</CardTitle>
            <CardDescription>
              占位符:{" "}
              {state.vars.map((v) => (
                <Badge key={v.key} variant="outline" className="mr-1 mb-1 font-mono" title={`示例: ${v.sample}`}>
                  {`{{${v.key}}}`} {v.desc}
                </Badge>
              ))}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <Tabs value={section} onValueChange={onSection}>
              <TabsList variant="line">
                {state.sections.map((s) => (
                  <TabsTrigger key={s.name} value={s.name}>
                    {s.label}
                    {draft[s.name] !== s.text && <span className="bg-warning size-1.5 rounded-full" aria-label="未保存" />}
                  </TabsTrigger>
                ))}
              </TabsList>
              {state.sections.map((s) => (
                <TabsContent key={s.name} value={s.name} className="grid gap-3 pt-3">
                  <div className="flex items-center gap-2">
                    <p className="text-muted-foreground flex-1 text-sm">{s.hint}</p>
                    {draft[s.name] !== s.shipped && <Badge variant="secondary">已改过默认</Badge>}
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={draft[s.name] === s.shipped}
                      onClick={() => setDraft({ ...draft, [s.name]: s.shipped })}
                      title="编辑框换回随版本发布的默认文本, 保存后生效"
                    >
                      <RotateCcw />
                      恢复默认
                    </Button>
                  </div>
                  <Textarea
                    aria-label={s.label}
                    className="min-h-48 font-mono text-xs leading-relaxed"
                    value={draft[s.name] ?? ""}
                    onChange={(e) => setDraft({ ...draft, [s.name]: e.target.value })}
                    spellCheck={false}
                  />
                </TabsContent>
              ))}
            </Tabs>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>预览</CardTitle>
            <CardDescription>用示例值拼出四种组合, 跟着编辑实时更新。</CardDescription>
          </CardHeader>
          <CardContent>
            <Tabs value={preview} onValueChange={onPreview}>
              <TabsList variant="line">
                {previews.map((p) => (
                  <TabsTrigger key={p.key} value={p.key}>
                    {p.label}
                  </TabsTrigger>
                ))}
              </TabsList>
              {previews.map((p) => (
                <TabsContent key={p.key} value={p.key} className="pt-3">
                  <CopyField value={p.text} multiline wrap="anywhere" maxHeight={900} mono variant="muted" aria-label={`${p.label} 预览`} />
                </TabsContent>
              ))}
            </Tabs>
          </CardContent>
        </Card>
      </div>
    </section>
  );
}

function StoreNote({ store }: { store: Store }) {
  if (store.mode === "source")
    return (
      <Alert variant="info">
        <FolderGit2 />
        <AlertTitle>保存到源码仓库</AlertTitle>
        <AlertDescription>
          <span>
            写进 <code className="font-mono">{store.dir}</code>, 用 git 提交推送就能分发到别的机器。
          </span>
          {store.dirty?.length ? (
            <span>
              还没提交: <code className="font-mono">{store.dirty.map((d) => d.slice(3)).join(", ")}</code>
            </span>
          ) : (
            <span>和仓库里提交的一致。</span>
          )}
        </AlertDescription>
      </Alert>
    );
  return (
    <Alert>
      <HardDrive />
      <AlertTitle>保存到本机数据目录</AlertTitle>
      <AlertDescription>
        <span>
          没找到 hxoa 的源码仓库, 改动存在 <code className="font-mono">{store.dir}</code>, 只在这台机器生效; 和默认一样的段不单独存。
        </span>
      </AlertDescription>
    </Alert>
  );
}
