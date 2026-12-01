import { ArrowUpCircle, Loader2 } from "lucide-react";
import type { UpdateInfo } from "@/lib/api";
import { Button } from "@/components/ui/button";

// The version in the header, always shown: one click opens 版本与更新.
// It turns into "可更新到 vX" when a newer release or upstream commits exist.
export default function UpdateButton({ server, info, onOpen }: { server: string; info: UpdateInfo | null; onOpen: () => void }) {
  const busy = info?.job?.state === "running" || info?.job?.state === "restarting";
  const behind = info?.source?.behind ?? 0;
  const label = info?.available ? (info.mode === "source" ? `可更新 (${behind} 个提交)` : `可升级到 ${info.latest}`) : server;
  return (
    <Button size="sm" variant={info?.available ? "outline" : "ghost"} onClick={onOpen} title="版本与更新">
      {busy ? <Loader2 className="animate-spin" /> : info?.available ? <ArrowUpCircle className="text-success" /> : null}
      <span className={info?.available ? "" : "text-muted-foreground text-xs"}>{label}</span>
    </Button>
  );
}
