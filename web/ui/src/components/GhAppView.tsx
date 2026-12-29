// GitHub App: which App the agents' gh and git act as (hxoad gh-app), its token, and turning it off.
// Setting it up stays on the command line, since the private key lives on this machine.
import * as React from "react";
import { toast } from "sonner";
import { Bot, CheckCircle2, Copy, Pencil, Power, RefreshCw, Users, XCircle } from "lucide-react";
import { api, type GhApp, type GhUsage } from "@/lib/api";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { copyText } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Mono } from "@/components/ui/mono";
import { useConfirm } from "@/components/confirm";

const fmt = (t: string) => new Date(t).toLocaleString();

// left of the share the pool may spend; past its reset a bucket is full again
function Left({ u, reserve }: { u?: GhUsage; reserve: number }) {
  if (!u || !u.limit) return <span className="text-muted-foreground">未读到</span>;
  const reset = new Date(u.reset);
  const left = reset.getTime() < Date.now() ? u.limit : u.remaining;
  const usable = u.limit * (1 - reserve);
  const spent = u.limit - left >= usable;
  return (
    <span className={spent ? "text-destructive" : undefined} title={`${reset.toLocaleTimeString()} 重置`}>
      {left} / {u.limit}
    </span>
  );
}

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

  async function offRole(role: string) {
    const ok = await confirm({
      title: `关闭 ${role} 角色的 App?`,
      description: `删掉它的配置, 和 hxoad gh-app off --role ${role} 一样。这个角色的命令改用 author 的 App。`,
      confirm: "关闭",
      destructive: true,
    });
    if (ok) await run(async () => setV((await api<{ gh_app: GhApp }>("DELETE", `api/gh-app?role=${encodeURIComponent(role)}`)).gh_app), `已关闭 ${role}`);
  }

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
      {(v?.roles ?? []).length > 0 && (
        <div className="bg-card grid gap-3 rounded-xl border p-5 text-sm">
          <div className="font-medium">其他角色</div>
          <div className="text-muted-foreground">gh pr review 和评审评论用 review 角色; 其他角色靠 hxoa exec --gh-role 指定。没配的角色用上面的 App。</div>
          {(v?.roles ?? []).map((r) => (
            <div key={r.role} className="flex flex-wrap items-center gap-2 border-t pt-3">
              <Badge variant="outline">{r.role}</Badge>
              {r.app ? (
                <Mono>
                  {r.app.bot} (ID {r.app.app_id}, 安装 {r.app.account})
                </Mono>
              ) : (
                <Mono>{r.path}</Mono>
              )}
              {r.ok ? <CheckCircle2 className="text-success size-4" /> : <XCircle className="text-destructive size-4" />}
              {r.error && <span className="text-destructive min-w-0 break-all">{r.error}</span>}
              <Button size="sm" variant="outline" className="ml-auto" onClick={() => offRole(r.role)}>
                <Power />
                关闭
              </Button>
            </div>
          ))}
        </div>
      )}

      {(v?.pool ?? []).length > 0 && (
        <div className="bg-card grid gap-3 rounded-xl border p-5 text-sm">
          <div className="font-medium">令牌池</div>
          <div className="text-muted-foreground">只读的 gh (gh api GET, pr view / checks / list ...) 用加权占用最少的身份; 你的登录留出保留额度。改权重和保留: hxoad gh-app pool</div>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>身份</TableHead>
                <TableHead>REST 剩余</TableHead>
                <TableHead>GraphQL 剩余</TableHead>
                <TableHead>权重</TableHead>
                <TableHead>保留</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(v?.pool ?? []).map((m) => (
                <TableRow key={m.name}>
                  <TableCell>
                    <Mono>{m.name === "owner" ? "你的 gh 登录" : m.name.replace(/^app:/, "") + "[bot]"}</Mono>
                    {(m.roles ?? []).map((r) => (
                      <Badge key={r} variant="secondary" className="ml-1.5">
                        {r}
                      </Badge>
                    ))}
                  </TableCell>
                  <TableCell>
                    <Left u={m.usage.core} reserve={m.reserve} />
                  </TableCell>
                  <TableCell>
                    <Left u={m.usage.graphql} reserve={m.reserve} />
                  </TableCell>
                  <TableCell>{m.weight}</TableCell>
                  <TableCell>{m.reserve ? `${Math.round(m.reserve * 100)}%` : "-"}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </section>
  );
}
