// Dev-only: files the fixture lanes into 3 workspaces, 4 connections and their parallel sessions, with waiting, failing and linked ones.
import type { ActStep, AgentActivity } from "../src/lib/api";

const MIN = 60_000;
const ROOT = "/home/dev/code/";
const SPACE = { hxoa: ROOT + "hxoa", "HX-Home": ROOT + "HX-Home", "HX-AIOA": ROOT + "HX-AIOA" } as const;

type Meta = Partial<AgentActivity> & { space: keyof typeof SPACE };

const CONN: Record<string, Pick<AgentActivity, "label" | "client" | "pstack" | "attach">> = {
  t1: { label: "hark", client: "2.19.0", pstack: "enforce", attach: true },
  t2: { label: "codex", client: undefined, pstack: "hint", attach: true },
  t3: { label: "aegis", client: "2.18.1", pstack: "hint", attach: false },
  t4: { label: "claude", client: "2.19.0", pstack: "enforce", attach: true },
};

const META: Record<string, Meta> = {
  "t1:": { space: "hxoa", session: "a1f3c09e" },
  "t1:panel-ui": { space: "hxoa", session: "a1f3c09e" },
  "t1:go-api": { space: "hxoa", session: "a1f3c09e" },
  "t1:docs": { space: "hxoa", session: "7c2e5b10", agent: "" },
  "t2:": { space: "hxoa" },
  "t2:ci": { space: "hxoa" },
  "t3:reviewer": { space: "HX-Home", session: "e01b77d2" },
  "t5:": { space: "HX-Home", session: "9d4a2f61", tok: "t3" },
  "t4:": { space: "HX-AIOA", session: "3b8f0a44", branch: "fix/412-sync-replay" },
};

const PR = (now: number) => ({
  repo: "HengXin666/HX-AIOA",
  num: 412,
  kind: "pr" as const,
  title: "同步冲突重放, 断线后补齐",
  state: "open" as const,
  url: "https://github.com/HengXin666/HX-AIOA/pull/412",
  at: new Date(now - 15 * MIN).toISOString(),
});

const iso = (now: number, m: number) => new Date(now - m * MIN).toISOString();

function steps(now: number, list: [string, ActStep["state"], number, ActStep["phase"]?, string?][]): ActStep[] {
  return list.map(([title, state, from, phase, summary]) => ({
    title,
    state,
    src: "plan",
    ...(phase ? { phase } : {}),
    ...(state !== "pending" ? { start: iso(now, from) } : {}),
    ...(state === "done" ? { end: iso(now, from - 3) } : {}),
    ...(summary ? { summary } : {}),
  }));
}

export function placeLanes(now: number, agents: AgentActivity[]) {
  for (const a of agents) {
    const m = META[a.id];
    if (!m) continue;
    Object.assign(a, m, CONN[m.tok ?? a.tok], { root: SPACE[m.space] });
    a.id = `${a.tok}:${a.agent}${a.session ? "@" + a.session : ""}`;
  }
  const docs = agents.find((a) => a.id === "t1:@7c2e5b10")!;
  const main = agents.find((a) => a.id === "t1:@a1f3c09e")!;
  docs.links = [main.links[0]];
  const ci = agents.find((a) => a.id === "t2:ci")!;
  ci.attention = [{ kind: "exec_failed", at: iso(now, 6.5), text: "go test ./internal/server/... FAIL TestPstackGate (exit 1)" }];
  ci.fails = 1;

  const pr = agents.find((a) => a.tok === "t4")!;
  pr.links = [PR(now)];
  const base = { ...pr, ckpts: 0, fails: 0, attention: [], recent: [], spec: undefined, ckpt: undefined, current: undefined };
  agents.push({
    ...base,
    id: "t4:@5e21d3c8",
    session: "5e21d3c8",
    state: "working",
    started: iso(now, 31),
    last: iso(now, 0.4),
    current: { op: "exec", target: "npm --prefix web run test -- sync", since: iso(now, 1.2) },
    files: ["web/src/sync/replay.ts"],
    phases: [
      { phase: "read", start: iso(now, 31), end: iso(now, 24), n: 12 },
      { phase: "code", start: iso(now, 24), end: iso(now, 2), n: 30 },
      { phase: "verify", start: iso(now, 1.2), end: iso(now, 0.4), n: 2 },
    ],
    steps: steps(now, [
      ["读同步协议和 #412 的服务端改动", "done", 31, "read"],
      ["web 端补齐断线期间的事件", "done", 24, "code", "改 4 个文件 (web/src/sync/)"],
      ["重放测试", "current", 1.2, "verify", "npm --prefix web run test -- sync"],
      ["推到 #412 的分支", "pending", 0],
    ]),
  });
  agents.push({
    ...base,
    id: "t4:@c0d9e7a1",
    session: "c0d9e7a1",
    branch: "feat/415-android-badge",
    links: [{ ...PR(now), num: 415, kind: "issue", title: "Android 未读角标不清零", url: "https://github.com/HengXin666/HX-AIOA/issues/415" }],
    state: "idle",
    started: iso(now, 44),
    last: iso(now, 3.2),
    fails: 2,
    attention: [{ kind: "gate_failed", at: iso(now, 3.2), text: ".hxoa/checks.yml: ./gradlew :app:testDebugUnitTest 失败 2 项" }],
    phases: [
      { phase: "read", start: iso(now, 44), end: iso(now, 36), n: 9 },
      { phase: "code", start: iso(now, 36), end: iso(now, 9), n: 22 },
      { phase: "verify", start: iso(now, 8), end: iso(now, 3.2), n: 4, fail: 2 },
    ],
    steps: steps(now, [
      ["定位角标计数来源", "done", 44, "read"],
      ["收到已读回执时清零", "done", 36, "code", "改 3 个文件 (app/notify/)"],
      ["单测 + 提交检查", "current", 8, "verify", "gradlew testDebugUnitTest (2 失败)"],
      ["开 PR", "pending", 0],
    ]).map((s) => (s.state === "current" ? { ...s, stats: { n: { test: 2, test_fail: 2 } } } : s)),
  });
}
