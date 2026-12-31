// Panel state at the owner's scale for the scroll bench: many project workspaces, one home library
// they all pair with, dozens of sessions each. Every poll (tick) moves the busy sessions' last_seen
// and op counts, and brings one temp session online or takes it offline, the way a live hxoad does.

export interface Size {
  projects: number;
  sessions: number; // per project, user or online temp: the rows a project shows
  temp: number; // per project, offline temp: folded away
  churn: number; // 0 nothing changes, 1 busy sessions tick, 2 also a temp session comes and goes per project
}

const iso = (ms: number) => new Date(ms).toISOString();
const START = Date.now();

export function state(size: Size, tick0: number, now0: number) {
  const tick = size.churn ? tick0 : 0;
  const now = size.churn ? now0 : START;
  const home = { id: "home", name: "HX-Home", path: "/home/hx/code/HXLoLis/HX-Home", tokens: [] as object[] };
  const projects = [];
  for (let p = 0; p < size.projects; p++) {
    const id = `p${p}`;
    const tokens = [];
    const n = size.sessions + size.temp;
    for (let s = 0; s < n; s++) {
      const temp = s >= size.sessions;
      // one temp session per project flips online every other tick
      const flips = size.churn > 1 && s === size.sessions && (tick + p) % 2 === 0;
      const online = s < 3 || flips;
      const busy = online && s < 3;
      const tid = `${id}-t${s}`;
      const hid = `h-${tid}`;
      const seen = busy ? now - 1000 : now - (s + 1) * 3_600_000;
      tokens.push({
        id: tid,
        label: temp ? `agent-${p}-${s}` : `hark-${s}`,
        workspace: id,
        online,
        last_seen: iso(seen),
        last_ip: "127.0.0.1",
        ops: busy ? 1000 + tick * 7 + s : 40 + s,
        home: hid,
        pstack_level: "enforce",
        kind: temp ? "temp" : "user",
        worker: { exists: true, branch: `wt/${tid}`, ahead: String(s % 4), behind: "0" },
      });
      home.tokens.push({
        id: hid,
        label: temp ? `agent-${p}-${s}` : `hark-${s}`,
        workspace: "home",
        online,
        last_seen: iso(seen),
        ops: busy ? 500 + tick * 3 : 10,
        auto: true,
        pstack_level: "hint",
        kind: "user",
      });
    }
    projects.push({
      id,
      name: `project-${String(p).padStart(2, "0")}`,
      path: `/home/hx/code/HXLoLis/${p % 4 === 0 ? "apps" : p % 4 === 1 ? "infra" : p % 4 === 2 ? "blog" : "tools"}/project-${p}`,
      workers: true,
      exec: true,
      home: "home",
      pstack_default: "enforce",
      git: true,
      branch: "main",
      online: tokens.filter((t) => t.online).length,
      tokens,
    });
  }
  const homeWs = {
    ...home,
    workers: false,
    exec: true,
    home_lib: true,
    pstack_default: "hint",
    git: true,
    branch: "main",
    online: home.tokens.filter((t: any) => t.online).length,
  };
  return {
    ok: true,
    public_url: "https://fs.example.com",
    server: "bench",
    workspaces: [...projects, homeWs],
    tunnel: { mode: "token", state: "running", via: "token", url: "https://fs.example.com", settings: { ngrok_token: false, tools: {} } },
    reach: { url: "https://fs.example.com", last: { at: iso(now), via: "token", ok: true, ms: 120, detail: "" }, down_since: null },
  };
}

export function ops(size: Size, tick0: number, now0: number) {
  const tick = size.churn ? tick0 : 0;
  const now = size.churn ? now0 : START;
  return {
    ok: true,
    ops: Array.from({ length: 200 }, (_, i) => ({
      at: iso(now - i * 1000),
      who: `hark-${i % 5}`,
      ws: i % 2 ? "HX-Home" : `project-0${i % 9}`,
      op: ["read", "write", "exec", "ls"][(i + tick) % 4],
      target: `internal/server/file${(i + tick) % 50}.go`,
      ok: true,
    })),
  };
}
