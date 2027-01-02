// Dev-only vite plugin: HXOA_MOCK=1|empty|down answers the panel's API from fixtures instead of hxoad.
import { readFileSync } from "node:fs";
import type { Plugin } from "vite";
import { activityFixture } from "./activity-fixture";
import { applyMonitor, monitorRoute } from "./activity-monitor";
import { observeFixture, observeMonitorRoute } from "./observe-fixture";
import { cloudReconnect, cloudWorkspace } from "./cloud-fixture";

const PROBE = 5000;

/** Returns null unless HXOA_MOCK is set; `apply: "serve"` keeps it out of `vite build` either way. */
export function panelMock(mode = process.env.HXOA_MOCK): Plugin | null {
  if (!mode) return null;
  const t0 = Date.now();
  const json = (body: unknown) => JSON.stringify(body);
  // the cloud-agent plugin's config; writes change it for the rest of the dev session
  const cloud = {
    enabled: mode !== "empty",
    gateways:
      mode === "empty"
        ? []
        : [
            { id: "g1a2b3", name: "botark", base: "http://127.0.0.1:17170", added_at: 1767000000 },
            { id: "g4d5e6", name: "botark-lab", base: "https://lab.example.com/botark", added_at: 1767100000 },
          ],
  };
  const cloudHealth = (g: { base: string }) =>
    g.base.includes("lab.") ? { error: "Get \"https://lab.example.com/botark/api/v1/health\": dial tcp: i/o timeout" } : { health: { ok: true, version: "0.9.3" } };
  const cloudWs = cloudWorkspace();
  // the AIOA sync: on, a few queued while AIOA answers 503
  const aioa = {
    enabled: mode !== "empty",
    target: mode === "empty" ? "" : "https://aioa.woa.qzz.io/api/v1/hxoa/c7f2a9/push",
    queued: mode === "empty" ? 0 : 3,
    pushed: mode === "empty" ? 0 : 128,
    last_ok: mode === "empty" ? undefined : t0 - 4 * 60_000,
    last_try: mode === "empty" ? undefined : t0 - 20_000,
    error: mode === "empty" ? undefined : "推送对方返回 503 Service Unavailable",
  };
  const routes: Record<string, () => unknown> = {
    "/api/auth": () => ({ mode: "none", logged_in: true, user: "dev", username: "dev", has_account: false, seeded: false }),
    "/api/ops": () => ({ ops: [] }),
    "/api/observe": () => observeFixture(Date.now()),
    "/api/update": () => ({ update: null }),
    "/api/gh-app": () => ({
      gh_app:
        mode === "empty"
          ? { configured: false, path: "/home/dev/.config/hxoad/github-app.json", data_dir: "/home/dev/.config/hxoad" }
          : {
              configured: true,
              path: "/home/dev/.config/hxoad/github-app.json",
              data_dir: "/home/dev/.config/hxoad",
              app: { app_id: 123456, slug: "dev-agent", installation_id: 7890123, account: "dev", bot: "dev-agent[bot]", bot_email: "9001+dev-agent[bot]@users.noreply.example.com", key_path: "/home/dev/.config/hxoad/dev-agent.pem" },
              token: { expires: new Date(Date.now() + 50 * 60000).toISOString(), all: false, repos: ["dev/hxoa", "dev/hxoa-assets"] },
            },
    }),
    "/api/activity": () => (mode === "empty" ? { now: new Date().toISOString(), agents: [] } : applyMonitor(activityFixture(t0, Date.now()))),
    "/api/state": () => {
      // a new probe every PROBE ms, failing in "down" mode, so the disconnect alert can be exercised
      const at = new Date(Math.floor(Date.now() / PROBE) * PROBE).toISOString();
      const ok = mode !== "down";
      return {
        public_url: "https://fs.example.com",
        server: "dev",
        workspaces: [
          {
            id: "w1",
            name: "hxoa",
            path: "/home/dev/code/hxoa",
            workers: true,
            exec: true,
            pstack_default: "hint",
            git: true,
            branch: "main",
            online: 3,
            tokens: [],
          },
          {
            id: "w3",
            name: "HX-AIOA",
            path: "/home/dev/code/HX-AIOA",
            workers: true,
            exec: true,
            pstack_default: "enforce",
            git: true,
            branch: "main",
            online: 3,
            tokens: [],
          },
          {
            id: "w2",
            name: "HX-Home",
            path: "/home/dev/code/HX-Home",
            workers: false,
            exec: true,
            home_lib: true,
            pstack_default: "hint",
            git: true,
            branch: "main",
            online: 2,
            tokens: [],
          },
        ],
        tunnel: { mode: "token", state: "running", via: "token", url: "https://fs.example.com", settings: { ngrok_token: false, tools: {} } },
        reach: {
          url: "https://fs.example.com",
          last: { at, via: "token", ok, ms: ok ? 180 : 0, detail: ok ? "" : "HTTP 530" },
          down_since: ok ? null : new Date(t0).toISOString(),
        },
      };
    },
  };
  return {
    name: "hxoa-panel-mock",
    apply: "serve",
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if ((req.url ?? "").startsWith("/api/activity/diagram?")) {
          res.setHeader("Content-Type", "image/svg+xml");
          return res.end(readFileSync(new URL("./plan-diagram.svg", import.meta.url)));
        }
        const mon = (req.url ?? "").match(/^\/api\/(?:activity\/(hide|restore|clear-done|settings)|observe\/(settings))$/);
        if (mon && (req.method === "POST" || req.method === "PUT")) {
          let raw = "";
          req.on("data", (c) => (raw += c));
          req.on("end", () => {
            res.setHeader("Content-Type", "application/json");
            const body = raw ? JSON.parse(raw) : {};
            const obs = mon[2] ? observeMonitorRoute(mon[2], body) : mon[1] === "hide" || mon[1] === "restore" ? observeMonitorRoute(mon[1], body) : null;
            res.end(json(obs ?? monitorRoute(mon[1], body, () => applyMonitor(activityFixture(t0, Date.now())))));
          });
          return;
        }
        if (req.url === "/api/cloud-agent/reconnect" && req.method === "POST") {
          let raw = "";
          req.on("data", (c) => (raw += c));
          req.on("end", () => {
            const out = cloudReconnect(raw ? JSON.parse(raw) : {});
            res.setHeader("Content-Type", "application/json");
            res.statusCode = out.status;
            setTimeout(() => res.end(json(out.body)), 900);
          });
          return;
        }
        const cw = (req.url ?? "").match(/^\/api\/cloud-agent\/gateways\/([^/?]+)\/(workspace|groups)(\?.*)?$/);
        if (cw) {
          let raw = "";
          req.on("data", (c) => (raw += c));
          req.on("end", () => {
            res.setHeader("Content-Type", "application/json");
            const g = cloud.gateways.find((x) => x.id === cw[1]);
            if (!g || g.base.includes("lab.")) {
              res.statusCode = g ? 502 : 404;
              const error = g ? 'Get "https://lab.example.com/botark/api/v1/workspace": dial tcp: i/o timeout' : "没有这条网关";
              return res.end(json({ ok: false, error, code: g ? "upstream" : "not_found" }));
            }
            const out = cloudWs(req.method ?? "GET", cw[2] as "workspace" | "groups", cw[3] ?? "", raw ? JSON.parse(raw) : {});
            setTimeout(() => res.end(json(out)), cw[3]?.includes("refresh=1") || req.method === "PUT" ? 500 : 150);
          });
          return;
        }
        if ((req.url ?? "").startsWith("/api/cloud-agent/aioa-sync")) {
          let raw = "";
          req.on("data", (c) => (raw += c));
          req.on("end", () => {
            res.setHeader("Content-Type", "application/json");
            const body = raw ? JSON.parse(raw) : {};
            if (req.method === "PUT") aioa.enabled = !!body.enabled;
            res.end(json({ ok: true, sync: aioa }));
          });
          return;
        }
        const cm = (req.url ?? "").match(/^\/api\/cloud-agent(?:\/gateways(?:\/([^/?]+))?)?(\?health=1)?$/);
        if (cm) {
          let raw = "";
          req.on("data", (c) => (raw += c));
          req.on("end", () => {
            res.setHeader("Content-Type", "application/json");
            const body = raw ? JSON.parse(raw) : {};
            const m = req.method ?? "GET";
            if (m === "PUT") cloud.enabled = !!body.enabled;
            if (m === "POST") {
              if (!String(body.base).startsWith("http")) {
                res.statusCode = 400;
                return res.end(json({ ok: false, error: "base 只收 http / https", code: "bad_request" }));
              }
              cloud.gateways.push({ id: "g" + Math.random().toString(36).slice(2, 7), name: body.name, base: body.base, added_at: Math.floor(Date.now() / 1000) });
            }
            const g = cloud.gateways.find((x) => x.id === cm[1]);
            if (m === "PATCH" && g) Object.assign(g, body.name ? { name: body.name } : {}, body.base ? { base: body.base } : {});
            if (m === "DELETE") cloud.gateways = cloud.gateways.filter((x) => x.id !== cm[1]);
            const gateways = cm[2] ? cloud.gateways.map((x) => ({ ...x, ...cloudHealth(x) })) : cloud.gateways;
            setTimeout(() => res.end(json({ ok: true, enabled: cloud.enabled, gateways })), cm[2] ? 400 : 0);
          });
          return;
        }
        const route = routes[(req.url ?? "").split("?")[0]];
        if (!route) return next();
        res.setHeader("Content-Type", "application/json");
        const body = route() as object;
        // /api/activity mirrors hxoad: the bare shape, no `ok` wrapper
        res.end(json(req.url?.startsWith("/api/activity") ? body : { ok: true, ...body }));
      });
    },
  };
}
