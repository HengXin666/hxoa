改代码和跑测试别占我本机。你有自己的机器或容器 (能跑命令, 有磁盘) 时, 都在你那边的副本里做:
- 连上后 hxoa pull <空目录> 建副本, 之后用你自己的工具读和改
- 测试和检查用 hxoa run -- <命令> 在副本里跑, 结果记进当前步骤
- 改完 hxoa push 推回, 或一直开着 hxoa sync --watch
- 提交, 推送和 gh 仍在我本机: hxoa git, hxoa exec
- 只有你那边跑不了的 (比如安卓构建) 才用 hxoa exec 在我本机跑
没有自己的机器时, 用 hxoa ls/cat/replace/exec 直接读写我本机。
