// The auto thresholds of the overview: how long finished work stays in 已完成, and how long silence takes to archive a session.
import * as React from "react";
import { Settings2 } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { ActMonitor } from "@/lib/api";
import { saveLimits } from "./monitor";

export default function MonitorSettings({ mon, onSaved }: { mon?: ActMonitor; onSaved: () => void }) {
  const [open, setOpen] = React.useState(false);
  const [done, setDone] = React.useState("30");
  const [idle, setIdle] = React.useState("6");
  React.useEffect(() => {
    if (open && mon) {
      setDone(String(mon.done_hide_min));
      setIdle(String(+(mon.idle_archive_min / 60).toFixed(2)));
    }
  }, [open, mon]);
  const save = async () => {
    try {
      await saveLimits(Math.round(Number(done)), Math.round(Number(idle) * 60));
      onSaved();
      setOpen(false);
      toast.success("监控设置已保存");
    } catch (e) {
      toast.error((e as Error).message);
    }
  };
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button variant="ghost" size="sm" className="h-7 gap-1 px-2 text-xs text-muted-foreground">
          <Settings2 className="size-3.5" />
          监控设置
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle>监控设置</DialogTitle>
          <DialogDescription>做完的会话先进每个工作区底部的 已完成, 再自动收进 已移除; 都可以在 已移除 里恢复</DialogDescription>
        </DialogHeader>
        <div className="grid gap-3">
          <div className="grid gap-1.5">
            <Label htmlFor="mon-done">已完成的会话没有新动作多久后收起 (分钟)</Label>
            <Input id="mon-done" type="number" min={1} value={done} onChange={(e) => setDone(e.target.value)} />
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="mon-idle">无信号多久后自动归档 (小时)</Label>
            <Input id="mon-idle" type="number" min={0.1} step={0.5} value={idle} onChange={(e) => setIdle(e.target.value)} />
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
