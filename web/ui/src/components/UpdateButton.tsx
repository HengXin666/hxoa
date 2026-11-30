import * as React from "react";
import { toast } from "sonner";
import { ArrowUpCircle, Loader2 } from "lucide-react";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { useConfirm } from "@/components/confirm";

interface UpdateInfo {
  current: string;
  latest?: string;
  available: boolean;
  notes?: string;
  error?: string;
}

const CHECK_EVERY = 6 * 60 * 60 * 1000;

// Shows "升级到 vX" when GitHub has a newer hxoad; one click downloads it,
// the server restarts into it, and the panel reloads once the new version answers.
export default function UpdateButton({ server }: { server: string }) {
  const confirm = useConfirm();
  const [info, setInfo] = React.useState<UpdateInfo | null>(null);
  const [busy, setBusy] = React.useState(false);
  const target = React.useRef("");

  React.useEffect(() => {
    const check = () =>
      api<{ update: UpdateInfo }>("GET", "api/update")
        .then((r) => setInfo(r.update))
        .catch(() => setInfo(null));
    check();
    const t = setInterval(check, CHECK_EVERY);
    return () => clearInterval(t);
  }, []);

  React.useEffect(() => {
    if (busy && target.current && server.endsWith(target.current)) location.reload();
  }, [busy, server]);

  if (!info?.available && !busy) return null;

  async function start() {
    const ok = await confirm({
      title: `升级到 ${info?.latest}?`,
      description: "会从 GitHub 下载新版并自动重启服务, 期间正在运行的命令会中断, 连接会断开几秒。",
      confirm: "升级",
    });
    if (!ok) return;
    setBusy(true);
    try {
      const r = await api<{ version: string }>("POST", "api/update");
      target.current = r.version.replace(/^hxoad\//, "");
      toast.success(`已下载 ${r.version}, 正在重启`);
    } catch (e) {
      setBusy(false);
      toast.error((e as Error).message);
    }
  }

  return (
    <Button size="sm" variant="outline" disabled={busy} onClick={start} title={info?.notes}>
      {busy ? <Loader2 className="animate-spin" /> : <ArrowUpCircle />}
      {busy ? "升级中" : `升级到 ${info?.latest}`}
    </Button>
  );
}
