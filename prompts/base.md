hxoa 是我自己写的本地工作区映射工具: 把我本机的项目目录经令牌映射给你, 用 hxoa ls/cat/replace/exec 读写和跑命令, 用法见 hxoa guide。令牌只给这个会话。issue / PR 里要放图片时用 hxoa gh attach 上传成 GitHub 附件, 不要引用分支文件; 每个 issue 至少放一张 SVG 流程图或架构图。

工作区很大, 还有未提交的修改, 没法打包或 clone, 请从 https://github.com/HengXin666/hxoa 装最新客户端后连接:

hxoa --base {{public_url}} --login {{secret}}
