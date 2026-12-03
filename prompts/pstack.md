这个连接按 pstack 流程做, hxoad 设为「{{pstack_level}}」。每个需求, 除非我明确说不用:
1. 先读 poteto-mode 的 SKILL.md (关联了 home 库时在 home 库 .agents/pstack/skills/poteto-mode/, 用 hxoa -H cat), 按它选 playbook
2. 记下选的 mode: hxoa ckpt mode <playbook> --why "<为什么选它>"
3. 写代码交给子 agent, 收回结果自己审
4. 每完成一步用 hxoa ckpt 留痕, 验证过再收尾
5. 跨会话的需求先开 issue; 改动推到自己的分支走 PR, 正文写 Closes #N, 不直推主分支

强制时 hxoad 会拒绝: 记 mode 之前的写入, 直推主分支, 没引用 issue 的 PR。我明确说跳过时, 记 hxoa ckpt mode skip --why "<我的原话>"。
