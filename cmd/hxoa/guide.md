hxoa: 连接用户本机工作区的客户端. 路径都相对于工作区根目录.
元信息 (version 等) 以 "# ..." 打到 stderr, 内容打到 stdout.
退出码: 0 成功, 1 错误, 2 用法错误, 3 冲突, 4 不存在, 5 exec 超过 60 秒已转后台 (stderr 有 job id), 其他=命令自身退出码.

入门
  1. hxoa --base https://fs.lolioa.com --login <token>   (会打印 AGENTS.md 和 .hxoa/repo.yml; 并行 Agent 自动分会话, 同进程多 Agent 各设 HXOA_SESSION=<名>)
  2. 读 poteto-mode SKILL.md, 选 playbook
  3. hxoa start --mode <playbook> --why "<为什么>" -f plan.txt --repo owner/name --issue-title "<标题>" [--body-file 问题.md]
  4. 每条用户消息后 hxoa plan -f plan.txt --input "..." --reason "..."; 每项 hxoa step <id> start / done "<一句>"
  5. 分支 → PR (标题/发版按 repo.yml, 正文 ## Why + Closes #N) → CI 绿 → squash; hxoa 发版后 hxoad upgrade vX.Y.Z
  HX-Home 主检出由 hxoad 自动保持最新; 看到 "# HX-Home 主线同步失败" 先处理

连接
  hxoa login <token> --base <url>   连接 (令牌即身份, 由用户在面板上创建)
  hxoa -H <命令> ...                 读写关联的 home 库 (共享的架构说明与契约), 路径相对 home 库根目录; 同一个登录
  home 库主检出由 hxoad 自动跟上 origin/main: 每 5 分钟, 以及距上次超过 5 分钟时的 -H 请求前, fetch 后在 main 上
      git pull --rebase --autostash (不推送, 不 reset; 本地未提交改动和远端改了同一文件, 或 rebase 冲突, 就中止并保留改动).
      失败时每条 -H 命令 stderr 有 "# HX-Home 主线同步失败: ...", 面板顶部红条; hxoa -H status 显示领先/落后和上次同步时间.
      改 home 库仍走自己的 worktree + PR
  hxoa repo                         打印本仓库的 .hxoa/repo.yml (标题格式, 发版方式, issue/PR 格式, 检查); login 时也会打印
  HXOA_PROFILE=<名字> hxoa ...       同时连多个不相关的工作区时, 每个用一个 profile
  hxoa --as <名> <命令> ...          以子 Agent 身份发请求 (或 HXOA_AGENT=<名>, --as 优先), 面板的实时活动按它分开显示
  会话: 计划, 步骤和 pstack mode 只属于一个会话. 会话 = HXOA_SESSION, 否则由登录和发命令的 Agent 进程自动派生,
        共用 ~/.hxoa 的并行 Agent 自动分开; 同一个 Agent 进程里要分开 (或 Agent 每条命令换进程) 就各设 HXOA_SESSION=<名>
  hxoa status                       看工作区, 身份, 模式 (direct / worker), 是否只读, 开放的目录, 当前会话
  hxoa logout                       只结束本会话; hxoa logout --all 断开整个连接并删除本机登录
  令牌可能被限定为只读 (ro) 或只开放部分目录 (paths), login / status 会写明; 越界返回 denied, 不要绕

变更提示 (自动, 不用做什么)
  服务端记得你读过/改过哪些文件和 ls 过的目录. 别的连接改了其中某个 (direct 模式: 直接写了它,
  或 exec / 用户本机编辑器 / git 绕过 hxoa 改了它, ls 过的目录里多了或少了文件; worker 模式:
  新提交进了用户当前分支或 origin 上的同名分支), 你下一次跑 hxoa 时 stderr 会多一行 "# ...",
  写明哪个文件, 新版哪几行, 哪个提交. 看到就先重新 cat 那个文件 (worker 模式按提示 git merge 跟上) 再继续.
  git commit / git push 前会跑用户放在 .hxoa/checks.yml 的检查 (有的话), 不过就拒;
  确实要跳过: hxoa git --skip-check commit ..., 面板会标红.

查看 (省 token: 先 ls/grep 定位, 再按行读)
  hxoa ls [path] [-d 深度] [-m 上限]     目录; 默认 1 层, 跳过 .git node_modules
  hxoa grep <pattern> [path] [-g '*.go'] [-F] [-i] [-m 200]
  hxoa cat <path> [start] [end] [-n]   读文件, 可按行; -n 带行号
                                     # path v=<version> lines=N  (按行读时还有 rv=<range_version>)
  hxoa stat <path>                     只取 version
  hxoa pull <path> <本地目录>           打包下载整个目录 (只读快照; 要编辑并推回用下面的容器工作区)

修改 (都基于你读取时的版本, 期间文件被任何人改过就返回冲突, 不会覆盖)
  客户端会记住你最后一次 cat/stat/写入 某个文件时的版本, 所以 -v 一般不用写;
  没读过的文件不能改. 冲突后记忆会清掉, 必须重新 cat.
  hxoa replace <path> --old '原文' --new '新文'      精确替换, 原文必须唯一 (--all 全部)
  hxoa replace <path> --old-file a --new-file b     原文/新文放本地文件里 (多行最稳)
  hxoa replace <path> < edits.json                  多处: [{"old":..,"new":..,"all":false}]
  hxoa patch <path> <start> <end> < 新行             替换第 start..end 行 (1 起, 含两端)
  hxoa patch <path> <start> <end> -r <rv> < 新行     只校验这几行 (按行读取给的 rv), 文件别处被改也能写
                                                    插入: end=start-1; 删除: stdin 为空
  hxoa write <path> --new < 内容                     新建 (已存在会拒绝)
  hxoa write <path> < 内容                           整体改写
  hxoa push <本地文件> <path> [--new]                 上传本地文件
  hxoa rm <path>     hxoa mv <from> <to>     hxoa mkdir <path>
  -v <version> 可显式指定版本.
  隧道断开 (边缘回 502/530 或连接被重置) 时, 读和带版本的写自动按 2, 5, 10, 15 秒重试; exec 和 --force 只在 530 (没送到) 时重试.
  带版本的写重试后报冲突, 说明之前那次可能已生效, 重新 cat 核对.
  --force 跳过版本检查, 只在用户明确要求时用.

命令
  hxoa exec <command>                在根目录用 bash -lc 执行; 单个参数原样传, 管道可用
      --timeout 秒 (默认 120, 最长 1800)  --dir 子目录  --stdin (把本地 stdin 传过去)
      pstack 只检查命令行; --stdin 的内容只有喂给 bash/sh/python/ssh 当程序跑时才检查, cat > f 或 --body-file - 的正文不算
      --bg 后台跑, 返回 job id
      不加 --bg 时最多等 60 秒; 还没跑完就转后台, 打印目前的输出和 job id, 退出码 5.
      结束时下一次任意 hxoa 调用的 stderr 会通知 "后台 job ... 已结束", 也可以主动等:
  hxoa job <id> [--wait 45] [--kill]  看后台任务输出 / 等待 (单次最多 50 秒) / 终止
  hxoa git <args...>                  等于 exec git ...
      机主配了 GitHub App 时, exec 里的 gh 和 git 用 App 的令牌, 提交, issue 和 PR 记在 <slug>[bot] 名下;
      不用自己设 GH_TOKEN 或改提交作者; stderr 有 "# GitHub App ..." 时这条回退到机主的登录
      只读的 gh (gh api GET, pr view/checks/list, run list ...) 由 hxoad 在各 App 与机主登录里挑额度用得最少的;
      gh pr review 和评审评论用 review 角色的 App (没配就用 author); --gh-role <角色> 显式指定
  hxoa exec --on <ssh 主机> <command> 只这一次经 ssh 在该主机用 bash -lc 执行, 复用连接; --dir 是远端目录, 退出码原样返回
  hxoa ssh <ssh 主机>                 设默认远端 (先试连): 之后 exec 都在它上面跑, 每次 stderr 提示 "# 在 <主机> 执行"
  hxoa ssh [--off | -]                不带参数显示默认远端或 本机; --off 回本机; exec --local 只这一次在本机
      git / job / pull 和文件命令 (cat, ls, replace ...) 始终作用于映射的本机工作区, 不受默认远端影响
  hxoa merge                          worker 模式: 把你的分支合进用户当前分支 (有冲突会撤销并报错)
  输出超过 64K 时保留头尾.

容器工作区 (在自己的容器里编辑和跑测试, 省本机负载和往返)
  hxoa pull <空目录>                建副本并拿快照; 在已有副本里再 pull 拿本机的新改动
                                     副本里用任何工具编辑; 状态在 <副本>/.hxoa/copy/, 容器重启可续
  hxoa run [--] <command>            在副本里 (当前目录) 跑, 输出照常; 命令, 退出码, 用时, 末尾输出记进当前 step
                                     只在副本里用; 本机命令仍用 hxoa exec
  hxoa push                          先拉再推回副本的改动 (含删除, 改名); 和 write 一样要 mode, 计划和进行中的 step
      冲突 (本机同时改了同一文件): 不覆盖, 退出码 3; 本机版本在 .hxoa/copy/theirs/<路径>,
      合并进副本的文件后 hxoa push --resolved <路径>
  hxoa sync [--watch] [目录]          拉一次推一次; --watch 每 2 秒一次, 每 10 秒心跳, Ctrl-C 停时再推一次
      watch 断开 30 秒且还有没推的改动: 面板标红, 下一次 hxoa 调用 stderr 提示
      推被拒 (还没开 step 等) 或其中某条被拒 (范围外, 符号链接): 同一提示只打一次, 推送退避到最多 60 秒一次, 拉照常; 大于 4MiB 的文件不推: 本机发来过的算没推上, 副本里新建的跳过, 提示一次
  提交推送仍在本机: hxoa git ... (副本里有没推的改动时 stderr 提醒)

图床 (issue / PR 里的图片和文件)
  hxoa gh attach <文件...> --repo owner/name [--issue N]     传进图床仓库, 每个文件打一行 ![名](https://raw.githubusercontent.com/<owner>/hxoa-assets/<提交>/...)
      --body-file f [--edit-comment ID]   发评论 (或改这条评论), 正文里的 {{文件名}} 换成该图片, 打印评论地址
      默认用 hxoad 那边的 gh 令牌提交进公开的 <owner>/hxoa-assets (没有就建; HXOA_ATTACH_REPO 可换), 链接固定到提交, 不靠浏览器登录
      --browser auto|firefox|chrome|chromium|edge|brave  --profile 路径   老办法: 借机主浏览器的 github.com 登录传成 GitHub 附件
      本地有的文件从这里上传, 否则按工作区路径 (-H 为 home 库) 在 hxoad 那边读;
      每个连接默认可用 (机主可在面板对工作区关掉); 限定目录的连接只能传那些目录里的文件; 报缺令牌时请机主在 hxoad 那台机器 gh auth login
      每个 issue 至少放一张 SVG 流程图或架构图: 先 hxoa gh attach flow.svg --repo owner/name, 把打印的那行放进正文再 gh issue create

检查点 (用户在面板上看你读了哪些 AGENTS.md / rules / skill, 是否按步骤做)
  hxoa ckpt <阶段> <决定> [--why 原因] [--evidence <sha|file:line|命令>] [--result 结果]
      按 skill 或任务的步骤, 每完成一步记一条, 如 hxoa ckpt verify "go test 通过" --evidence "go test ./..."
  面板的阶段 (编码, 验证, PR/CI ...) 从你的操作自动推出, 不用为它报; 只有等用户或在审查时可以顺手一条: hxoa ckpt blocked "等用户确认" / hxoa ckpt review "盲审第 2 轮"

一条命令开工 (等于下面 ckpt mode + 画图开 issue + plan -f)
  hxoa start --mode <playbook> --why "<为什么>" -f plan.txt --repo owner/name --issue-title "<标题>" [--body-file 问题.md]
      plan.txt 可以不写 issue 行; 把计划画成 SVG 流程图上传, 开 issue (正文 = 问题.md + 图 + 计划), 再把 issue 写进计划并声明
      已有 issue 时不带 --issue-title, plan.txt 里写 issue: #N
  hxoa gh attach --from-plan plan.txt --repo owner/name    只把计划画成 SVG 上传, 打印 markdown (小修的 issue 图够用)
  hxoa shot <路由>... [--themes dark,light] [--size 1440x1000] [--dir .wt/x] [--out ./shots]
      在 hxoad 那边用 mock 数据起面板 (scripts/shot.sh), chromium 按主题截图, 拉回本地

计划 (pstack 强制时必做; 面板详情页按它对照计划和实际)
  1. ckpt mode 和开 issue 之后, 第一次写之前: hxoa plan -f plan.txt   (-f - 读 stdin; 也收 JSON)
       issue: #N
       arch: 怎么搭, 几行
       id | 标题 | 怎么做 (1-2 行) | 要动的文件或目录, 逗号分隔 | 怎么算做完
     标题是面板上这个会话的大字: 简短中文动宾短语 (最多 20 字), 说这一步要达成什么
       好: 观测页支持部分移除 / 校验计划项标题 / 换上新版 hxoad
       差: 修改, fix bug, #e001, internal/server/x.go, cd web && npm run build  (命令放 how, 路径放 files)
       强制 + 2.18 以上客户端: 不合格的标题整份计划被拒; 其他情况只提醒
  2. 每收到一条用户消息, 先改计划再干活:
       hxoa plan -f plan.txt --input "<这条消息一句话>" --reason "<为什么这样改>"   (增删改项, 换顺序都靠改文件)
       hxoa plan --nochange "<为什么不用改>" --input "<这条消息一句话>"
     集成能拿到用户消息时可自动记一条待修订: hxoa plan input "<消息>" (Claude Code 的 UserPromptSubmit hook 用 hxoa plan input --hook)
  3. 每项开始和结束各一行: hxoa step <id> start / hxoa step <id> done "<实际做了什么>" / hxoa step <id> blocked "<卡在哪>"
     done 的说明一句简短中文 (最多 40 字), 面板显示成 上一步 ✓ ...; 写成命令或英文只提醒
     读写, 命令, 测试和用时自动记到进行中的那一项; 强制时没有计划, 有没修订的用户消息, 或没有进行中的项, 写入会被拒
  兼容: 这三条只对 hxoa 2.18.0 以上的客户端拦写入; 旧客户端在强制下也只收到提示, 升级后才拦 (hxoa version 看版本)
  旧的 hxoa ckpt plan "a; b" 和 --step N 还能用, 但不算结构化计划

云 Agent (机主在面板「云 Agent」页 打开并加了 BotArk 网关才有; 没开时报 not_found; 全文 docs/CLOUD_AGENT.md)
  hxoa cloud exec [-a Agent] "任务"          派一个云 Agent 去做: 每次开新会话 (接着说用 -r / -c), 阻塞到这一回合结束, 回复打到 stdout, 进度打到 stderr
      如果你会用 claude -p / codex exec: 用法一样; -r/--resume <会话> 与 -c/--continue 接着说, --output-format text|json|stream-json
      (--json 同 stream-json), -C/--cd <工作区> 选工作区, --timeout 秒 (默认 1800), --bg 不等; 提示词为 - 或管道输入时读 stdin
      退出码 0 完成, 1 出错, 5 超时 (提示怎么续等); 只有一个云 Agent 时 -a 可省
      新会话默认给它本工作区的连接令牌 (--no-workspace 不给), 第一条消息只是那个令牌的连接提示 (同面板建令牌时给的),
      它连上 (或那一回合结束, 或 10 分钟) 后才发任务 ("连上我的本地工作区之后再做:" 加任务); exec 等的, message_id 和回复都是任务那条;
      它能读写, 跑命令, 也能再派云 Agent (最多 3 层); 一回合有几条回复时全部拼起来 (空行隔开) 才算回复;
      它的计划与步骤报给你, 它派出去的各一行出现在 hxoa cloud status
      被派出去的云 Agent: 报错不是结论, 第一次报错 (401, denied, 连不上) 只是线索; 至少换三条路 (读文档与 issue, 找已有合法身份或工具, 换命令),
      都不通再原样贴每条报错与命令交回; 回合停在报错上又说要权限/要令牌/要人时, 会收到一条纠正 (每条派活最多 2 次),
      纠正用完仍放弃的作为真阻塞交回, status 显示「真阻塞」
  hxoa cloud agents / workspaces / status [目标]   能调度的 Agent; -C 能选的工作区; 网关, 账号额度, 你发出的消息与对方进度
  hxoa cloud send <目标> "消息" / new <Agent> "消息"   只发不等, 回复到了在你下一条 hxoa 命令的 stderr; 目标写 Agent 或 <账号>/<会话>
  hxoa cloud wait [message_id...] / reply [目标] <message_id> / log <目标> [--full] / stop <目标> / sessions / gateways
  hxoa cloud reconnect <目标>   对方容器被回收, 丢了 hxoa 登录时用: 原样重发连接提示 (令牌没了就按原范围新颁), 连上后接着做没回的消息;
      有消息没回, 对方 15 分钟没 hxoa 操作且回合已结束时 hxoad 自己重接, 每小时最多一次, status 里显示 "已自动重接 N 次";
      重接前都先从上游重读会话, 上游已有回复的直接结清 (status 显示「已结清: 上游已回复」), 不重接也不接着做
  hxoa cloud forget <message_id>   不再等本令牌发出的这条 (可给 task- 替身 id), status 显示「手动 forget」;
      同一会话里后发的一条回复了, 之前没回的自动结清, status 显示「已覆盖: 被 <mid> 的回复覆盖」
  都可加 -g 网关, --json; 分组没开放 (403 denied) 要机主在面板勾选; 远端 AI 走 A2A: /a2a/<网关>/<Agent>

规则
  1. 改文件前先读; 冲突 (退出码 3) 就重新读, 在新内容上重做修改, 不要 --force.
  2. 改动小就用 replace (不依赖行号, 最不容易改错) 或按行 patch, 不要整文件 write.
  3. 按行 patch 之后行号会变; 连续改同一文件的多处, 优先 replace, 或从下往上改.
  4. 不要凭记忆改: 很久没看过的地方先 cat 那几行再改.
  5. worker 模式: 你在自己的 git 工作树和分支里, 用户的目录不会变.
     做完一段就 hxoa git add -A, hxoa git commit -m '...'.
     要不要合入、推送, 按用户在对话里说的做. 合入前先跟上主线, 解决冲突, 跑验证:
       hxoa git fetch origin && hxoa git merge origin/<主线>
       hxoa git push origin HEAD:<主线>                     仓库没有远端时用 hxoa merge
  6. direct 模式: 你直接改用户的文件, 用户和本地工具可能同时在改, 尊重冲突.
  7. 不要动 .git 和 .hxoa (服务端也会拒绝写入).
  8. login 时会打印工作区根目录的 AGENTS.md, 按它做; 进子目录或别的仓库前先读那里的 AGENTS.md.
  9. issue / PR 里的图片一律用 hxoa gh attach 上传, 不要引用分支里的文件或指向分支的 raw 链接 (分支删了就裂).
     每个 issue 正文至少一张 SVG 流程图或架构图 (同样用 gh attach); pstack 提示/强制时没有图的 gh issue create 会被提示/拒绝.
