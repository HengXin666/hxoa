import * as React from "react";
import { CheckCircle2, ChevronDown, Cloud, Copy, Loader2, Network, Power, Stethoscope, Terminal, Waypoints, XCircle, Zap } from "lucide-react";
import { toast } from "sonner";
import { api, type CheckStep, type ReachBrief, type Tunnel } from "@/lib/api";
import { unreachable, VIA_TEXT } from "@/lib/reach";
import { cn, copyText } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";
import { Mono } from "@/components/ui/mono";
import DoctorCard from "@/components/net/DoctorCard";
import ReachStats from "@/components/net/ReachStats";
import ConnQuality from "@/components/net/ConnQuality";
import { CustomForm, FixedDomainForm, LineSelect, NgrokForm } from "@/components/net/ProviderForms";

export type Health = { tone: "ok" | "wait" | "bad" | "off"; title: string };

export function tunnelHealth(t: Tunnel, publicUrl: string, reach?: ReachBrief | null): Health {
  if (publicUrl && unreachable(reach)) return { tone: "bad", title: "公网不通" };
  if (t.fixed || t.mode === "external") return publicUrl ? { tone: "ok", title: "固定地址" } : { tone: "bad", title: "未配置" };
  if (t.mode === "off") return { tone: "off", title: "未开启" };
  if (t.state === "running" && publicUrl) return { tone: "ok", title: "已连通" };
  if (t.state === "error") return { tone: "bad", title: "连接出错" };
  if (t.state === "downloading") return { tone: "wait", title: "正在下载" };
  return { tone: "wait", title: "正在连接" };
}

type Form = "" | "token" | "ngrok" | "custom";

export default function NetworkView({ tunnel: t, publicUrl, reach, run }: { tunnel: Tunnel; publicUrl: string; reach: ReachBrief; run: Run }) {
  const h = tunnelHealth(t, publicUrl, reach);
  const [check, setCheck] = React.useState<{ healthy: boolean; steps: CheckStep[] } | null>(null);
  const [checking, setChecking] = React.useState(false);
  const [form, setForm] = React.useState<Form>("");
  const [logs, setLogs] = React.useState(false);
  const bad = unreachable(reach);
  const s = t.settings;

  async function runCheck() {
    setChecking(true);
    try {
      setCheck(await api("POST", "api/tunnel/check"));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setChecking(false);
    }
  }

  const pick = (mode: string, ok: string) => () => {
    setForm("");
    run(() => api("POST", "api/tunnel/mode", { mode }), ok);
  };
  const sub = t.fixed
    ? "地址由部署配置固定 (反向代理或外部隧道), hxoad 管不到它的进程。连不上时先做下面的网络体检, 或在下面换成 hxoad 自己管的方式。"
    : t.mode === "off"
      ? "还没开启。开一个隧道, AI 就能从外面连到这台机器, 需要的程序 hxoad 会自己下载。"
      : t.mode === "quick"
        ? "快速隧道免账号, 但 hxoad 每次重启地址都会变, 连接提示要重发。长期用请换固定域名。"
        : `正在用 ${VIA_TEXT[t.mode] ?? t.mode}。选择会保存, hxoad 重启后还是这种方式。`;

  return (
    <section className="grid gap-6">
      <h1 className="text-xl font-semibold">公网访问</h1>

      <div className="bg-card grid gap-4 rounded-xl border p-5">
        <div className="flex items-start gap-3">
          <StatusIcon tone={h.tone} />
          <div className="min-w-0 flex-1">
            <div className="font-medium">{h.title}</div>
            {publicUrl ? (
              <div className="mt-1 flex items-center gap-1">
                <Mono className="truncate">{publicUrl}</Mono>
                <Button
                  size="icon-sm"
                  variant="ghost"
                  title="复制"
                  onClick={async () => {
                    await copyText(publicUrl);
                    toast.success("已复制");
                  }}
                >
                  <Copy />
                </Button>
              </div>
            ) : (
              <div className="text-muted-foreground mt-1 text-sm">还没有公网地址</div>
            )}
          </div>
          <Button variant="outline" onClick={runCheck} disabled={checking}>
            {checking ? <Loader2 className="animate-spin" /> : <Stethoscope />}
            检查连通性
          </Button>
        </div>

        {bad ? (
          <p role="alert" className="bg-destructive/10 text-destructive rounded-md px-3 py-2 text-sm">
            公网现在连不进来{reach.down_since ? ` (从 ${new Date(reach.down_since).toLocaleTimeString()} 起)` : ""}: {bad.detail}。这时复制的连接提示 AI 也用不了, 先做下面的网络体检。
          </p>
        ) : t.hint ? (
          <p className="rounded-md bg-amber-500/10 px-3 py-2 text-sm text-amber-800 dark:text-amber-300">{t.hint}</p>
        ) : t.error && h.tone === "bad" ? (
          <p className="text-destructive text-sm">{t.error}</p>
        ) : (
          <p className="text-muted-foreground text-sm">{sub}</p>
        )}

        {check && (
          <ol className="grid gap-2 border-t pt-4">
            {check.steps.map((st) => (
              <li key={st.name} className="flex items-start gap-2.5 text-sm">
                {st.ok ? <CheckCircle2 className="text-success mt-0.5 size-4 shrink-0" /> : <XCircle className="text-destructive mt-0.5 size-4 shrink-0" />}
                <span className="w-20 shrink-0 font-medium">{st.name}</span>
                <span className={cn("min-w-0 flex-1", !st.ok && "text-destructive")}>{st.detail}</span>
                {st.ok && st.ms ? <span className="text-muted-foreground text-xs tabular-nums">{st.ms} ms</span> : null}
              </li>
            ))}
            {check.healthy && <li className="text-success pl-6 text-sm">一切正常, AI 可以用连接提示连进来。</li>}
          </ol>
        )}

        <dl className="text-muted-foreground grid grid-cols-[auto_1fr] gap-x-6 gap-y-1 border-t pt-4 text-sm">
          <dt>方式</dt>
          <dd className="text-foreground">{VIA_TEXT[t.via] ?? t.mode}</dd>
          {t.network && (
            <>
              <dt>线路</dt>
              <dd className="text-foreground">{t.network}</dd>
            </>
          )}
          {t.fixed_url && !t.fixed && (
            <>
              <dt>备用</dt>
              <dd>关闭 hxoad 管的隧道后回到 {t.fixed_url}</dd>
            </>
          )}
        </dl>
      </div>

      <DoctorCard run={run} />
      <ReachStats />
      <ConnQuality />

      {t.mode !== "external" && (
        <div className="grid gap-3">
          <h2 className="text-sm font-medium">换一种方式</h2>
          <div className="grid gap-3 sm:grid-cols-3">
            <ModeCard active={t.mode === "quick"} icon={<Zap />} title="Cloudflare 快速隧道" desc="免账号, 一键开。地址随重启变化。走 7844 端口。" onClick={pick("quick", "已开启快速隧道")} />
            <ModeCard
              active={t.mode === "token" || form === "token"}
              icon={<Cloud />}
              title="Cloudflare 固定域名"
              desc="用你托管在 Cloudflare 的域名, 地址永久不变。走 7844 端口。"
              onClick={() => setForm(form === "token" ? "" : "token")}
            />
            <ModeCard
              active={t.mode === "tailscale"}
              icon={<Network />}
              title="Tailscale Funnel"
              desc={s.tools.tailscale ? "走 443, TLS 在本机结束, 最安全; 地址固定为 *.ts.net。" : "需先安装 Tailscale 并 tailscale up。走 443, TLS 在本机结束。"}
              onClick={pick("tailscale", "已切换到 Tailscale Funnel")}
            />
            <ModeCard
              active={t.mode === "ngrok" || form === "ngrok"}
              icon={<Waypoints />}
              title="ngrok"
              desc="免费账号送一个固定域名, 走 443, 校园网一般能通。"
              onClick={() => setForm(form === "ngrok" ? "" : "ngrok")}
            />
            <ModeCard
              active={t.mode === "custom" || form === "custom"}
              icon={<Terminal />}
              title="自定义命令"
              desc="frp, ssh -R (localhost.run) 等, hxoad 负责常驻重启。"
              onClick={() => setForm(form === "custom" ? "" : "custom")}
            />
            <ModeCard
              active={t.mode === "off"}
              icon={<Power />}
              title={t.fixed_url ? "只用固定地址" : "关闭"}
              desc={t.fixed_url ? "hxoad 不管隧道, AI 用启动参数给的地址。" : "只在本机或局域网用。"}
              onClick={pick("off", "隧道已关闭")}
            />
          </div>
          {form === "token" && <FixedDomainForm run={run} onDone={() => setForm("")} />}
          {form === "ngrok" && <NgrokForm s={s} run={run} onDone={() => setForm("")} />}
          {form === "custom" && <CustomForm s={s} run={run} onDone={() => setForm("")} />}
          {(t.mode === "quick" || t.mode === "token") && <LineSelect mode={t.mode} value={s.protocol ?? ""} run={run} />}
        </div>
      )}

      {t.logs && t.logs.length > 0 && (
        <div className="grid gap-2">
          <button onClick={() => setLogs(!logs)} className="text-muted-foreground hover:text-foreground flex w-fit cursor-pointer items-center gap-1 text-xs">
            <ChevronDown className={cn("size-3.5 transition-transform", !logs && "-rotate-90")} />
            隧道程序原始日志 (排查用, 平时不用看)
          </button>
          {logs && (
            <pre className="bg-muted max-h-80 overflow-auto rounded-lg p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap break-all">{t.logs.join("\n")}</pre>
          )}
        </div>
      )}
    </section>
  );
}

function StatusIcon({ tone }: { tone: Health["tone"] }) {
  const cls = "mt-0.5 size-5 shrink-0";
  if (tone === "ok") return <CheckCircle2 className={cn(cls, "text-success")} />;
  if (tone === "bad") return <XCircle className={cn(cls, "text-destructive")} />;
  if (tone === "wait") return <Loader2 className={cn(cls, "animate-spin text-amber-600")} />;
  return <Power className={cn(cls, "text-muted-foreground")} />;
}

function ModeCard({ active, icon, title, desc, onClick }: { active: boolean; icon: React.ReactNode; title: string; desc: string; onClick: () => void }) {
  return (
    <button
      onClick={onClick}
      className={cn(
        "bg-card grid cursor-pointer gap-1 rounded-xl border p-4 text-left transition-colors [&_svg]:size-4",
        active ? "border-foreground ring-1 ring-foreground" : "hover:bg-accent",
      )}
    >
      <span className="flex items-center gap-2 text-sm font-medium">
        {icon}
        {title}
      </span>
      <span className="text-muted-foreground text-xs leading-relaxed">{desc}</span>
    </button>
  );
}
