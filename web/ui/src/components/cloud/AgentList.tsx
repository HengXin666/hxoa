// A group's or account's agents: chips, and a row with 「重接」 for each one hxoad can reconnect.
import * as React from "react";
import { Bot, RotateCw } from "lucide-react";
import { Badge } from "@hx/ui/ui/badge";
import { Button } from "@hx/ui/ui/button";
import { api, type CloudGroupAgent, type CloudReconnect } from "@/lib/api";

export function AgentChip({ name, platform }: { name: string; platform: string }) {
  return (
    <Badge variant="outline" className="max-w-full min-w-0" title={platform ? `${name} · ${platform}` : name}>
      <Bot />
      <span className="truncate">{name}</span>
    </Badge>
  );
}

/** The line shown after a successful reconnect */
export function reconnectNote(r: CloudReconnect) {
  const head = `已重发连接提示 (${r.reissued ? "新颁令牌" : "原令牌"})`;
  return r.resume_of ? `${head}, 连上后接着做 ${r.resume_of}` : head;
}

const live = (x: CloudGroupAgent) => !!x.reconnectable || (x.auto_reconnects ?? 0) > 0;

export function AgentList({
  gateway,
  agents,
  label,
  onSession,
}: {
  gateway: string;
  agents: CloudGroupAgent[];
  label?: string;
  onSession?: (agent: string, session: string) => void;
}) {
  const rows = agents.filter(live);
  const chips = agents.filter((x) => !live(x));
  return (
    <>
      {rows.length > 0 && (
        <ul className="grid gap-1.5">
          {rows.map((x) => (
            <AgentRow key={x.id} gateway={gateway} a={x} onSession={onSession} />
          ))}
        </ul>
      )}
      {chips.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 text-xs">
          {label && <span className="text-muted-foreground">{label}</span>}
          {chips.map((x) => (
            <AgentChip key={x.id} name={x.name} platform={x.platform} />
          ))}
        </div>
      )}
    </>
  );
}

type Note = { ok: boolean; text: string };

function AgentRow({ gateway, a, onSession }: { gateway: string; a: CloudGroupAgent; onSession?: (agent: string, session: string) => void }) {
  const [busy, setBusy] = React.useState(false);
  const [note, setNote] = React.useState<Note | null>(null);
  const n = a.auto_reconnects ?? 0;

  async function reconnect() {
    setBusy(true);
    setNote(null);
    try {
      const r = await api<CloudReconnect>("POST", "api/cloud-agent/reconnect", { gateway, account: a.account, session: a.reconnect_session ?? "" });
      setNote({ ok: true, text: reconnectNote(r) });
      if (r.session && r.session !== a.reconnect_session) onSession?.(a.id, r.session);
    } catch (e) {
      setNote({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(false);
    }
  }

  return (
    <li className="grid gap-1 text-xs">
      <div className="flex min-h-6 items-center gap-2">
        <AgentChip name={a.name} platform={a.platform} />
        {n > 0 && <span className="text-muted-foreground shrink-0 tabular-nums">已自动重接 {n} 次</span>}
        {a.reconnectable && (
          <Button
            size="xs"
            variant="outline"
            className="ml-auto shrink-0"
            disabled={busy}
            aria-busy={busy}
            title="重发连接提示, 连上后接着做未完成的任务"
            aria-label={`重接 ${a.name}`}
            onClick={reconnect}
          >
            {/* the label stays put so the row never reflows; the spinning icon is the in-flight state */}
            <RotateCw className={busy ? "motion-safe:animate-spin" : undefined} />
            重接
          </Button>
        )}
      </div>
      {note && (
        <p
          role={note.ok ? "status" : "alert"}
          className={"motion-safe:animate-in motion-safe:fade-in-0 min-w-0 [overflow-wrap:anywhere] " + (note.ok ? "text-success" : "text-destructive")}
        >
          {note.text}
        </p>
      )}
    </li>
  );
}
