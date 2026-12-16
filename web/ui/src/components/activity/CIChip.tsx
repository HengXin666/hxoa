// A lane PR's GitHub checks: pass, fail and running counts, opening the first failing run.
import { CircleCheck, CircleDashed, CircleX, Loader2 } from "lucide-react";
import type { ActCI } from "@/lib/api";
import { cn } from "@/lib/utils";

const LOOK = {
  pass: { icon: CircleCheck, cls: "text-emerald-600 dark:text-emerald-400", label: "检查通过" },
  fail: { icon: CircleX, cls: "text-destructive", label: "检查失败" },
  pending: { icon: Loader2, cls: "text-blue-600 dark:text-blue-400", label: "检查在跑" },
  none: { icon: CircleDashed, cls: "text-muted-foreground", label: "没有检查" },
} as const;

export default function CIChip({ ci }: { ci?: ActCI }) {
  if (!ci) return <span className="text-[11px] text-muted-foreground">-</span>;
  const L = LOOK[ci.state];
  const Icon = L.icon;
  const counts = [
    ci.pass > 0 && (
      <span key="p" className="text-emerald-600 dark:text-emerald-400">
        ✓{ci.pass}
      </span>
    ),
    ci.fail > 0 && (
      <span key="f" className="text-destructive">
        ✗{ci.fail}
      </span>
    ),
    ci.pending > 0 && (
      <span key="r" className="text-blue-600 dark:text-blue-400">
        …{ci.pending}
      </span>
    ),
  ].filter(Boolean);
  const title = ci.inferred
    ? `${L.label} (推断: 读不到 gh, 按阶段推断) · PR #${ci.num}`
    : `${L.label} · PR #${ci.num}: ${ci.pass} 通过, ${ci.fail} 失败, ${ci.pending} 在跑${ci.skip ? `, ${ci.skip} 跳过` : ""}${ci.state === "fail" ? " · 打开失败的运行" : ""}`;
  return (
    <a
      href={ci.url}
      target="_blank"
      rel="noreferrer"
      title={title}
      className={cn(
        "relative z-10 inline-flex min-w-0 items-center gap-1 rounded px-1 py-px font-mono text-[11px] tabular-nums hover:bg-muted",
        ci.inferred && "opacity-75",
      )}
    >
      <Icon className={cn("size-3.5 shrink-0", L.cls, ci.state === "pending" && "motion-safe:animate-spin")} />
      {ci.inferred ? (
        <span className="font-sans text-muted-foreground">推断</span>
      ) : counts.length ? (
        counts
      ) : (
        <span className="font-sans text-muted-foreground">无</span>
      )}
    </a>
  );
}
