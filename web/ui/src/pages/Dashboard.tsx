import * as React from "react";
import { toast } from "sonner";
import { Activity, Eye, BookOpen, Radar, CircleUser, FolderGit2, Globe, KeyRound, LogOut, Plus, ScrollText, ShieldCheck, Smartphone } from "lucide-react";
import { Button as HxButton } from "@hx/ui/ui/button";
import { api, ApiError, type AuthInfo, type Op, type State } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import NetworkView, { tunnelHealth } from "@/components/NetworkView";
import AddWorkspaceDialog from "@/components/AddWorkspace";
import WorkspaceView from "@/components/WorkspaceView";
import WorkspaceTree from "@/components/WorkspaceTree";
import OpsTable from "@/components/OpsCard";
import AccountDialog from "@/components/AccountDialog";
import PromptDialog from "@/components/PromptDialog";
import RemoteAdminView from "@/components/RemoteAdminView";
import UpdateButton from "@/components/UpdateButton";
import UpdateView, { useUpdateInfo } from "@/components/UpdateView";
import ObserveView, { TABS, type Tab } from "@/components/observe/ObserveView";
import SessionView from "@/components/observe/SessionView";
import PromptsView, { PROMPT_PREVIEWS, PROMPT_SECTIONS } from "@/components/prompts/PromptsView";
import { RANGES, type Range } from "@/components/observe/model";
import ActivityView, { type ActivityRoute } from "@/components/activity/ActivityView";
import { AlertToggle, ReachBanner, useAlertPref, useReachAlert } from "@/components/ReachAlert";

export type Run = (fn: () => Promise<unknown>, ok?: string) => Promise<void>;

type View =
  | { kind: "ws"; id: string }
  | { kind: "net" }
  | { kind: "ops" }
  | { kind: "remote" }
  | { kind: "update" }
  | ({ kind: "activity" } & ActivityRoute)
  | { kind: "prompts"; section: string; preview: string }
  | { kind: "observe"; session?: string; ep?: number; tab: Tab; range: Range; agent: string };

function viewHash(v: View): string {
  if (v.kind === "ws") return "ws/" + v.id;
  if (v.kind === "prompts") {
    const q = new URLSearchParams();
    if (v.section !== PROMPT_SECTIONS[0]) q.set("s", v.section);
    if (v.preview !== PROMPT_PREVIEWS[0]) q.set("p", v.preview);
    return "prompts" + (q.toString() ? "?" + q.toString() : "");
  }
  if (v.kind === "activity") {
    const q = new URLSearchParams();
    if (v.open.length) q.set("open", v.open.join(","));
    if (v.timeline) q.set("timeline", "1");
    const qs = q.toString();
    return "activity" + (v.agent ? "/" + encodeURIComponent(v.agent) : "") + (qs ? "?" + qs : "");
  }
  if (v.kind !== "observe") return v.kind;
  const q = new URLSearchParams();
  if (v.range !== "7d") q.set("since", v.range);
  if (v.agent) q.set("agent", v.agent);
  if (v.tab !== "tasks" && !v.session) q.set("tab", v.tab);
  if (v.session && v.ep !== undefined) q.set("ep", String(v.ep + 1));
  const qs = q.toString();
  return "observe" + (v.session ? "/" + v.session : "") + (qs ? "?" + qs : "");
}

function readHash(): View | null {
  const h = decodeURIComponent(location.hash.slice(1));
  if (h === "observe" || h.startsWith("observe/") || h.startsWith("observe?")) {
    const [path, qs] = h.split("?");
    const q = new URLSearchParams(qs ?? "");
    const since = q.get("since") as Range | null;
    const tab = q.get("tab") as Tab | null;
    const ep = Number(q.get("ep"));
    return {
      kind: "observe",
      session: path.split("/")[1] || undefined,
      ep: ep > 0 ? ep - 1 : undefined,
      tab: tab && tab in TABS ? tab : "tasks",
      range: since && since in RANGES ? since : "7d",
      agent: q.get("agent") ?? "",
    };
  }
  // the pstack page is now a tab of observe
  if (h === "flow" || h.startsWith("flow?")) {
    const q = new URLSearchParams(h.split("?")[1] ?? "");
    const since = q.get("since") as Range | null;
    return { kind: "observe", tab: "flow", range: since && since in RANGES ? since : "7d", agent: q.get("agent") ?? "" };
  }
  if (h === "prompts" || h.startsWith("prompts?")) {
    const q = new URLSearchParams(h.split("?")[1] ?? "");
    const s = q.get("s") ?? "";
    const p = q.get("p") ?? "";
    return { kind: "prompts", section: PROMPT_SECTIONS.includes(s) ? s : PROMPT_SECTIONS[0], preview: PROMPT_PREVIEWS.includes(p) ? p : PROMPT_PREVIEWS[0] };
  }
  if (h === "activity" || h.startsWith("activity/") || h.startsWith("activity?")) {
    const [path, qs] = h.split("?");
    const q = new URLSearchParams(qs ?? "");
    return {
      kind: "activity",
      agent: path.slice("activity/".length) || undefined,
      open: (q.get("open") ?? "").split(",").filter(Boolean),
      timeline: q.get("timeline") === "1",
    };
  }
  if (h === "net") return { kind: "net" };
  if (h === "ops") return { kind: "ops" };
  if (h === "remote") return { kind: "remote" };
  if (h === "update") return { kind: "update" };
  if (h.startsWith("ws/")) return { kind: "ws", id: h.slice(3) };
  return null;
}

export default function Dashboard({ auth, onAuthChange }: { auth: AuthInfo; onAuthChange: () => void }) {
  const [state, setState] = React.useState<State | null>(null);
  const [ops, setOps] = React.useState<Op[]>([]);
  const [prompt, setPrompt] = React.useState<{ label: string; text: string } | null>(null);
  const [account, setAccount] = React.useState(false);
  // which add dialog is open: a project workspace or a home library
  const [adding, setAdding] = React.useState<false | "ws" | "home">(false);
  const upd = useUpdateInfo();
  const [down, setDown] = React.useState("");
  const [view, setViewRaw] = React.useState<View | null>(readHash);
  const pause = React.useRef(false);

  const setView = (v: View) => {
    setViewRaw(v);
    const next = "#" + viewHash(v);
    // Opening and leaving a session or an agent is a step the back button should undo.
    const step = (v.kind === "observe" || v.kind === "activity") && location.hash.startsWith("#" + v.kind);
    if (step && next.split("?")[0] !== location.hash.split("?")[0]) history.pushState(null, "", next);
    else history.replaceState(null, "", next);
  };

  React.useEffect(() => {
    const onPop = () => setViewRaw(readHash());
    window.addEventListener("popstate", onPop);
    window.addEventListener("hashchange", onPop);
    return () => {
      window.removeEventListener("popstate", onPop);
      window.removeEventListener("hashchange", onPop);
    };
  }, []);

  const load = React.useCallback(async () => {
    if (pause.current) return;
    try {
      const [s, o] = await Promise.all([api<State>("GET", "api/state"), api<{ ops: Op[] }>("GET", "api/ops")]);
      setState(s);
      setOps(o.ops);
      setDown("");
    } catch (e) {
      if (e instanceof ApiError && e.code === "login") onAuthChange();
      else setDown((e as Error).message);
    }
  }, [onAuthChange]);

  React.useEffect(() => {
    load();
    const t = setInterval(load, 3000);
    return () => clearInterval(t);
  }, [load]);

  const run = React.useCallback<Run>(
    async (fn, ok) => {
      pause.current = true;
      try {
        await fn();
        if (ok) toast.success(ok);
      } catch (e) {
        toast.error((e as Error).message);
      } finally {
        pause.current = false;
        load();
      }
    },
    [load],
  );

  async function logout() {
    await api("POST", "api/logout").catch(() => {});
    onAuthChange();
  }

  // Fall back to a sensible view when nothing (or a removed workspace) is selected.
  const workspaces = state?.workspaces ?? [];
  let current: View | null = view;
  if (state && (!current || (current.kind === "ws" && !workspaces.some((w) => w.id === (current as { id: string }).id)))) {
    current = workspaces.length ? { kind: "ws", id: workspaces[0].id } : { kind: "net" };
  }
  const ws = current?.kind === "ws" ? workspaces.find((w) => w.id === current.id) : undefined;
  const projects = workspaces.filter((w) => !w.home_lib);
  const libs = workspaces.filter((w) => w.home_lib);
  const health = state ? tunnelHealth(state.tunnel, state.public_url, state.reach) : null;
  const alertPref = useAlertPref();
  const reachWatch = useReachAlert(state?.reach, state?.public_url ?? "", alertPref.on);

  return (
    <div className="flex h-svh flex-col">
      <header className="bg-background flex h-14 shrink-0 items-center gap-3 border-b px-4">
        <div className="bg-primary text-primary-foreground flex size-7 items-center justify-center rounded-md">
          <FolderGit2 className="size-4" />
        </div>
        <span className="hidden font-semibold sm:inline">hxoa</span>
        <nav className="scrollbar-none flex min-w-0 items-center gap-1 overflow-x-auto sm:ml-4">
          <HeadTab
            active={current?.kind === "observe"}
            onClick={() => setView({ kind: "observe", tab: "tasks", range: "7d", agent: "" })}
            icon={<Eye />}
            label="观测"
          />
          <HeadTab
            active={current?.kind === "activity"}
            onClick={() => setView({ kind: "activity", open: [], timeline: false })}
            icon={<Radar />}
            label="实时活动"
          />
          <HeadTab active={current?.kind === "net"} onClick={() => setView({ kind: "net" })} icon={<Globe />} label="公网访问">
            {health && (
              <span className={cn("size-2 rounded-full", health.tone === "ok" ? "bg-success" : health.tone === "bad" ? "bg-destructive" : "bg-amber-500")} />
            )}
          </HeadTab>
          <HeadTab active={current?.kind === "remote"} onClick={() => setView({ kind: "remote" })} icon={<Smartphone />} label="远程管理" />
          <HeadTab
            active={current?.kind === "prompts"}
            onClick={() => setView({ kind: "prompts", section: PROMPT_SECTIONS[0], preview: PROMPT_PREVIEWS[0] })}
            icon={<ScrollText />}
            label="提示词"
          />
          <HeadTab active={current?.kind === "ops"} onClick={() => setView({ kind: "ops" })} icon={<Activity />} label="操作记录" />
        </nav>
        <div className="ml-auto flex shrink-0 items-center gap-2">
          {down && <Badge variant="destructive">后端不可用</Badge>}
          <AlertToggle on={alertPref.on} onChange={alertPref.set} />
          {state && <UpdateButton server={state.server} info={upd.info} onOpen={() => setView({ kind: "update" })} />}
          {auth.mode === "none" ? (
            <Badge variant="outline" className="gap-1">
              <ShieldCheck />
              <span className="hidden sm:inline">上游认证</span>
            </Badge>
          ) : (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="sm">
                  <CircleUser />
                  <span className="hidden sm:inline">{auth.username || "未设置账号"}</span>
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuLabel className="text-muted-foreground text-xs font-normal">
                  {auth.has_account ? `已登录: ${auth.username}` : "还没有设置账号"}
                </DropdownMenuLabel>
                <DropdownMenuSeparator />
                <DropdownMenuItem onSelect={() => setAccount(true)}>
                  <KeyRound />
                  {auth.has_account ? "修改账号密码" : "设置账号密码"}
                </DropdownMenuItem>
                {auth.has_account && (
                  <DropdownMenuItem variant="destructive" onSelect={logout}>
                    <LogOut />
                    退出登录
                  </DropdownMenuItem>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      </header>

      <ReachBanner w={reachWatch} now={Date.now()} onOpen={() => setView({ kind: "net" })} />

      <div className="flex min-h-0 flex-1">
        {/* the activity view needs no workspace list, so narrow screens give it the full width */}
        <aside className={cn("bg-muted/30 w-72 shrink-0 flex-col border-r", current?.kind === "activity" ? "hidden md:flex" : "flex")}>
          <div className="flex items-center justify-between px-4 pt-4 pb-2">
            <span className="text-muted-foreground text-xs font-medium">工作区</span>
            <Button size="icon-sm" variant="ghost" onClick={() => setAdding("ws")} title="添加工作区">
              <Plus />
            </Button>
          </div>
          <nav className="flex-1 space-y-0.5 overflow-y-auto px-2 pb-2">
            <WorkspaceTree workspaces={projects} selected={current?.kind === "ws" ? current.id : undefined} onSelect={(id) => setView({ kind: "ws", id })} />
            {state && projects.length === 0 && (
              <button
                onClick={() => setAdding("ws")}
                className="text-muted-foreground hover:bg-accent flex w-full cursor-pointer items-center gap-2 rounded-md border border-dashed px-3 py-3 text-sm"
              >
                <Plus className="size-4" />
                添加第一个工作区
              </button>
            )}
            <div className="flex items-center justify-between px-2 pt-4 pb-1">
              <span className="text-muted-foreground flex items-center gap-1.5 text-xs font-medium" title="所有会话共享的上下文仓库 (架构说明, 接口契约, ADR)">
                <BookOpen className="size-3.5" />
                home 库
              </span>
              <Button size="icon-sm" variant="ghost" onClick={() => setAdding("home")} title="登记 home 库">
                <Plus />
              </Button>
            </div>
            <WorkspaceTree
              workspaces={libs}
              selected={current?.kind === "ws" ? current.id : undefined}
              onSelect={(id) => setView({ kind: "ws", id })}
              storageKey="hxoa.tree.closed.home"
            />
            {state && libs.length === 0 && (
              <button
                onClick={() => setAdding("home")}
                className="text-muted-foreground hover:bg-accent flex w-full cursor-pointer items-start gap-2 rounded-md border border-dashed px-3 py-2.5 text-left text-xs leading-relaxed"
              >
                <Plus className="mt-0.5 size-3.5 shrink-0" />
                登记一个 home 库, 项目工作区就能在「设置」里关联它
              </button>
            )}
          </nav>
        </aside>

        <main className="min-w-0 flex-1 overflow-y-auto">
          <div
            className={cn(
              "mx-auto py-6",
              current?.kind === "activity" ? "px-4 sm:px-8" : "px-8",
              current?.kind === "observe" || current?.kind === "prompts" || current?.kind === "activity" ? "max-w-6xl" : "max-w-4xl",
            )}
          >
            {auth.seeded && (
              <div className="bg-background mb-5 flex flex-wrap items-center gap-3 rounded-lg border border-amber-500/40 px-4 py-3 text-sm">
                <KeyRound className="size-4 text-amber-600" />
                <span>你正在用安装时生成的初始密码 (用户 admin)。建议改成自己的账号密码。</span>
                <Button size="sm" variant="outline" className="ml-auto" onClick={() => setAccount(true)}>
                  去修改
                </Button>
              </div>
            )}
            {state && current?.kind === "net" && <NetworkView tunnel={state.tunnel} publicUrl={state.public_url} reach={state.reach} run={run} />}
            {state && current?.kind === "remote" && <RemoteAdminView run={run} publicUrl={state.public_url} />}
            {state && current?.kind === "update" && <UpdateView server={state.server} upd={upd} />}
            {current?.kind === "observe" && !current.session && (
              <ObserveView
                range={current.range}
                agent={current.agent}
                tab={current.tab}
                onRange={(range) => setView({ ...current, range })}
                onAgent={(agent) => setView({ ...current, agent })}
                onTab={(tab) => setView({ ...current, tab })}
                onOpen={(session, ep) => setView({ ...current, session, ep })}
              />
            )}
            {current?.kind === "observe" && current.session && (
              <SessionView
                id={current.session}
                ep={current.ep}
                onBack={() => setView({ ...current, session: undefined, ep: undefined })}
                onEpisode={(ep) => setView({ ...current, ep })}
              />
            )}
            {current?.kind === "prompts" && (
              <PromptsView
                section={current.section}
                preview={current.preview}
                onSection={(section) => setView({ ...current, section })}
                onPreview={(preview) => setView({ ...current, preview })}
              />
            )}
            {current?.kind === "activity" && <ActivityView route={current} onRoute={(r) => setView({ kind: "activity", ...r })} onLogin={onAuthChange} />}
            {state && current?.kind === "ops" && (
              <section className="grid gap-4">
                <h1 className="text-xl font-semibold">操作记录</h1>
                <OpsTable ops={ops} />
              </section>
            )}
            {state && ws && (
              <WorkspaceView
                key={ws.id}
                ws={ws}
                all={workspaces}
                ops={ops.filter((o) => o.ws === ws.name)}
                publicReady={health?.tone === "ok"}
                run={run}
                onPrompt={(label, text) => setPrompt({ label, text })}
                onOpenNet={() => setView({ kind: "net" })}
                onAddHome={() => setAdding("home")}
              />
            )}
          </div>
        </main>
      </div>

      <AddWorkspaceDialog
        open={!!adding}
        homeLib={adding === "home"}
        onOpenChange={(o) => setAdding(o ? adding || "ws" : false)}
        run={run}
        existing={workspaces.map((w) => w.path)}
        onAdded={(id) => {
          setAdding(false);
          if (id) setView({ kind: "ws", id });
        }}
      />
      <PromptDialog
        value={prompt}
        reach={state?.reach}
        onClose={() => setPrompt(null)}
        onFix={() => {
          setPrompt(null);
          setView({ kind: "net" });
        }}
      />
      <AccountDialog open={account} onOpenChange={setAccount} auth={auth} onSaved={onAuthChange} />
    </div>
  );
}

// One header tab; below lg only its icon shows, the label stays as the tooltip.
function HeadTab({
  active,
  onClick,
  icon,
  label,
  children,
}: {
  active: boolean;
  onClick: () => void;
  icon: React.ReactNode;
  label: string;
  children?: React.ReactNode;
}) {
  return (
    <HxButton
      variant="ghost"
      size="sm"
      onClick={onClick}
      title={label}
      aria-current={active ? "page" : undefined}
      className={cn("gap-1.5 px-2.5 font-normal", active ? "bg-muted text-foreground font-medium" : "text-muted-foreground")}
    >
      {icon}
      <span className="hidden lg:inline">{label}</span>
      {children}
    </HxButton>
  );
}
