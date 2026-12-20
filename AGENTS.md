# hxoa

把本机工作区映射给远端 AI 的读写与执行通道. 用法见 README.md, 协议见 docs/PROTOCOL.md

## 硬规则

- 每个 issue 正文至少一张 SVG 流程图或架构图, 用 `hxoa gh attach <图.svg> --repo HengXin666/hxoa` 上传 (进图床仓库 HengXin666/hxoa-assets, 链接固定到提交) 后贴进正文; 不引用分支里的文件. 缺图的 issue 会被 issue-diagram workflow 打上 needs-diagram
- issue / PR 里的其他图片也用 `hxoa gh attach`
- 改动走分支和 PR, PR 正文写 `## Why` 和 `Closes #N`; 不直推 main
- 推到 main 会自动定版本并发布: 源码里的版本已发过就补丁号加一. 要升次版本时同时改 `internal/server/agent.go` 的 ServerVersion 和 `cmd/hxoa/main.go` 的客户端版本, 提交标题写 `vX.Y.Z: 说明`
- 改了 `web/ui` 就重新构建 `web/static` 并一起提交 (hxoad 嵌入它)
- 提交前 `go vet ./... && go test ./...`, 面板改动再 `npm --prefix web/ui run build`
