// Auto cleanup of the observe page: how long an ended session stays listed, and how many days of logs hxoad keeps.
import * as React from "react";
import { Settings2 } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { ObsMonitor } from "./model";
import { saveObsLimits } from "./prune";

export default function ObsSettings({ mon, onSaved }: { mon?: ObsMonitor; onSaved: () => void }) {
  const [open, setOpen] = React.useState(false);
  const [hide, setHide] = React.useState("24");
  const [days, setDays] = React.useState("0");
  React.useEffect(() => {
    if (open && mon) {
      setHide(String(+(mon.hide_min / 60).toFixed(2)));
      setDays(String(mon.retain_days));
    }
  }, [open, mon]);
  const save = async () => {
    try {
      const r = await saveObsLimits(Math.round(Number(hide) * 60), Math.round(Number(days)));
      onSaved();
      setOpen(false);
      toast.success(r.pruned ? `清理设置已保存, 删除了 ${r.pruned} 天的旧日志` : "清理设置已保存");
    } catch (e) {
      toast.error((e as Error).message);
    }
  };
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button variant="ghost" size="sm" className="h-7 gap-1 px-2 text-xs text-muted-foreground">
          <Settings2 className="size-3.5" />
          清理设置
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle>清理设置</DialogTitle>
          <DialogDescription>结束的会话过了收起时间自动进 已移除, 随时可以恢复; 日志超过保留天数会从磁盘删掉, 删掉的找不回来</DialogDescription>
        </DialogHeader>
        <div className="grid gap-3">
          <div className="grid gap-1.5">
            <Label htmlFor="obs-hide">会话结束多久后自动清理 (小时)</Label>
            <Input id="obs-hide" type="number" min={0.1} step={1} value={hide} onChange={(e) => setHide(e.target.value)} />
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="obs-days">日志保留天数 (0 = 一直保留, 至少 3 天)</Label>
            <Input id="obs-days" type="number" min={0} step={1} value={days} onChange={(e) => setDays(e.target.value)} />
          </div>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => setOpen(false)}>
            取消
          </Button>
          <Button onClick={() => void save()}>保存</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
