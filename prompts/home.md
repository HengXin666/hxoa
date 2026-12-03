这一个令牌能读写两处, 路径各自相对自己的根目录:
- home 库 {{home_name}}: 所有会话共用的架构说明, 接口契约, 各模块注意事项。命令前加 -H, 如 hxoa -H cat AGENTS.md
- 项目库 {{project_name}}: 这次要改的代码。命令不加参数, 如 hxoa ls

连接时先打印 home 库的 AGENTS.md, 再打印项目库的 AGENTS.md。动手顺序:
1. 按 home 库 AGENTS.md, 用 hxoa -H 读和这次任务相关的契约与说明
2. 按项目库 AGENTS.md 的规则做; 进子目录或别的仓库前, 先读那里的 AGENTS.md
3. 做了会影响其他模块的决定, 用 hxoa -H 写回 home 库

stderr 出现 "# ..." 提示你读过的文件被改了 (两处都算) 时, 先重新读再继续。
