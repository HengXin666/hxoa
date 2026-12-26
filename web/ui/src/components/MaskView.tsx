// 脱敏: the global mask rules (plaintext secret -> equal-length alias) for every workspace and the home library.
import * as React from "react";
import { CheckCircle2, ChevronDown, EyeOff, Eye, GitBranch, Info, Loader2, Lock, Plus, ShieldCheck, Trash2, XCircle } from "lucide-react";
import { toast } from "sonner";
import { api, type WorkspaceView } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Mono } from "@/components/ui/mono";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useConfirm } from "@/components/confirm";

export type MaskRuleView = { n: number; secret: string; alias: string; bytes: number; icase: boolean };

export default function MaskView({ run, workspaces }: { run: Run; workspaces: WorkspaceView[] }) {
  const [rules, setRules] = React.useState<MaskRuleView[]>([]);
  const [loadErr, setLoadErr] = React.useState("");
  const confirm = useConfirm();

  const load = React.useCallback(async () => {
    try {
      const r = await api<{ rules: MaskRuleView[]; error?: string }>("GET", "api/mask");
      setRules(r.rules ?? []);
      setLoadErr(r.error ?? "");
    } catch (e) {
      toast.error((e as Error).message);
    }
  }, []);
  React.useEffect(() => {
    load();
  }, [load]);

  async function remove(r: MaskRuleView) {
    const ok = await confirm({
      title: `删除第 ${r.n} 条脱敏规则?`,
      description: `假名 ${r.alias} 不再还原, 这个机密之后会以明文发给 AI。`,
      confirm: "删除",
      destructive: true,
    });
    if (!ok) return;
    await run(async () => {
      const got = await api<{ rules: MaskRuleView[] }>("DELETE", `api/mask/rules/${r.n}`);
      setRules(got.rules ?? []);
    }, "已删除");
  }

  return (
    <section className="grid gap-6">
      <h1 className="text-xl font-semibold">脱敏</h1>
      <div className="bg-card flex gap-3 rounded-xl border p-5 text-sm">
        <ShieldCheck className="text-primary size-5 shrink-0" />
        <div className="text-muted-foreground">
          规则对所有工作区和 home 库生效: 发给 AI 的内容里机密一律换成假名, AI 发回的假名再换回机密, 本机文件始终是明文。假名和机密字节数相同。
        </div>
      </div>
      {loadErr && (
        <div className="border-destructive/40 text-destructive rounded-xl border p-4 text-sm">现有规则校验不过, 所有工作区暂时拒绝请求: {loadErr}</div>
      )}

      <div className="bg-card grid gap-3 rounded-xl border p-5">
        <div className="font-medium">规则</div>
        {rules.length === 0 ? (
          <div className="text-muted-foreground text-sm">还没有脱敏规则, 工作区内容原样发给 AI。</div>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-12">序号</TableHead>
                <TableHead>机密</TableHead>
                <TableHead className="w-16">字节数</TableHead>
                <TableHead>假名</TableHead>
                <TableHead className="w-20">忽略大小写</TableHead>
                <TableHead className="w-10" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {rules.map((r) => (
                <TableRow key={r.n}>
                  <TableCell>{r.n}</TableCell>
                  <TableCell className="max-w-48 truncate">
                    <Mono>{r.secret}</Mono>
                  </TableCell>
                  <TableCell>{r.bytes}</TableCell>
                  <TableCell className="max-w-56 truncate">
                    <Mono>{r.alias}</Mono>
                  </TableCell>
                  <TableCell>{r.icase ? "是" : "否"}</TableCell>
                  <TableCell>
                    <Button size="icon-sm" variant="ghost" title="删除" onClick={() => remove(r)}>
                      <Trash2 />
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </div>

      <AddMaskForm run={run} onSaved={setRules} />
      <RemoteHide run={run} workspaces={workspaces} onSaved={setRules} />
      <GitDisguise run={run} />
      <StrictGlobal run={run} workspaces={workspaces} />
      <MaskNotes />
    </section>
  );
}

const utf8Len = (s: string) => new TextEncoder().encode(s).length;

export type MaskFound = { rule: number; workspace: string; path: string; line: number };

type Check = { valid: boolean; error?: string; alias?: string; found?: MaskFound[]; partial?: boolean } | null;

function AddMaskForm({ run, onSaved }: { run: Run; onSaved: (r: MaskRuleView[]) => void }) {
  const [secret, setSecret] = React.useState("");
  const [alias, setAlias] = React.useState("");
  const [icase, setICase] = React.useState(false);
  const [show, setShow] = React.useState(false);
  const [checking, setChecking] = React.useState(false);
  const [check, setCheck] = React.useState<Check>(null);

  // any edit invalidates the last check
  React.useEffect(() => setCheck(null), [secret, alias, icase]);

  const sb = utf8Len(secret);
  const ab = utf8Len(alias);
  const rule = { secret, alias, icase };

  async function runCheck() {
    setChecking(true);
    try {
      const r = await api<{ valid: boolean; error?: string; rules?: MaskRuleView[]; found?: MaskFound[]; found_partial?: boolean }>("POST", "api/mask/check", {
        rules: [rule],
        append: true,
      });
      const n = r.rules?.length ?? 0;
      setCheck({
        valid: r.valid,
        error: r.error,
        alias: r.rules?.[n - 1]?.alias,
        found: (r.found ?? []).filter((f) => f.rule === n),
        partial: r.found_partial,
      });
    } catch (e) {
      setCheck({ valid: false, error: (e as Error).message });
    } finally {
      setChecking(false);
    }
  }

  async function save() {
    await run(async () => {
      const got = await api<{ rules: MaskRuleView[] }>("POST", "api/mask/rules", rule);
      onSaved(got.rules ?? []);
      setSecret("");
      setAlias("");
      setICase(false);
      setShow(false);
    }, "已添加规则");
  }

  return (
    <div className="bg-card grid gap-4 rounded-xl border p-5">
      <div className="font-medium">添加规则</div>
      <div className="grid gap-4 sm:grid-cols-2">
        <label className="grid gap-1.5 text-sm">
          <span>机密</span>
          <div className="flex items-center gap-1">
            <Input
              type={show ? "text" : "password"}
              autoComplete="off"
              spellCheck={false}
              className="font-mono text-xs"
              value={secret}
              onChange={(e) => setSecret(e.target.value)}
              placeholder="要藏起来的明文, 至少 3 字节"
            />
            <Button size="icon-sm" variant="ghost" type="button" title={show ? "隐藏" : "显示"} onClick={() => setShow(!show)}>
              {show ? <EyeOff /> : <Eye />}
            </Button>
          </div>
          <span className="text-muted-foreground text-xs">{sb} 字节</span>
        </label>
        <label className="grid gap-1.5 text-sm">
          <span>假名 (可选)</span>
          <Input
            autoComplete="off"
            spellCheck={false}
            className="font-mono text-xs"
            value={alias}
            onChange={(e) => setAlias(e.target.value)}
            placeholder="留空自动生成同长度假名"
          />
          <span className={cn("text-xs", alias && ab !== sb ? "text-destructive" : "text-muted-foreground")}>
            {alias ? `${ab} 字节${ab !== sb ? `, 要和机密一样是 ${sb} 字节` : ", 长度一致"}` : "留空时按机密长度生成"}
          </span>
        </label>
      </div>
      <div className="flex items-center gap-3 text-sm">
        <Switch checked={icase} onCheckedChange={setICase} id="mask-icase" />
        <label htmlFor="mask-icase" className="cursor-pointer">
          忽略大小写
        </label>
        <span className="text-muted-foreground text-xs">只折叠 ASCII 字母, 大小写按位搬到假名上; 机密与假名的字母位置要一致</span>
      </div>
      {check && (
        <div className={cn("flex items-start gap-2 rounded-lg border p-3 text-sm", check.valid ? "border-success/40" : "border-destructive/40 text-destructive")}>
          {check.valid ? <CheckCircle2 className="text-success size-4 shrink-0" /> : <XCircle className="size-4 shrink-0" />}
          <span className="break-all">
            {check.valid ? (alias ? "校验通过, 可以保存。" : <>校验通过。保存时会重新生成假名, 形如 <Mono>{check.alias}</Mono>。</>) : check.error}
          </span>
        </div>
      )}
      {check?.valid && alias && (check.found?.length ?? 0) > 0 && <FoundBox found={check.found!} partial={!!check.partial} />}
      <div className="flex items-center gap-2">
        <Button variant="outline" onClick={runCheck} disabled={!secret || checking}>
          {checking ? <Loader2 className="animate-spin" /> : <ShieldCheck />}
          校验
        </Button>
        <Button onClick={save} disabled={!check?.valid}>
          <Plus />
          保存
        </Button>
        {!check && secret && <span className="text-muted-foreground text-xs">先校验再保存</span>}
      </div>
    </div>
  );
}

function FoundBox({ found, partial }: { found: MaskFound[]; partial: boolean }) {
  return (
    <div className="flex items-start gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-sm text-amber-800 dark:text-amber-300">
      <Info className="size-4 shrink-0" />
      <div className="grid gap-1">
        <span>假名已在这些位置出现; 已有的会原样保留, AI 新写的按字面保留, 不会变成机密。</span>
        <ul className="grid gap-0.5 font-mono text-xs">
          {found.map((f, i) => (
            <li key={i} className="break-all">
              {f.workspace}: {f.path}
              {f.line > 0 ? `:${f.line}` : " (路径名)"}
            </li>
          ))}
        </ul>
        {partial && <span className="text-xs">只扫了一部分工作区, 可能还有别处。</span>}
      </div>
    </div>
  );
}

function MaskNotes() {
  const [open, setOpen] = React.useState(false);
  return (
    <div className="bg-card rounded-xl border">
      <button className="flex w-full items-center gap-2 px-5 py-4 text-left text-sm font-medium" onClick={() => setOpen(!open)}>
        <ChevronDown className={cn("size-4 transition-transform", !open && "-rotate-90")} />
        说明
      </button>
      {open && (
        <ul className="text-muted-foreground grid list-disc gap-1.5 px-10 pb-5 text-sm leading-relaxed">
          <li>只认原样明文 (忽略大小写的规则另认 ASCII 大小写变体); base64, URL 编码, 拆开的明文都不认。</li>
          <li>exec 的命令先把假名还原成真值再在本机执行, 能读写真实文件; 输出照常脱敏。AI 用假名写的 git commit -m 或 gh issue create 会带着真值离开本机。假名在工作区里本来就有时, 命令和搜索里的假名按字面使用, 不还原。</li>
          <li>git 的提交和 blob 哈希, sha256sum 等输出的哈希按明文算, 不改写; 只给高熵的密钥配规则。</li>
          <li>假名可以是工作区里本来就有的词: AI 改文件时, 没改动的地方 (机密和原有的假名) 按位置原样写回, AI 新写的假名按字面落盘, 不会变成机密。假名不能和别的规则互相包含或首尾重叠。</li>
          <li>规则很短时, 普通文字碰巧含假名也会被还原。</li>
        </ul>
      )}
    </div>
  );
}

type RemoteProposal = { n: number; kind: string; secret: string; bytes: number; alias: string; skip?: string };

const kindName: Record<string, string> = { owner: "账号 / 组织", repo: "仓库名", host: "私有主机", user: "URL 里的用户名", password: "URL 里的密码" };

// 隐藏仓库远程: propose rules for a workspace's git remotes (owner, repo name, ...), the owner confirms or edits the aliases, then save
function RemoteHide({ run, workspaces, onSaved }: { run: Run; workspaces: WorkspaceView[]; onSaved: (r: MaskRuleView[]) => void }) {
  const [busy, setBusy] = React.useState("");
  const [open, setOpen] = React.useState<{ ws: WorkspaceView; key: string; items: RemoteProposal[] } | null>(null);
  const gits = workspaces.filter((w) => w.git);

  async function propose(ws: WorkspaceView) {
    setBusy(ws.id);
    try {
      const r = await api<{ key: string; proposal: RemoteProposal[] }>("POST", "api/mask/remote", { workspace: ws.id });
      setOpen({ ws, key: r.key, items: r.proposal ?? [] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy("");
    }
  }

  async function save() {
    if (!open) return;
    const aliases: Record<number, string> = {};
    for (const p of open.items) if (p.n > 0) aliases[p.n] = p.alias;
    await run(async () => {
      const got = await api<{ rules: MaskRuleView[]; added: number }>("POST", "api/mask/remote", { workspace: open.ws.id, save: true, key: open.key, aliases });
      onSaved(got.rules ?? []);
      setOpen(null);
    }, "已添加规则");
  }

  const usable = open?.items.filter((p) => p.n > 0) ?? [];
  return (
    <div className="bg-card grid gap-3 rounded-xl border p-5">
      <div className="font-medium">隐藏仓库远程</div>
      <div className="text-muted-foreground text-sm">
        读工作区的 git 远端, 为账号 / 组织名, 仓库名 (以及私有主机, URL 里的凭据) 各生成一条忽略大小写的规则; 完整 URL 和 owner/name 由这几段一起遮住。确认后才保存。
      </div>
      {gits.length === 0 ? (
        <div className="text-muted-foreground text-sm">没有 git 仓库工作区。</div>
      ) : (
        <div className="flex flex-wrap gap-2">
          {gits.map((w) => (
            <Button key={w.id} variant="outline" size="sm" disabled={!!busy} onClick={() => propose(w)}>
              {busy === w.id ? <Loader2 className="animate-spin" /> : <GitBranch />}
              {w.name}
            </Button>
          ))}
        </div>
      )}
      {open && (
        <div className="grid gap-3 rounded-lg border p-3">
          <div className="text-sm">
            {open.ws.name} 的远端: {open.items.length === 0 ? "没有需要隐藏的部分" : `建议 ${usable.length} 条`}
          </div>
          {open.items.length > 0 && (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>类型</TableHead>
                  <TableHead>机密</TableHead>
                  <TableHead>假名</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {open.items.map((p, i) => (
                  <TableRow key={i}>
                    <TableCell>{kindName[p.kind] ?? p.kind}</TableCell>
                    <TableCell className="max-w-48 truncate">
                      <Mono>{p.secret}</Mono>
                    </TableCell>
                    <TableCell>
                      {p.n > 0 ? (
                        <Input
                          className="font-mono text-xs"
                          spellCheck={false}
                          value={p.alias}
                          onChange={(e) => setOpen({ ...open, items: open.items.map((q, j) => (j === i ? { ...q, alias: e.target.value } : q)) })}
                        />
                      ) : (
                        <span className="text-muted-foreground text-xs">{p.skip}</span>
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
          <div className="flex gap-2">
            <Button onClick={save} disabled={usable.length === 0}>
              <Plus />
              保存 {usable.length} 条
            </Button>
            <Button variant="ghost" onClick={() => setOpen(null)}>
              取消
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

type GitDisguiseEntry = { n: number; path: string; fake_remote: string };

// git 伪装路径: commands that run inside one of these repositories (from any workspace) see a made-up remote and made-up commit ids; nothing else changes
function GitDisguise({ run }: { run: Run }) {
  const [entries, setEntries] = React.useState<GitDisguiseEntry[]>([]);
  const [path, setPath] = React.useState("");
  const [fake, setFake] = React.useState("");
  const confirm = useConfirm();
  React.useEffect(() => {
    api<{ entries: GitDisguiseEntry[] }>("GET", "api/git-disguise")
      .then((r) => setEntries(r.entries ?? []))
      .catch((e) => toast.error((e as Error).message));
  }, []);

  async function add() {
    await run(async () => {
      const r = await api<{ entries: GitDisguiseEntry[] }>("POST", "api/git-disguise", { path: path.trim(), fake_remote: fake.trim() });
      setEntries(r.entries ?? []);
      setPath("");
      setFake("");
    }, "已添加伪装路径");
  }

  async function remove(e: GitDisguiseEntry) {
    const ok = await confirm({
      title: `取消伪装 ${e.path}?`,
      description: "之后在这个仓库里执行的命令会看到真实的远端和提交号。",
      confirm: "取消伪装",
      destructive: true,
    });
    if (!ok) return;
    await run(async () => {
      const r = await api<{ entries: GitDisguiseEntry[] }>("DELETE", `api/git-disguise/${e.n}`);
      setEntries(r.entries ?? []);
    }, "已取消伪装");
  }

  return (
    <div className="bg-card grid gap-3 rounded-xl border p-5">
      <div className="flex items-center gap-2 font-medium">
        <EyeOff className="size-4" />
        git 伪装路径
      </div>
      <div className="text-muted-foreground text-sm">
        命令在这些仓库里执行时 (工作目录在里面, 或命令里 cd / git -C 到里面, 不论从哪个工作区), AI 看到的远端地址, owner/仓库名和提交号都是假的, 发回来的假值再换回真的; 别的仓库, 别的路径和普通文字不动。假远端不填就自动生成一个内网样子的地址。
      </div>
      {entries.length === 0 ? (
        <div className="text-muted-foreground text-sm">还没有伪装路径。</div>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-12">序号</TableHead>
              <TableHead>路径</TableHead>
              <TableHead>假远端</TableHead>
              <TableHead className="w-10" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {entries.map((e) => (
              <TableRow key={e.n}>
                <TableCell>{e.n}</TableCell>
                <TableCell className="max-w-64 truncate">
                  <Mono>{e.path}</Mono>
                </TableCell>
                <TableCell className="max-w-64 truncate">
                  <Mono>{e.fake_remote}</Mono>
                </TableCell>
                <TableCell>
                  <Button size="icon-sm" variant="ghost" title="取消伪装" onClick={() => remove(e)}>
                    <Trash2 />
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Input className="min-w-64 flex-1 font-mono text-xs" spellCheck={false} placeholder="仓库的绝对路径, 如 /home/me/code/app" value={path} onChange={(e) => setPath(e.target.value)} />
        <Input className="min-w-64 flex-1 font-mono text-xs" spellCheck={false} placeholder="假远端 (可不填)" value={fake} onChange={(e) => setFake(e.target.value)} />
        <Button onClick={add} disabled={!path.trim().startsWith("/")}>
          <Plus />
          添加
        </Button>
      </div>
    </div>
  );
}

type StrictState = { global: boolean; until?: string; bwrap: boolean; linux: boolean };

// 严格模式: which workspaces have it on, and the temporary global switch
function StrictGlobal({ run, workspaces }: { run: Run; workspaces: WorkspaceView[] }) {
  const [st, setSt] = React.useState<StrictState | null>(null);
  const [hours, setHours] = React.useState("2");
  const load = React.useCallback(async () => {
    try {
      setSt(await api<StrictState>("GET", "api/mask/strict"));
    } catch (e) {
      toast.error((e as Error).message);
    }
  }, []);
  React.useEffect(() => {
    load();
  }, [load]);

  async function set(h: number) {
    await run(async () => setSt(await api<StrictState>("PUT", "api/mask/strict", { hours: h })), h > 0 ? "已临时全局开启严格模式" : "已关闭全局严格模式");
  }

  const on = workspaces.filter((w) => w.strict);
  const h = Number(hours);
  return (
    <div className="bg-card grid gap-3 rounded-xl border p-5">
      <div className="flex items-center gap-2 font-medium">
        <Lock className="size-4" />
        严格模式
      </div>
      <div className="text-muted-foreground text-sm">
        严格模式的连接看不出脱敏存在 (拒绝和提示都换成普通报错), 命令执行只放行 git / gh, 在 bwrap 沙箱里跑, 连不上面板和 agent 接口。按工作区在「设置」里开; 这里可以临时对所有工作区开启。
      </div>
      {st && (!st.linux || !st.bwrap) && (
        <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-sm text-amber-800 dark:text-amber-300">
          {st.linux ? "本机没有 bwrap" : "不是 Linux"}: 严格模式下的命令执行会全部拒绝 (读写文件照常)。
        </div>
      )}
      <div className="text-sm">已开启的工作区: {on.length === 0 ? <span className="text-muted-foreground">无</span> : on.map((w) => w.name).join(", ")}</div>
      {st?.global ? (
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <span>全局开启中, 到 {st.until ? new Date(st.until).toLocaleString() : ""} 自动关闭</span>
          <Button variant="outline" size="sm" onClick={() => set(0)}>
            立即关闭
          </Button>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span>临时全局开启</span>
          <Input className="w-20" type="number" min={0.5} max={168} step={0.5} value={hours} onChange={(e) => setHours(e.target.value)} />
          <span>小时</span>
          <Button variant="outline" size="sm" disabled={!(h > 0 && h <= 168)} onClick={() => set(h)}>
            开启
          </Button>
        </div>
      )}
    </div>
  );
}
