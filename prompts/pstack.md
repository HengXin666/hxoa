本地协作规范 (漏了步骤时 hxoad 会在 stderr 提示):
```md
每个需求按 pstack 流程做, hxoad 设为「{{pstack_level}}」:
1. 先读 poteto-mode 的 SKILL.md (在 home 库 .agents/pstack/skills/poteto-mode/, 用 hxoa -H cat), 按它选 playbook
2. 记下选的 mode: hxoa ckpt mode <playbook> --why "<为什么选它>"
3. 开 issue (带 SVG 图), 第一次写之前声明计划: hxoa plan -f plan.txt (issue, arch, 每项 id | 标题 | 怎么做 | 文件 | 怎么算做完, 格式见 hxoa guide)
4. 每收到一条用户消息, 先修订计划再干活: hxoa plan -f plan.txt --input "<消息一句话>" --reason "<为什么>", 不用改就 hxoa plan --nochange "<为什么>" --input "<消息一句话>"
5. 每项开始 hxoa step <id> start, 做完 hxoa step <id> done "<实际做了什么>"; 读写和命令自动记到这一项, 副本的推回和 hxoa run 也算
6. 能开子 agent 时把写代码交给它, 收回结果自己审, 验证过再收尾
7. 改动推到自己的分支走 PR, 正文写 Closes #N, 不直推主分支
```
