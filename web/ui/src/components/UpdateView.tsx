import * as React from "react";
import { toast } from "sonner";
import { ArrowUpCircle, CheckCircle2, FolderGit2, GitBranch, Hammer, Loader2, RefreshCw, RotateCw, XCircle } from "lucide-react";
import { api, type UpdateInfo, type UpdateJob } from "@/lib/api";
import { ago, cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Mono } from "@/components/ui/mono";
import { useConfirm } from "@/components/confirm";

// The update area: current version, check for updates, one button that
// updates and restarts (a GitHub release, or a pull + build of the source
// checkout hxoad came from), and a plain restart. The job runs on the server;
// this page polls its log and reloads once the new process answers.

const CHECK_EVERY = 30 * 60 * 1000;

// useUpdateInfo keeps the update status fresh for the header and the page.
export function useUpdateInfo() {
  const [info, setInfo] = React.useState<UpdateInfo | null>(null);
  const [checking, setChecking] = React.useState(false);
  const check = React.useCallback(async (fetch: boolean) => {
    if (fetch) setChecking(true);
    try {
      const r = await api<{ update: UpdateInfo }>("GET", "api/update" + (fetch ? "?fetch=1" : ""));
      setInfo(r.update);
      return r.update;
    } catch {
      return null;
    } finally {
      if (fetch) setChecking(false);
    }
  }, []);
  React.useEffect(() => {
    check(true);
    const t = setInterval(() => check(true), CHECK_EVERY);
    return () => clearInterval(t);
  }, [check]);
  return { info, setInfo, checking, check };
}

const FROM_TEXT: Record<string, string> = {
  env: "由环境变量 HXOA_SOURCE_DIR 指定",
  setting: "在这里设置的",
  build: "上次从源码构建时记下的",
  exe: "当前程序所在的仓库",
};

const shortRev = (r?: string) => (r ? r.slice(0, 9) : "");
const fmtTime = (t: string) => {
  const d = new Date(t);
  return isNaN(d.getTime()) ? t : d.toLocaleString();
};

export default function UpdateView({
  server,
  upd,
}: {
  server: string;
  upd: ReturnType<typeof useUpdateInfo>;
}) {
  const confirm = useConfirm();
  const { info, setInfo, checking, check } = upd;
  const [job, setJob] = React.useState<UpdateJob | null>(null);
  const watching = React.useRef(false);
  const sawRestart = React.useRef(false);
  const logRef = React.useRef<HTMLPreElement>(null);

  React.useEffect(() => {
    if (info?.job && !job) setJob(info.job);
  }, [info, job]);

  // Poll the job while it runs; after a restart the new process reports it done.
  const poll = React.useCallback(async () => {
    if (watching.current) return;
    watching.current = true;
    try {
      for (;;) {
        await new Promise((r) => setTimeout(r, 1000));
        let j: UpdateJob | null = null;
        try {
          j = (await api<{ job: UpdateJob | null }>("GET", "api/update/job")).job;
        } catch {
          continue; // down while it restarts
        }
        if (!j) break;
        setJob(j);
        if (j.state === "restarting") sawRestart.current = true;
        if (j.state === "done" || j.state === "failed") {
          if (sawRestart.current && j.state === "done") {
            toast.success(`已重启, 现在是 ${j.to ?? ""}`);
            setTimeout(() => location.reload(), 600);
          } else if (j.state === "failed") {
            toast.error(j.error || "失败了");
            check(false);
          }
          break;
        }
      }
    } finally {
      watching.current = false;
    }
  }, [check]);

  React.useEffect(() => {
    if (job && (job.state === "running" || job.state === "restarting")) poll();
  }, [job, poll]);

  React.useEffect(() => {
    logRef.current?.scrollTo({ top: logRef.current.scrollHeight });
  }, [job?.log.length]);

  const busy = !!job && (job.state === "running" || job.state === "restarting");
  const src = info?.source;

  async function start(kind: "update" | "restart") {
    const title =
      kind === "restart"
        ? "重启 hxoad?"
        : src
          ? src.behind > 0
            ? `拉取 ${src.behind} 个提交, 构建并重启?`
            : "按当前源码重新构建并重启?"
          : `升级到 ${info?.latest} 并重启?`;
    const swap = info?.hot
      ? "热切换: 正在处理的请求先做完, 运行中的命令和隧道不中断, AI 那边无感。"
      : "正在运行的命令会中断, 连接会断开几秒, 之后自动恢复。";
    const description =
      kind === "restart"
        ? swap
        : src
          ? `在 ${src.dir} 里 git pull --ff-only, 构建面板和 hxoad, 校验通过才切换; 任何一步失败, 正在运行的版本都不受影响。${info?.hot ? swap : ""}`
          : `从 GitHub 下载新版, 校验通过才切换。${swap}`;
    if (!(await confirm({ title, description, confirm: kind === "restart" ? "重启" : "开始" }))) return;
    try {
      const r = await api<{ job: UpdateJob }>("POST", kind === "restart" ? "api/restart" : "api/update");
      sawRestart.current = false;
      setJob(r.job);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  const canUpdate = !busy && (src ? src.ready : !!info?.available);
  const updateLabel = src ? (src.behind > 0 ? `更新到 ${src.upstream_version || "最新"} 并重启` : "重新构建并重启") : info?.available ? `升级到 ${info.latest} 并重启` : "已是最新";

  return (
    <section className="grid gap-5">
      <div className="flex flex-wrap items-center gap-2">
        <h1 className="text-xl font-semibold">版本与更新</h1>
        {info && <Badge variant="outline">{info.mode === "source" ? "源码安装" : "发布版"}</Badge>}
        {info?.available && <Badge variant="success">有新版本</Badge>}
      </div>

      <div className="bg-card grid gap-4 rounded-xl border p-5">
        <div className="flex flex-wrap items-start gap-4">
          <div className="min-w-0 flex-1">
            <div className="text-muted-foreground text-xs">正在运行</div>
            <div className="mt-0.5 text-lg font-semibold">{server}</div>
            <div className="text-muted-foreground mt-1 grid gap-0.5 text-xs">
              {info?.build.revision && (
                <span>
                  提交 <Mono className="text-xs">{shortRev(info.build.revision)}</Mono>
                  {info.build.modified && " (构建时有未提交的改动)"}
                  {info.build.time && ` · ${fmtTime(info.build.time)}`}
                </span>
              )}
              {info?.running && (
                <span className="break-all">
                  程序 <Mono className="text-xs">{info.running}</Mono>
                </span>
              )}
            </div>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" onClick={() => check(true)} disabled={checking || busy}>
              {checking ? <Loader2 className="animate-spin" /> : <RefreshCw />}
              检查更新
            </Button>
            <Button variant="outline" onClick={() => start("restart")} disabled={busy}>
              <RotateCw />
              重启
            </Button>
            <Button onClick={() => start("update")} disabled={!canUpdate}>
              {busy && job?.kind !== "restart" ? <Loader2 className="animate-spin" /> : src && src.behind === 0 ? <Hammer /> : <ArrowUpCircle />}
              {updateLabel}
            </Button>
          </div>
        </div>

        {!info && <p className="text-muted-foreground text-sm">正在读取更新状态…</p>}
        {info && !src && (
          <div className="text-sm">
            {info.error ? (
              <p className="text-destructive">查不到最新版本: {info.error}</p>
            ) : info.available ? (
              <p>
                GitHub 上有 {info.latest}
                {info.notes && (
                  <>
                    {" · "}
                    <a href={info.notes} target="_blank" rel="noreferrer" className="text-primary underline-offset-4 hover:underline">
                      更新说明
                    </a>
                  </>
                )}
              </p>
            ) : (
              <p className="text-muted-foreground">已是 GitHub 上的最新版本{info.latest ? ` (${info.latest})` : ""}。</p>
            )}
          </div>
        )}
        {src && <SourceStatus src={src} />}
      </div>

      {info && <SourceDirSetting info={info} disabled={busy} onSaved={setInfo} />}

      {job && (
        <div className="bg-card grid gap-3 rounded-xl border p-5">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <JobBadge job={job} />
            <span className="font-medium">{job.kind === "restart" ? "重启" : job.kind === "source" ? "从源码更新" : "从 GitHub 升级"}</span>
            {job.step && busy && <span className="text-muted-foreground">· {job.step}</span>}
            <span className="text-muted-foreground ml-auto text-xs">
              {job.from}
              {job.to && job.to !== job.from && ` → ${job.to}`} · {ago(job.started)}
            </span>
          </div>
          {job.error && <p className="text-destructive text-sm">{job.error}</p>}
          <pre ref={logRef} className="bg-muted/50 max-h-80 overflow-auto rounded-md p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap">
            {job.log.length ? job.log.join("\n") : "…"}
          </pre>
        </div>
      )}
    </section>
  );
}

function JobBadge({ job }: { job: UpdateJob }) {
  if (job.state === "done")
    return (
      <Badge variant="success">
        <CheckCircle2 />
        完成
      </Badge>
    );
  if (job.state === "failed")
    return (
      <Badge variant="destructive">
        <XCircle />
        失败, 当前版本未变
      </Badge>
    );
  return (
    <Badge variant="secondary">
      <Loader2 className="animate-spin" />
      {job.state === "restarting" ? "重启中" : "进行中"}
    </Badge>
  );
}

function SourceStatus({ src }: { src: NonNullable<UpdateInfo["source"]> }) {
  return (
    <div className="grid gap-3 text-sm">
      <div className="text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1">
        <span className="flex min-w-0 items-center gap-1.5">
          <FolderGit2 className="size-4 shrink-0" />
          <Mono className="break-all">{src.dir}</Mono>
        </span>
        {src.branch && (
          <span className="flex items-center gap-1.5">
            <GitBranch className="size-4" />
            <Mono>{src.branch}</Mono>
            {src.upstream && (
              <>
                → <Mono>{src.upstream}</Mono>
              </>
            )}
          </span>
        )}
        {src.head && (
          <span>
            HEAD <Mono>{shortRev(src.head)}</Mono>
            {src.head_version && ` (${src.head_version})`}
          </span>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant={src.behind > 0 ? "success" : "secondary"}>落后 {src.behind}</Badge>
        {src.ahead > 0 && <Badge variant="outline">领先 {src.ahead}</Badge>}
        {!src.built && src.head && <Badge variant="outline">运行的不是 HEAD 的构建</Badge>}
        {src.fetched_at && !src.fetched_at.startsWith("0001") && <span className="text-muted-foreground text-xs">上次 fetch {ago(src.fetched_at)}</span>}
      </div>
      {src.error && <p className="text-destructive">{src.error}</p>}
      {src.fetch_error && <p className="text-destructive">{src.fetch_error}</p>}
      {src.reason && <p className={cn(src.ready ? "text-muted-foreground" : "text-destructive")}>{src.reason}</p>}
      {src.dirty && src.dirty.length > 0 && (
        <pre className="bg-muted/50 max-h-40 overflow-auto rounded-md p-3 font-mono text-xs">{src.dirty.join("\n")}</pre>
      )}
      {src.commits && src.commits.length > 0 && (
        <div className="divide-y rounded-lg border">
          {src.commits.map((c) => (
            <div key={c.hash} className="flex gap-3 px-3 py-2">
              <Mono className="text-muted-foreground shrink-0 text-xs leading-5">{c.hash}</Mono>
              <span className="min-w-0 text-sm">{c.subject}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function SourceDirSetting({ info, disabled, onSaved }: { info: UpdateInfo; disabled: boolean; onSaved: (u: UpdateInfo) => void }) {
  const src = info.source;
  const fromEnv = src?.from === "env";
  const [dir, setDir] = React.useState(src?.from === "setting" ? src.dir : "");
  const [saving, setSaving] = React.useState(false);
  async function save(d: string) {
    setSaving(true);
    try {
      const r = await api<{ update: UpdateInfo }>("POST", "api/update/source", { dir: d });
      onSaved(r.update);
      setDir(d && r.update.source ? r.update.source.dir : "");
      toast.success(d ? "已设置源码目录" : "已清除源码目录");
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSaving(false);
    }
  }
  return (
    <div className="bg-card grid gap-3 rounded-xl border p-5">
      <div>
        <div className="text-sm font-medium">源码目录</div>
        <p className="text-muted-foreground mt-1 text-sm leading-relaxed">
          {src
            ? `从 ${src.dir} 更新 (${FROM_TEXT[src.from] ?? src.from})。`
            : "没有找到 hxoad 的源码目录, 现在按 GitHub 发布版更新。"}
          如果你是从本地源码构建再拷到别处运行 (如 ~/.local/bin), 在这里填源码仓库的路径, 更新时就会 git pull 并重新构建。
        </p>
      </div>
      {fromEnv ? (
        <p className="text-muted-foreground text-sm">要改, 修改 hxoad 启动时的 HXOA_SOURCE_DIR。</p>
      ) : (
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            save(dir.trim());
          }}
        >
          <Input value={dir} onChange={(e) => setDir(e.target.value)} placeholder="如 ~/code/hxoa" className="max-w-96 font-mono text-[0.8125rem]" disabled={disabled || saving} />
          <Button type="submit" variant="outline" disabled={disabled || saving || !dir.trim()}>
            保存
          </Button>
          {src?.from === "setting" && (
            <Button type="button" variant="ghost" disabled={disabled || saving} onClick={() => save("")}>
              清除
            </Button>
          )}
        </form>
      )}
      {!src && info.candidates && info.candidates.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">工作区里的 hxoa 仓库:</span>
          {info.candidates.map((c) => (
            <Button key={c} size="sm" variant="outline" disabled={disabled || saving} onClick={() => save(c)}>
              <FolderGit2 />
              <Mono className="text-xs">{c}</Mono>
            </Button>
          ))}
        </div>
      )}
    </div>
  );
}
