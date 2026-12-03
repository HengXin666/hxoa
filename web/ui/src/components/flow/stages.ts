// pstack stages: order, labels and colours shared by the state diagram and the task strips.
import type { Stage } from "@/components/observe/model";

export const STAGES: {
  key: Stage;
  label: string;
  hint: string;
  bar: string;
}[] = [
  { key: "entry", label: "进入", hint: "读了 poteto-mode 的 SKILL.md 或 worker.md", bar: "bg-violet-500" },
  { key: "playbook", label: "选 playbook", hint: "读了 poteto-mode/playbooks/<名>.md", bar: "bg-indigo-500" },
  {
    key: "design",
    label: "设计 / 原则",
    hint: "读了别的 pstack skill (architect, arena, principle-* ...), 或非 verify 的存档点",
    bar: "bg-sky-500",
  },
  { key: "build", label: "实现", hint: "写入文件", bar: "bg-amber-500" },
  { key: "verify", label: "验证", hint: "跑了测试 / 构建 / 类型检查, 或 verify 存档点", bar: "bg-emerald-500" },
  { key: "commit", label: "提交", hint: "git commit 成功", bar: "bg-teal-600" },
  { key: "ship", label: "推送 / PR", hint: "git push, gh pr create / merge", bar: "bg-primary" },
];

export const IDX = Object.fromEntries(STAGES.map((s, i) => [s.key, i])) as Record<Stage, number>;
export const LABEL = Object.fromEntries(STAGES.map((s) => [s.key, s.label])) as Record<Stage, string>;

export const FLAGS: Record<string, string> = {
  build_before_entry: "没进 pstack 就动手",
  no_playbook: "没选 playbook 就动手",
  commit_unverified: "改完没验证就提交",
  unverified_end: "最后的改动没验证",
};
