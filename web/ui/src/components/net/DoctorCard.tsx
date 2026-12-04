import * as React from "react";
import { CheckCircle2, CircleSlash, Info, Loader2, ScanSearch, Wand2, XCircle } from "lucide-react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";

export interface DoctorProbe {
  key: string;
  name: string;
  ok: boolean;
  skip?: boolean;
  detail: string;
  ms?: number;
}

export interface Doctor {
  at: string;
  os: string;
  probes: DoctorProbe[];
  verdict: string;
  advice?: string[];
  fix?: { mode: string; protocol: string; label: string };
}

// DoctorCard measures how this machine reaches each tunnel service and says what to change.
export default function DoctorCard({ run }: { run: Run }) {
  const [d, setD] = React.useState<Doctor | null>(null);
  const [busy, setBusy] = React.useState(false);

  React.useEffect(() => {
    api<{ doctor: Doctor | null }>("GET", "api/tunnel/doctor").then((r) => setD(r.doctor), () => {});
  }, []);

  async function check() {
    setBusy(true);
    try {
      setD((await api<{ doctor: Doctor }>("POST", "api/tunnel/doctor")).doctor);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="bg-card grid gap-4 rounded-xl border p-5">
      <div className="flex items-start gap-3">
        <ScanSearch className="text-muted-foreground mt-0.5 size-5 shrink-0" />
        <div className="min-w-0 flex-1">
          <div className="font-medium">网络体检</div>
          <p className="text-muted-foreground mt-1 text-sm">
            实测这台机器到各家穿透服务的线路, 分清是网络挡端口, 代理劫持, 还是没网, 并给出改法。换网络 (如切到校园网) 后点一次。
          </p>
        </div>
        <Button variant="outline" onClick={check} disabled={busy}>
          {busy ? <Loader2 className="animate-spin" /> : <ScanSearch />}
          {d ? "重新体检" : "开始体检"}
        </Button>
      </div>
      {d && (
        <>
          <div className="rounded-lg bg-amber-500/10 px-3 py-2 text-sm">
            <div className="font-medium">{d.verdict}</div>
            {d.advice?.map((a) => (
              <p key={a} className="text-muted-foreground mt-1">
                {a}
              </p>
            ))}
            {d.fix && (
              <Button
                size="sm"
                className="mt-2"
                onClick={() => run(() => api("POST", "api/tunnel/provider", { mode: d.fix!.mode, protocol: d.fix!.protocol }), "已应用: " + d.fix!.label)}
              >
                <Wand2 />
                一键应用: {d.fix.label}
              </Button>
            )}
          </div>
          <ol className="grid gap-1.5 text-sm">
            {d.probes.map((p) => (
              <li key={p.key} className="flex items-start gap-2.5">
                {p.skip ? (
                  <CircleSlash className="text-muted-foreground mt-0.5 size-4 shrink-0" />
                ) : p.key === "fakeip" && !p.ok ? (
                  <Info className="mt-0.5 size-4 shrink-0 text-amber-600" />
                ) : p.ok ? (
                  <CheckCircle2 className="text-success mt-0.5 size-4 shrink-0" />
                ) : (
                  <XCircle className="text-destructive mt-0.5 size-4 shrink-0" />
                )}
                <span className="w-64 shrink-0">{p.name}</span>
                <span className={cn("text-muted-foreground min-w-0 flex-1 break-all", !p.ok && !p.skip && (p.key === "fakeip" ? "text-amber-700 dark:text-amber-300" : "text-destructive"))}>{p.detail}</span>
                {p.ms ? <span className="text-muted-foreground text-xs tabular-nums">{p.ms} ms</span> : null}
              </li>
            ))}
          </ol>
          <p className="text-muted-foreground text-xs">
            {new Date(d.at).toLocaleString()} · {d.os} · 隧道连续三次不通时 hxoad 会自动体检, 只自动切换 Cloudflare 线路 (地址不变), 换提供商需要你点。
          </p>
        </>
      )}
    </div>
  );
}
