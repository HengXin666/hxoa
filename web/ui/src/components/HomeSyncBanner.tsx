// Red banner while hxoad cannot keep a home library checkout on origin/main.
import { Alert, AlertDescription, AlertTitle } from "@hx/ui/ui/alert";
import { GitPullRequestClosed } from "lucide-react";
import type { HomeSync } from "@/lib/api";

export function HomeSyncBanner({ list }: { list?: HomeSync[] }) {
  const bad = (list ?? []).filter((s) => s.error);
  if (bad.length === 0) return null;
  return (
    <div className="shrink-0 px-4 pt-2">
      {bad.map((s) => (
        <Alert key={s.repo} variant="destructive">
          <GitPullRequestClosed />
          <AlertTitle>
            {s.name} 主线同步失败 · 分支 {s.branch || "?"} · 领先 {s.ahead} 落后 {s.behind} · {new Date(s.at).toLocaleTimeString()}
          </AlertTitle>
          <AlertDescription>{s.error}</AlertDescription>
        </Alert>
      ))}
    </div>
  );
}
