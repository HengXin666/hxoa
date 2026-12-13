// The issues and pull requests a lane works on, each opening on GitHub.
import { CircleCheck, CircleDot, GitMerge, GitPullRequest, GitPullRequestClosed } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { cn } from "@/lib/utils";
import type { ActLink } from "@/lib/api";

const STATE = {
  open: { label: "进行中", cls: "text-success" },
  merged: { label: "已合并", cls: "text-violet-600 dark:text-violet-400" },
  closed: { label: "已关闭", cls: "text-muted-foreground" },
} as const;

function Icon({ l }: { l: ActLink }) {
  const pr = l.kind === "pr";
  if (l.state === "merged") return <GitMerge />;
  if (l.state === "closed") return pr ? <GitPullRequestClosed /> : <CircleCheck />;
  return pr ? <GitPullRequest /> : <CircleDot />;
}

/** "o/r#12" when the repository differs from the lane's main one, else "#12". */
function num(l: ActLink, repo?: string) {
  return (l.repo === repo ? "" : l.repo.split("/")[1]) + "#" + l.num;
}

const RANK: Record<string, number> = { open: 0, "": 1, merged: 2, closed: 3 };

/** Open work first, then what GitHub has not answered yet, then finished; newest mention first within each. */
export function byState(links: ActLink[]) {
  return [...links].sort((a, b) => RANK[a.state ?? ""] - RANK[b.state ?? ""]);
}

export function mainRepo(links: ActLink[]) {
  const n: Record<string, number> = {};
  for (const l of links) n[l.repo] = (n[l.repo] ?? 0) + 1;
  return Object.keys(n).sort((a, b) => n[b] - n[a])[0];
}

export function LinkChip({ l, repo, compact }: { l: ActLink; repo?: string; compact?: boolean }) {
  const st = l.state ? STATE[l.state as keyof typeof STATE] : undefined;
  const kind = l.kind === "pr" ? "PR" : l.kind === "issue" ? "issue" : "issue / PR";
  return (
    <a
      href={l.url}
      target="_blank"
      rel="noreferrer"
      className="group/link inline-flex max-w-full min-w-0 overflow-hidden"
      title={`${l.repo}#${l.num} ${kind}${st ? " · " + st.label : ""}${l.title ? "\n" + l.title : ""}`}
    >
      <Badge variant="outline" className={cn("max-w-full min-w-0 gap-1 overflow-hidden font-normal group-hover/link:bg-accent", compact && "px-1.5")}>
        <span className={cn("shrink-0 [&>svg]:size-3.5", st?.cls ?? "text-muted-foreground")}>
          <Icon l={l} />
        </span>
        <span className="shrink-0 font-mono tabular-nums">{num(l, repo)}</span>
        {!compact && l.title && <span className="min-w-0 truncate">{l.title}</span>}
      </Badge>
    </a>
  );
}

export default function LinkChips({ links, empty = true }: { links: ActLink[]; empty?: boolean }) {
  if (!links.length)
    return empty ? (
      <p className="flex items-center gap-2 text-xs text-muted-foreground">
        <GitPullRequest className="size-3.5" />
        没有关联的 issue / PR
      </p>
    ) : null;
  const repo = mainRepo(links);
  return (
    <div className="flex min-w-0 flex-wrap gap-1.5">
      {byState(links).map((l) => (
        <LinkChip key={`${l.repo}#${l.num}`} l={l} repo={repo} />
      ))}
    </div>
  );
}
