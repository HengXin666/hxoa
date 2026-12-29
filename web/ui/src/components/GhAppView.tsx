// GitHub App: which App the agents' gh and git act as (hxoad gh-app), its token, and turning it off.
// Setting it up stays on the command line, since the private key lives on this machine.
import * as React from "react";
import { toast } from "sonner";
import { Bot, CheckCircle2, Copy, Pencil, Power, RefreshCw, Users, XCircle } from "lucide-react";
import { api, type GhApp } from "@/lib/api";
import { copyText } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Mono } from "@/components/ui/mono";
import { useConfirm } from "@/components/confirm";

const fmt = (t: string) => new Date(t).toLocaleString();

export default function GhAppView({ run }: { run: Run }) {
  const [v, setV] = React.useState<GhApp | null>(null);
  const confirm = useConfirm();
  const [draft, setDraft] = React.useState<string | null>(null);
  const load = React.useCallback(async () => {
    try {
      setV((await api<{ gh_app: GhApp }>("GET", "api/gh-app")).gh_app);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }, []);
  React.useEffect(() => {
    load();
  }, [load]);

  async function off() {
    const ok = await confirm({
      title: "关闭 GitHub App?",
      description: "删掉 github-app.json, 和 hxoad gh-app off 一样。下一条命令起, 智能体的 gh 和 git 回到你自己的 gh 登录。私钥文件不动, 之后可以再 set。",
      confirm: "关闭",
      destructive: true,
    });
    if (ok) await run(async () => setV((await api<{ gh_app: GhApp }>("DELETE", "api/gh-app")).gh_app), "已关闭 GitHub App");
  }

  async function saveCoauthors(coauthors: string[] | null, msg: string) {
    await run(async () => {
      setV((await api<{ gh_app: GhApp }>("PUT", "api/gh-app/coauthors", { coauthors })).gh_app);
      setDraft(null);
    }, msg);
  }
  const draftList = (draft ?? "")
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean);

  const setCmd = `hxoad gh-app set --app-id <App ID> --key <私钥.pem> -data ${v?.data_dir ?? "<数据目录>"}`;
  const a = v?.app;
  const tok = v?.token;
  return (
    <section className="grid gap-6">
      <div className="flex items-center gap-2">
        <h1 className="text-xl font-semibold">GitHub App</h1>
        {v && (v.configured ? <Badge variant={tok ? "success" : "destructive"}>{tok ? "在用" : "取不到令牌"}</Badge> : <Badge variant="secondary">未配置</Badge>)}
        <Button size="icon-sm" variant="ghost" className="ml-auto" title="刷新" onClick={load}>
          <RefreshCw />
        </Button>
      </div>
      <p className="text-muted-foreground text-sm">
        配了 App 后, 智能体经 hxoa 跑的 gh 和 git, 以及 gh attach 传图, 用 App 的安装令牌: 走 App 自己的额度, 以 bot 身份出现; 安装范围外的仓库照旧用你自己的登录。
      </p>

      {v && !v.configured && (
        <div className="bg-card grid gap-3 rounded-xl border p-5 text-sm">
          <div className="font-medium">还没有配置, gh 和 git 用你自己的 gh 登录</div>
          <div className="text-muted-foreground">私钥只在这台机器上, 在 hxoad 所在机器的终端里跑:</div>
          <div className="flex items-center gap-2">
            <pre className="bg-muted min-w-0 flex-1 rounded-lg p-3 font-mono text-xs break-all whitespace-pre-wrap">{setCmd}</pre>
            <Button
              size="icon-sm"
              variant="ghost"
              title="复制"
              onClick={async () => {
                await copyText(setCmd);
                toast.success("已复制");
              }}
            >
              <Copy />
            </Button>
          </div>
          <div className="text-muted-foreground">不用重启 hxoad, 下一条命令起生效; 然后回来刷新这页。</div>
        </div>
      )}

      {v?.configured && (
        <div className="bg-card grid gap-4 rounded-xl border p-5 text-sm">
          {v.error && (
            <div className="text-destructive flex items-start gap-2">
              <XCircle className="mt-0.5 size-4 shrink-0" />
              <span className="min-w-0 break-all">{v.error}</span>
            </div>
          )}
          {a && (
            <dl className="text-muted-foreground grid grid-cols-[auto_1fr] gap-x-6 gap-y-2">
              <dt>App</dt>
              <dd className="text-foreground">
                {a.slug} <span className="text-muted-foreground">(ID {a.app_id})</span>
              </dd>
              <dt>安装</dt>
              <dd className="text-foreground">
                {a.account} <span className="text-muted-foreground">(安装 ID {a.installation_id})</span>
              </dd>
              <dt>仓库</dt>
              <dd className="text-foreground">
                {!tok ? (
                  <span className="text-muted-foreground">取到令牌后才知道</span>
                ) : tok.all ? (
                  `${a.account} 的全部仓库`
                ) : (
                  <div className="flex flex-wrap gap-1">
                    {(tok.repos ?? []).map((r) => (
                      <Badge key={r} variant="outline">
                        <Mono>{r}</Mono>
                      </Badge>
                    ))}
                  </div>
                )}
              </dd>
              <dt>身份</dt>
              <dd className="text-foreground flex items-center gap-1.5">
                <Bot className="size-4" />
                <Mono>
                  {a.bot} &lt;{a.bot_email}&gt;
                </Mono>
              </dd>
              <dt>合作者</dt>
              <dd className="text-foreground grid gap-2">
                {draft === null ? (
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Users className="size-4" />
                    {(v.coauthors ?? []).length === 0 ? (
                      <span className="text-muted-foreground">不带 Co-authored-by</span>
                    ) : (
                      (v.coauthors ?? []).map((c) => (
                        <Badge key={c} variant="outline">
                          <Mono>{c}</Mono>
                        </Badge>
                      ))
                    )}
                    {v.coauthors_default && <Badge variant="secondary">默认: 你的 gh 登录</Badge>}
                    <Button size="icon-sm" variant="ghost" title="修改" onClick={() => setDraft((v.coauthors ?? []).join("\n"))}>
                      <Pencil />
                    </Button>
                  </div>
                ) : (
                  <>
                    <textarea
                      className="border-input bg-background min-h-20 rounded-md border px-3 py-2 font-mono text-xs"
                      placeholder="每行一个: 名字 <邮箱>"
                      value={draft}
                      onChange={(e) => setDraft(e.target.value)}
                    />
                    <div className="flex flex-wrap gap-2">
                      <Button size="sm" disabled={draftList.length === 0} onClick={() => saveCoauthors(draftList, "已保存合作者")}>
                        保存
                      </Button>
                      <Button size="sm" variant="outline" onClick={() => saveCoauthors(null, "合作者恢复为你的 gh 登录")}>
                        恢复默认
                      </Button>
                      <Button size="sm" variant="outline" onClick={() => saveCoauthors([], "不再带合作者")}>
                        不带
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => setDraft(null)}>
                        取消
                      </Button>
                    </div>
                  </>
                )}
                <span className="text-muted-foreground text-xs">bot 的每个提交和 squash 合入都带 Co-authored-by, 计入这些人的贡献图</span>
              </dd>
              <dt>令牌</dt>
              <dd className="text-foreground flex items-center gap-1.5">
                {tok ? <CheckCircle2 className="text-success size-4" /> : <XCircle className="text-destructive size-4" />}
                {tok ? `可用, ${fmt(tok.expires)} 过期 (快到期时自动换新)` : "取不到, 这期间用你自己的登录"}
              </dd>
              <dt>私钥</dt>
              <dd>
                <Mono>{a.key_path}</Mono>
              </dd>
              <dt>配置</dt>
              <dd>
                <Mono>{v.path}</Mono>
              </dd>
            </dl>
          )}
          <div className="flex items-center gap-2 border-t pt-4">
            <span className="text-muted-foreground min-w-0 flex-1">换 App 或安装: 在终端重跑 hxoad gh-app set</span>
            <Button variant="outline" onClick={off}>
              <Power />
              关闭
            </Button>
          </div>
        </div>
      )}
    </section>
  );
}
