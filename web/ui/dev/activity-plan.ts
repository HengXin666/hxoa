// Dev-only structured plans: a lane whose plan went v1 -> v4 with plan against actual, and one with an input still unrevised.
import type { ActSpec, ActStep, AgentActivity, PlanItem } from "../src/lib/api";
import { stats, summary, type Spec } from "./activity-steps";

const iso = (now: number, m: number) => new Date(now - m * 60_000).toISOString();

/** The attachment URL the mock serves dev/plan-diagram.svg for. */
export const DIAGRAM = "https://github.com/user-attachments/assets/0d6c8f3e-2b1a-4c5d-9e7f-1a2b3c4d5e6f";

type Row = [PlanItem, ActStep["state"], number, number, Spec, string, number, number, Partial<ActStep>?];

const item = (id: string, title: string, how: string, files: string[], check: string): PlanItem => ({ id, title, how, files, check });

function rows(now: number, list: Row[]): ActStep[] {
  return list.map(([plan, state, from, to, spec, note, v, cv, extra]) => {
    const st = stats(spec);
    const ran = state !== "pending" && state !== "dropped" && Object.keys(st.n).length > 0;
    return {
      id: plan.id,
      plan,
      title: plan.title,
      state,
      src: "plan",
      v,
      cv,
      ...(state === "current" ? { phase: "verify" as const } : {}),
      ...(state !== "pending" && from ? { start: iso(now, from) } : {}),
      ...(state === "done" || state === "blocked" ? { end: iso(now, to) } : {}),
      ...(ran ? { stats: st, summary: summary(st) } : {}),
      ...(note ? { note } : {}),
      ...extra,
    };
  });
}

export function mainPlan(now: number): { spec: ActSpec; steps: ActStep[] } {
  const spec: ActSpec = {
    issue: "#45",
    arch: "lanePlan 存每条 lane 的版本化计划, 每条用户输入先修订再干活\nhxoa step 把读写, 命令和测试记到进行中的那一项\n面板: 概览只放紧凑的 Todo 列, 详情页对照计划和实际",
    v: 4,
    revs: [
      { v: 1, at: iso(now, 112), input: "实时活动做成 Todo, 每步能看到统计" },
      {
        v: 2,
        at: iso(now, 74),
        input: "概览只留紧凑的列, 点进去是单独的详情页",
        reason: "详情从内联展开改成独立路由",
        added: ["route"],
        dropped: ["inline"],
        changed: ["ui: how, files"],
      },
      { v: 3, at: iso(now, 41), input: "旧客户端别被强制挡住", reason: "门禁按客户端版本分级", added: ["compat"], moved: true },
      { v: 4, at: iso(now, 12), input: "截图要亮暗两套", reason: "shots 一项已经包含", nochange: true },
    ],
  };
  const steps = rows(now, [
    [
      item(
        "srv",
        "服务端计划模型",
        "lanePlan 存版本和 diff, step 移动状态, ops 记到进行中的项",
        ["internal/server/activity_plan.go", "internal/server/activity.go"],
        "go test ./internal/server/...",
      ),
      "done",
      108,
      62,
      {
        write: [
          "internal/server/activity_plan.go",
          "internal/server/activity.go",
          "internal/server/activity_steps.go",
          "internal/server/activity_steps_test.go",
        ],
        read: 9,
        cmd: 6,
        test: [["go test ./internal/server/...", 4, 1]],
        rework: 1,
      },
      "版本 diff 和偏离标记写完, go test 通过",
      1,
      1,
      { drift: ["slow"] },
    ],
    [
      item(
        "cli",
        "hxoa plan / step 命令",
        "plan -f 收 JSON 或行格式, --input/--reason/--nochange; step <id> start|done|blocked",
        ["cmd/hxoa/ckpt.go", "internal/proto/plan.go"],
        "go test ./cmd/... ./internal/proto/...",
      ),
      "done",
      62,
      48,
      { write: ["cmd/hxoa/ckpt.go", "internal/proto/plan.go", "internal/proto/plan_test.go"], read: 4, cmd: 3, test: [["go test ./internal/proto/...", 2]] },
      "行格式和 JSON 都能解析",
      1,
      1,
    ],
    [
      item(
        "compat",
        "旧客户端兼容",
        "X-Hxoa-Client 低于 2.18.0 时计划规则只提示不拦",
        ["internal/server/pstack_gate.go", "internal/proto/activity.go"],
        "pstack_test 旧客户端写入 200",
      ),
      "done",
      40,
      31,
      {
        write: ["internal/server/pstack_gate.go", "internal/proto/activity.go", "internal/server/pstack_test.go"],
        read: 3,
        cmd: 2,
        test: [["go test ./internal/...", 2]],
      },
      "旧客户端只收到提示",
      3,
      3,
    ],
    [
      item(
        "route",
        "详情页路由",
        "/activity/<lane> 独立页, 返回时恢复概览滚动",
        ["web/ui/src/lib/routes.ts", "web/ui/src/components/activity/model.ts"],
        "深链接, 硬刷新, 前进后退都能用",
      ),
      "done",
      31,
      22,
      { write: ["web/ui/src/lib/routes.ts", "web/ui/src/components/activity/model.ts"], read: 2, cmd: 1, build: [["npm run check", 1]] },
      "深链接和返回都验证过",
      2,
      2,
    ],
    [
      item(
        "ui",
        "概览列和详情页",
        "概览只放紧凑的列; 详情: 架构图, 版本时间线, 计划 vs 实际",
        ["web/ui/src/components/activity/"],
        "npm run build, 8 列一屏放下",
      ),
      "current",
      22,
      0,
      {
        write: [
          "web/ui/src/components/activity/PlanView.tsx",
          "web/ui/src/components/activity/TodoLanes.tsx",
          "web/ui/src/components/activity/AgentDetail.tsx",
          "docs/hxoa/README.md",
        ],
        read: 5,
        cmd: 4,
        build: [["npm run build", 3, 1]],
      },
      "详情页三块都出来了, 在调亮色",
      1,
      2,
      { drift: ["off_files"], off: ["docs/hxoa/README.md"] },
    ],
    [item("shots", "亮暗截图", "mock 数据, 概览约 8 列和详情页各拍亮暗两张", ["web/ui/dev/"], "4 张截图贴到 PR"), "pending", 0, 0, {}, "", 1, 1],
    [item("ship", "PR 和发布", "PR 正文写 Why 和 Closes #45, CI 绿后合并, 打 tag", [], "release v2.18.0 出来"), "pending", 0, 0, {}, "", 1, 1],
    [
      item("inline", "概览内联展开", "点列在概览下方展开步骤图", ["web/ui/src/components/activity/ActivityView.tsx"], "展开收起都对"),
      "dropped",
      0,
      0,
      {},
      "详情从内联展开改成独立路由",
      1,
      2,
    ],
  ]);
  const loose = stats({ write: ["NOTES.md"], read: 4, cmd: 2 });
  steps.push({ title: "没挂到计划项的活动", state: "done", src: "loose", start: iso(now, 111), stats: loose, summary: summary(loose), drift: ["unplanned"] });
  return { spec, steps };
}

/** A lane that got a new user input and has not revised its plan yet. */
export function pendingSpec(now: number, a: AgentActivity): ActSpec {
  return {
    issue: "#41",
    arch: "Event 带 agent 字段, 内存注册表按 lane 回放",
    v: 2,
    revs: [
      { v: 1, at: iso(now, 27), input: "实时活动按 agent 分开" },
      { v: 2, at: iso(now, 13), input: "回放要能恢复统计", reason: "加 replay 一项", added: ["replay"] },
    ],
    pending: a.steps.length ? "GET /api/activity 也要带上图" : undefined,
  };
}
