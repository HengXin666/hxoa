// pstack level picker and badge, shared by workspace settings and connection rows.
import { Badge } from "@/components/ui/badge";
import { Select } from "@/components/ui/select";
import type { PstackLevel } from "@/lib/api";

export const PSTACK_LABEL: Record<PstackLevel, string> = { off: "关", hint: "提示", enforce: "强制" };

// value "" means inherit (a connection) or automatic (a workspace); resolved is what that gives now.
export function PstackSelect({
  value,
  resolved,
  inherit,
  onChange,
  className,
}: {
  value: string;
  resolved: PstackLevel;
  inherit: string;
  onChange: (v: string) => void;
  className?: string;
}) {
  return (
    <Select
      aria-label="pstack 流程级别"
      className={className}
      value={value}
      onValueChange={(v) => v !== value && onChange(v)}
      options={[
        { value: "", label: `${inherit} (${PSTACK_LABEL[resolved]})` },
        ...(Object.keys(PSTACK_LABEL) as PstackLevel[]).map((l) => ({ value: l, label: PSTACK_LABEL[l] })),
      ]}
    />
  );
}

export function PstackBadge({ level }: { level: PstackLevel }) {
  return (
    <Badge variant="outline" className="text-muted-foreground font-normal" title="这个连接现在的 pstack 流程级别">
      pstack {PSTACK_LABEL[level]}
    </Badge>
  );
}
