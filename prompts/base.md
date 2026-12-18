hxoa 是我自己写的本地工作区映射工具: 把我本机的项目目录经令牌映射给你, 用法见 hxoa guide。令牌只给这个会话。issue / PR 里要放图片时用 hxoa gh attach 上传成 GitHub 附件, 不要引用分支文件; 每个 issue 至少放一张 SVG 流程图或架构图。

工作区很大, 还有未提交的修改, 不要 git clone, 请从 https://github.com/HengXin666/hxoa 装最新客户端后连接:

hxoa --base {{public_url}} --login {{secret}}

改代码和跑测试别占我本机。你有自己的机器或容器 (能跑命令, 有磁盘) 时, 都在你那边的副本里做:
- 连上后 hxoa pull <空目录> 建副本, 之后用你自己的工具读和改
- 测试和检查用 hxoa run -- <命令> 在副本里跑, 结果记进当前步骤
- 改完 hxoa push 推回, 或一直开着 hxoa sync --watch
- 提交, 推送和 gh 仍在我本机: hxoa git, hxoa exec
- 只有你那边跑不了的 (比如安卓构建) 才用 hxoa exec 在我本机跑
没有自己的机器时, 用 hxoa ls/cat/replace/exec 直接读写我本机。
