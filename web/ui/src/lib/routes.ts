// The panel's route table: every view, its path under the panel root and its query.
import * as React from "react";
import { TABS, type Tab } from "@/components/observe/ObserveView";
import { RANGES, type Range } from "@/components/observe/model";
import { PROMPT_PREVIEWS, PROMPT_SECTIONS } from "@/components/prompts/PromptsView";
import type { ActivityRoute } from "@/components/activity/ActivityView";

export type View =
  | { kind: "ws"; id: string }
  | { kind: "net" }
  | { kind: "ops" }
  | { kind: "remote" }
  | { kind: "mask" }
  | { kind: "update" }
  | { kind: "ghapp" }
  | { kind: "cloud"; gateway?: string }
  | ({ kind: "activity" } & ActivityRoute)
  | { kind: "prompts"; section: string; preview: string }
  | { kind: "observe"; session?: string; ep?: number; tab: Tab; range: Range; agent: string };

type Kind = View["kind"];
type Of<K extends Kind> = Extract<View, { kind: K }>;

// rest is the decoded path after the view's own segment
type Route<K extends Kind> = {
  parse: (rest: string[], q: URLSearchParams) => Of<K> | null;
  format: (v: Of<K>) => { rest?: string[]; q?: Record<string, string | false | undefined> };
};

const bare = <K extends "net" | "ops" | "remote" | "mask" | "update" | "ghapp">(kind: K): Route<K> => ({
  parse: (rest) => (rest.length ? null : ({ kind } as Of<K>)),
  format: () => ({}),
});

const ROUTES: { [K in Kind]: Route<K> } = {
  ws: {
    parse: ([id, ...more]) => (id && !more.length ? { kind: "ws", id } : null),
    format: (v) => ({ rest: [v.id] }),
  },
  net: bare("net"),
  ops: bare("ops"),
  remote: bare("remote"),
  mask: bare("mask"),
  update: bare("update"),
  ghapp: bare("ghapp"),
  cloud: {
    parse: ([gateway, ...more]) => (more.length ? null : { kind: "cloud", gateway: gateway || undefined }),
    format: (v) => ({ rest: v.gateway ? [v.gateway] : [] }),
  },
  activity: {
    parse: ([agent, ...more], q) =>
      more.length
        ? null
        : {
            kind: "activity",
            agent: agent || undefined,
            step: agent && Number(q.get("step")) >= 0 && q.has("step") ? Number(q.get("step")) - 1 : undefined,
            need: q.get("need") === "1" || undefined,
            removed: (!agent && q.get("removed") === "1") || undefined,
          },
    format: (v) => ({
      rest: v.agent ? [v.agent] : [],
      q: { step: !!v.agent && v.step !== undefined && String(Math.max(v.step, -1) + 1), need: !!v.need && "1", removed: !v.agent && !!v.removed && "1" },
    }),
  },
  prompts: {
    parse: (rest, q) => {
      if (rest.length) return null;
      const s = q.get("s") ?? "";
      const p = q.get("p") ?? "";
      return { kind: "prompts", section: PROMPT_SECTIONS.includes(s) ? s : PROMPT_SECTIONS[0], preview: PROMPT_PREVIEWS.includes(p) ? p : PROMPT_PREVIEWS[0] };
    },
    format: (v) => ({ q: { s: v.section !== PROMPT_SECTIONS[0] && v.section, p: v.preview !== PROMPT_PREVIEWS[0] && v.preview } }),
  },
  observe: {
    parse: ([session, ...more], q) => {
      if (more.length) return null;
      const since = q.get("since");
      const tab = q.get("tab");
      const ep = Number(q.get("ep"));
      return {
        kind: "observe",
        session: session || undefined,
        ep: ep > 0 ? ep - 1 : undefined,
        tab: tab && tab in TABS ? (tab as Tab) : "tasks",
        range: since && since in RANGES ? (since as Range) : "7d",
        agent: q.get("agent") ?? "",
      };
    },
    format: (v) => ({
      rest: v.session ? [v.session] : [],
      q: {
        since: v.range !== "7d" && v.range,
        agent: v.agent || undefined,
        tab: v.tab !== "tasks" && !v.session && v.tab,
        ep: !!v.session && v.ep !== undefined && String(v.ep + 1),
      },
    }),
  },
};

// Old view names that still open something.
const ALIASES: Record<string, (q: URLSearchParams) => [Kind, URLSearchParams]> = {
  flow: (q) => {
    q.set("tab", "flow");
    return ["observe", q];
  },
};

/** The panel root as an absolute path ending in "/"; hxoad sets it with a <base> tag, also under a proxy prefix. */
export const BASE = new URL(document.baseURI).pathname.replace(/[^/]*$/, "");

/** Parses a path relative to the panel root ("activity/t1%3Aw1") and its query into a view. */
export function parseRoute(path: string, q: URLSearchParams): View | null {
  let [head, ...rest] = path.split("/").filter(Boolean);
  if (!head) return null;
  let segs: string[];
  try {
    segs = rest.map(decodeURIComponent);
  } catch {
    return null;
  }
  if (head in ALIASES) [head, q] = ALIASES[head](q);
  if (!(head in ROUTES)) return null;
  return (ROUTES[head as Kind] as Route<Kind>).parse(segs, q);
}

/** The view's path relative to the panel root, with its query. */
export function routePath(v: View): string {
  const { rest = [], q = {} } = (ROUTES[v.kind] as Route<Kind>).format(v);
  const qs = new URLSearchParams();
  for (const [k, x] of Object.entries(q)) if (x) qs.set(k, x);
  const s = qs.toString();
  return [v.kind, ...rest.map(encodeURIComponent)].join("/") + (s ? "?" + s : "");
}

/** An absolute href for a link to the view. */
export const hrefOf = (v: View) => BASE + routePath(v);

function readLocation(): View | null {
  if (!location.pathname.startsWith(BASE)) return null;
  return parseRoute(location.pathname.slice(BASE.length), new URLSearchParams(location.search));
}

const EVENT = "hxoa:route";

/** Goes to a view: a new path is a history step, a changed query replaces the entry. */
export function navigate(v: View) {
  const next = hrefOf(v);
  const cur = location.pathname + location.search;
  if (next !== cur) {
    if (next.split("?")[0] === location.pathname) history.replaceState(null, "", next);
    else history.pushState(null, "", next);
  }
  window.dispatchEvent(new CustomEvent<View>(EVENT, { detail: v }));
}

/** Rewrites an old "#activity/<id>" bookmark to its path once, before the first render. */
export function migrateHashRoute() {
  if (location.hash.length < 2) return;
  const [path, qs] = location.hash.slice(1).split("?");
  const v = parseRoute(path, new URLSearchParams(qs ?? ""));
  if (v) history.replaceState(null, "", hrefOf(v));
}

/** The current view, kept in step with back/forward and with clicks on in-panel links. */
export function useRoute(): [View | null, (v: View) => void] {
  const [view, setView] = React.useState<View | null>(readLocation);
  React.useEffect(() => {
    const onPop = () => setView(readLocation());
    const onNav = (e: Event) => setView((e as CustomEvent<View>).detail);
    const onClick = (e: MouseEvent) => {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      const a = (e.target as Element | null)?.closest?.("a");
      if (!a || (a.target && a.target !== "_self") || a.hasAttribute("download")) return;
      const u = new URL(a.href, document.baseURI);
      if (u.origin !== location.origin || !u.pathname.startsWith(BASE)) return;
      const v = parseRoute(u.pathname.slice(BASE.length), u.searchParams);
      if (!v) return;
      e.preventDefault();
      navigate(v);
    };
    window.addEventListener("popstate", onPop);
    window.addEventListener(EVENT, onNav);
    document.addEventListener("click", onClick);
    return () => {
      window.removeEventListener("popstate", onPop);
      window.removeEventListener(EVENT, onNav);
      document.removeEventListener("click", onClick);
    };
  }, []);
  return [view, navigate];
}
