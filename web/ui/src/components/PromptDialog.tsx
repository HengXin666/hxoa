import * as React from "react";
import { AlertTriangle, CheckCircle2, Copy, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { api, type CheckStep, type ReachBrief } from "@/lib/api";
import { unreachable } from "@/lib/reach";
import { copyText } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";

type Verdict = { state: "checking" } | { state: "ok"; ms?: number } | { state: "bad"; detail: string };

// Each open re-checks the public URL end to end, so a prompt that cannot connect is never copied unnoticed.
function useVerdict(open: boolean, known?: ReachBrief | null): Verdict {
  const [v, setV] = React.useState<Verdict>({ state: "checking" });
  React.useEffect(() => {
    if (!open) return;
    const bad = unreachable(known);
    setV(bad ? { state: "bad", detail: bad.detail ?? "公网地址上次检查不通" } : { state: "checking" });
    let live = true;
    api<{ healthy: boolean; steps: CheckStep[] }>("POST", "api/tunnel/check")
      .then((r) => {
        if (!live) return;
        const fail = r.steps.find((s) => !s.ok);
        const pub = r.steps.find((s) => s.name === "公网访问");
        setV(fail ? { state: "bad", detail: fail.detail } : { state: "ok", ms: pub?.ms });
      })
      .catch((e) => live && setV({ state: "bad", detail: (e as Error).message }));
    return () => {
      live = false;
    };
    // known only seeds the first paint of each open
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);
  return v;
}

export default function PromptDialog({
  value,
  reach,
  onClose,
  onFix,
}: {
  value: { label: string; text: string } | null;
  reach?: ReachBrief | null;
  onClose: () => void;
  onFix: () => void;
}) {
  const v = useVerdict(!!value, reach);
  const bad = v.state === "bad";
  return (
    <Dialog open={!!value} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>发给 {value?.label} 的连接提示</DialogTitle>
          <DialogDescription>原样粘贴给 AI。里面带着这个连接专属的令牌, 不要发到公开的地方。</DialogDescription>
        </DialogHeader>
        {bad ? (
          <div role="alert" className="border-destructive/50 bg-destructive/10 grid gap-2 rounded-lg border p-4 text-sm">
            <div className="text-destructive flex items-center gap-2 font-semibold">
              <AlertTriangle className="size-4 shrink-0" />
              公网现在连不上, 粘贴给 AI 也连不进来
            </div>
            <p>{v.detail}</p>
            <p className="text-muted-foreground">先把公网访问修好, 或换一种穿透方式, 再复制。</p>
            <Button size="sm" variant="outline" className="w-fit" onClick={onFix}>
              去公网访问页排查
            </Button>
          </div>
        ) : v.state === "checking" ? (
          <p className="text-muted-foreground flex items-center gap-2 text-sm">
            <Loader2 className="size-4 animate-spin" />
            正在从公网验证这个地址能连进来...
          </p>
        ) : (
          <p className="text-success flex items-center gap-2 text-sm">
            <CheckCircle2 className="size-4" />
            公网已验证可达{v.ms ? ` (${v.ms} ms)` : ""}, AI 能用它连进来。
          </p>
        )}
        <pre className="bg-muted max-h-[50vh] overflow-auto rounded-lg p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap break-all">
          {value?.text}
        </pre>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            关闭
          </Button>
          <Button
            variant={bad ? "destructive" : "default"}
            onClick={async () => {
              await copyText(value?.text ?? "");
              if (bad) toast.warning("已复制, 但公网现在不通, AI 暂时连不进来");
              else toast.success("已复制");
              onClose();
            }}
          >
            <Copy />
            {bad ? "仍然复制" : "复制"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
