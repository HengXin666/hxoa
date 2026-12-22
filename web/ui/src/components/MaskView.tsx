// 脱敏: the global mask rules (plaintext secret -> equal-length alias) for every workspace and the home library.
import * as React from "react";
import { CheckCircle2, ChevronDown, Eye, EyeOff, Info, Loader2, Plus, ShieldCheck, Trash2, XCircle } from "lucide-react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Mono } from "@/components/ui/mono";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useConfirm } from "@/components/confirm";

export type MaskRuleView = { n: number; secret: string; alias: string; bytes: number; icase: boolean };

export default function MaskView({ run }: { run: Run }) {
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
