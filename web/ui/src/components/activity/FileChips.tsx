// Changed files as chips (basename up front, directory dimmed), folded after the first few.
import * as React from "react";
import { FileDiff } from "lucide-react";
import { Button } from "@hx/ui/ui/button";

const FOLD = 6;

export default function FileChips({ files }: { files: string[] }) {
  const [open, setOpen] = React.useState(false);
  if (!files.length) return null;
  const shown = open ? files : files.slice(0, FOLD);
  const rest = files.length - shown.length;
  return (
    <div className="space-y-1.5">
      <div className="flex items-center gap-2 text-xs text-muted-foreground">
        <FileDiff className="size-3.5" />
        改过的文件
        <span className="font-mono tabular-nums">{files.length}</span>
      </div>
      <div className="flex flex-wrap gap-1">
        {shown.map((f) => {
          const k = f.lastIndexOf("/");
          return (
            <span key={f} title={f} className="inline-flex max-w-full items-baseline truncate rounded-md bg-muted px-1.5 py-0.5 font-mono text-[11px]">
              {k > 0 && <span className="truncate text-muted-foreground">{f.slice(0, k + 1)}</span>}
              <span className="shrink-0 text-foreground">{f.slice(k + 1)}</span>
            </span>
          );
        })}
        {(rest > 0 || open) && files.length > FOLD && (
          <Button variant="outline" size="xs" onClick={() => setOpen((o) => !o)} className="h-5 px-1.5 text-[11px] text-muted-foreground">
            {open ? "收起" : `+${rest}`}
          </Button>
        )}
      </div>
    </div>
  );
}
