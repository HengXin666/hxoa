桌面 (这台机器是 KDE Plasma; 别的机器上没有这组命令)
  用户可能正在用电脑: 默认不碰他的鼠标, 键盘和焦点。元素经无障碍接口 (AT-SPI) 找和操作, 用户看到的蓝色虚拟光标
  只是示意 (飘到元素上, 按下有水波纹, 旁边写着在做什么), 真鼠标留在用户手里
  hxoa desk shot [--screen 名字|序号] [--region x,y,w,h] [--window] [--scale f] [--pointer] [-o 文件]
      截图存成 JPEG (默认 desk-<id>.jpg), 打印 id, 文件, 尺寸, 区域和比例 (逻辑 = 区域起点 + 图上像素/比例)
      默认最长边 1920; 小区域默认用原始分辨率 (约 2 倍逻辑像素), 看小字就 --region 放大
  hxoa desk windows                  窗口列表: id, 程序, 位置大小, 活动/最小化, 标题
  hxoa desk tree [--window id|标题片段]   元素树 (默认活动窗口): e<序号>, 角色, 名字, 桌面坐标, 能做的 [press,set,select,value], 状态, 文字, 路径
  hxoa desk find <名字/角色/文字片段> [--window ...]   只列匹配的元素, 也给 e<序号>
  hxoa desk elem <e12|路径> press | set "文字" | select <子项序号> | value <数> | scroll
      e<序号> 指最近一次 tree/find; 路径 pid:frame/i/j 界面不变时一直有效. set 整段替换文字 (中文直接写, 不经剪贴板和输入法)
  hxoa desk layout                   屏幕排布
  没接入无障碍的程序 (已经开着的 Firefox/Chrome 等) 读不到树, 报错会说明; 不要擅自改用真实输入
  真实输入 (会占用用户的鼠标和键盘焦点, 只在用户明确同意后加 --real-input):
    hxoa desk move|click X,Y [--in s3] [--right|--middle] [--double] --real-input
    hxoa desk drag X1,Y1 X2,Y2 / scroll <格数> [--at X,Y] / key ctrl+v / type "文字" / focus <窗口> --real-input
      坐标是 KDE 逻辑像素, --in s3 用那张截图上的像素; type 经剪贴板粘贴后还原剪贴板
  先 shot 或 tree 看清再动手; 不按用户没让你按的按钮
