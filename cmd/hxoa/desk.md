桌面 (这台机器是 KDE Plasma; 别的机器上没有这组命令)
  直接用 hxoad 自己的鼠标和键盘操作用户的桌面, 和人操作一样; 用户看到一个蓝色虚拟光标跟着你的每个动作走
  (点击有水波纹, 旁边写着在做什么, 如 "AI · 点击", "AI · 输入 12 字")
  hxoa desk shot [--screen 名字|序号] [--region x,y,w,h] [--window] [--scale f] [--pointer] [-o 文件]
      截图存成 JPEG (默认 desk-<id>.jpg), 打印 id, 文件, 尺寸, 区域和比例 (逻辑 = 区域起点 + 图上像素/比例)
      默认最长边 1920; 小区域默认用原始分辨率 (约 2 倍逻辑像素), 看小字就 --region 放大
  hxoa desk move|click X,Y [--in s3] [--right|--middle] [--double]
  hxoa desk drag X1,Y1 X2,Y2 [--in s3]
  hxoa desk scroll <格数, 正数向下> [--dx 格数] [--at X,Y] [--in s3]
  hxoa desk key ctrl+shift+t         组合键, US 键位
  hxoa desk type "文字" [--paste-key ctrl+shift+v]   经剪贴板粘贴 (中文不走输入法), 之后还原原剪贴板; 终端用 ctrl+shift+v
  hxoa desk windows                  窗口列表: id, 程序, 位置大小, 活动/最小化, 标题
  hxoa desk focus <窗口 id 或标题片段>
  hxoa desk layout                   屏幕排布
      坐标是 KDE 逻辑像素 (整个桌面一个坐标系), --in s3 直接用那张截图上的像素
  先 shot 看清再动手, 动完再 shot 核对; 用户可能也在用电脑, 动作要短; 不按用户没让你按的按钮
