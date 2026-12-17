// A workspace's repository, read by hxoad from `git remote -v`: GitHub opens owner/name, other hosts show host/path, more remotes are behind +N.
import { BookMarked, GitBranch } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@hx/ui/ui/hover-card";
import { cn } from "@/lib/utils";
import type { Remote } from "@/lib/api";

/** owner/name on GitHub, host/path elsewhere, the path alone for a local remote. */
export const remoteText = (r: Remote) => r.repo || (r.host ? `${r.host}/${r.path ?? ""}` : r.path || r.url);

function Chip({ r, compact }: { r: Remote; compact?: boolean }) {
  const body = (
    <Badge variant="outline" className={cn("max-w-full min-w-0 gap-1 overflow-hidden font-normal", r.web && "group-hover/repo:bg-accent", compact && "px-1.5")}>
      {r.web ? <BookMarked className="size-3.5 shrink-0 text-muted-foreground" /> : <GitBranch className="size-3.5 shrink-0 text-muted-foreground" />}
      <span className="min-w-0 truncate font-mono text-[11px]">{remoteText(r)}</span>
    </Badge>
  );
  const title = `${r.name}: ${r.url}`;
  if (!r.web) return <span title={title} className="inline-flex max-w-full min-w-0">{body}</span>;
  return (
    <a href={r.web} target="_blank" rel="noreferrer" title={`${title}\n在 GitHub 打开`} className="group/repo inline-flex max-w-full min-w-0" onClick={(e) => e.stopPropagation()}>
      {body}
    </a>
  );
}

/** origin (hxoad lists it first) as a chip; the rest under a +N hover card. */
export default function RepoChip({ remotes, compact, className }: { remotes?: Remote[]; compact?: boolean; className?: string }) {
  if (!remotes?.length) return null;
  const [first, ...rest] = remotes;
  return (
    <span className={cn("inline-flex max-w-full min-w-0 items-center gap-1", className)}>
      <Chip r={first} compact={compact} />
      {rest.length > 0 && (
        <HoverCard openDelay={150}>
          <HoverCardTrigger asChild>
            <button type="button" className="shrink-0 rounded-md" aria-label={`还有 ${rest.length} 个远端`}>
              <Badge variant="secondary" className="px-1.5 font-normal tabular-nums">
                +{rest.length}
              </Badge>
            </button>
          </HoverCardTrigger>
          <HoverCardContent align="start" className="grid w-auto max-w-md gap-1.5 p-2">
            {remotes.map((r) => (
              <div key={r.name} className="flex min-w-0 items-center gap-2 text-xs">
                <span className="w-16 shrink-0 truncate text-muted-foreground">{r.name}</span>
                <Chip r={r} />
              </div>
            ))}
          </HoverCardContent>
        </HoverCard>
      )}
    </span>
  );
}
