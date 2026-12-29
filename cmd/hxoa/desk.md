桌面 (这台机器是 KDE Plasma; 别的机器上没有这组命令)
  直接用 hxoad 自己的鼠标和键盘操作用户的桌面, 和人操作一样; 用户看到一个蓝色虚拟光标跟着你的每个动作走
  (点击有水波纹, 旁边写着在做什么, 如 "AI · 点击", "AI · 输入 12 字")
  hxoa desk shot [--screen 名字|序号] [--region x,y,w,h] [--window] [--scale f] [--pointer] [--no-frame] [-o 文件]
      截图存成 JPEG (默认 desk-<id>.jpg), 打印 id, 文件, 尺寸, 区域和比例 (逻辑 = 区域起点 + 图上像素/比例)
      拍完在用户屏幕上用淡蓝方框和一道扫光标出拍到的范围, 约 1 秒淡出, 不进截图; --no-frame 或 HXOA_DESK_FRAME=off 不标
      默认最长边 1920; 小区域默认用原始分辨率 (约 2 倍逻辑像素), 看小字就 --region 放大
  hxoa desk move|click X,Y [--in s3] [--right|--middle] [--double]
  hxoa desk drag X1,Y1 X2,Y2 [--in s3]
  hxoa desk scroll <格数, 正数向下> [--dx 格数] [--at X,Y] [--in s3]
  hxoa desk key ctrl+shift+t         组合键, US 键位
  hxoa desk type "文字" [--paste-key ctrl+shift+v]   经剪贴板粘贴 (中文不走输入法), 之后还原原剪贴板; 终端用 ctrl+shift+v
  hxoa desk windows                  窗口列表: id, 程序, 位置大小, 活动/最小化, 标题
  hxoa desk focus <窗口 id 或标题片段>
  hxoa desk layout                   屏幕排布
  只指给用户看 (用户自己点, 你不碰鼠标键盘焦点和剪贴板): 在点击穿透的遮罩上画手绘标注, 几秒后自己淡出
  hxoa desk draw arrow X1,Y1 X2,Y2         箭头, 从尾画到尖
  hxoa desk draw circle|box|underline x,y,w,h   圈, 框, 下划线 (区域用 tree/find 的 rect 或截图上量的)
  hxoa desk draw text X,Y "文字"            手写文字气泡, X,Y 是气泡左上角
      [--text 旁注] [--color red|blue|green|orange] [--hold 秒, 默认 8, 最长 120] [--in s3]; 多条会叠着, 最多 20 条
  hxoa desk clear                    立即清掉所有标注
  hxoa desk shot --marks             截图里留着标注, 核对画的位置 (默认截图会先藏起光标和标注)
      坐标是 KDE 逻辑像素 (整个桌面一个坐标系), --in s3 直接用那张截图上的像素
  先 shot 看清再动手, 动完再 shot 核对; 用户可能也在用电脑, 动作要短; 不按用户没让你按的按钮
  用户怕误操作或只问在哪里时, 用 draw 指给他看, 不要 click
