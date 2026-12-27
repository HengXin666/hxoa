package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

//go:embed desk.md
var deskGuide string

// deskCmd is one hxoa desk action: the flags that take a value and how its
// arguments become a request.
type deskCmd struct {
	use   string
	vals  []string
	build func(f *flags) (*proto.DeskActReq, error)
}

var deskCmds = map[string]deskCmd{
	"tree": {"tree [--window id|标题片段]", []string{"window"}, func(f *flags) (*proto.DeskActReq, error) {
		return &proto.DeskActReq{Op: "tree", Window: f.str("window")}, nil
	}},
	"find": {"find <名字/角色/文字片段> [--window id|标题片段]", []string{"window"}, func(f *flags) (*proto.DeskActReq, error) {
		if len(f.pos) == 0 {
			return nil, errors.New("要给要找的名字, 角色或文字")
		}
		return &proto.DeskActReq{Op: "find", Query: strings.Join(f.pos, " "), Window: f.str("window")}, nil
	}},
	"elem": {"elem <e12|路径> press | set \"文字\" | select <序号> | value <数> | scroll", nil, func(f *flags) (*proto.DeskActReq, error) {
		if len(f.pos) < 2 {
			return nil, errors.New("要元素和动作")
		}
		r := &proto.DeskActReq{Op: "elem", Elem: f.pos[0], Action: f.pos[1]}
		arg := strings.Join(f.pos[2:], " ")
		switch r.Action {
		case "set":
			r.Text = arg
		case "select":
			n, err := strconv.Atoi(arg)
			if err != nil {
				return nil, errors.New("select 要给子项序号")
			}
			r.Index = n
		case "value":
			v, err := strconv.ParseFloat(arg, 64)
			if err != nil {
				return nil, errors.New("value 要给数")
			}
			r.Value = v
		}
		return r, nil
	}},
	"move": {"move X,Y [--in s3]", []string{"in"}, func(f *flags) (*proto.DeskActReq, error) {
		at, err := onePoint(f)
		return &proto.DeskActReq{Op: "move", At: at}, err
	}},
	"click": {"click X,Y [--in s3] [--right|--middle] [--double]", []string{"in"}, func(f *flags) (*proto.DeskActReq, error) {
		at, err := onePoint(f)
		r := &proto.DeskActReq{Op: "click", At: at}
		switch {
		case f.has("right"):
			r.Button = "right"
		case f.has("middle"):
			r.Button = "middle"
		}
		if f.has("double") {
			r.Count = 2
		}
		return r, err
	}},
	"drag": {"drag X1,Y1 X2,Y2 [--in s3]", []string{"in"}, func(f *flags) (*proto.DeskActReq, error) {
		if len(f.pos) != 2 {
			return nil, errors.New("要两个坐标")
		}
		at, err := parsePoint(f.pos[0])
		if err != nil {
			return nil, err
		}
		to, err := parsePoint(f.pos[1])
		return &proto.DeskActReq{Op: "drag", At: at, To: to}, err
	}},
	"scroll": {"scroll <格数> [--dx 格数] [--at X,Y] [--in s3]", []string{"in", "dx", "at"}, func(f *flags) (*proto.DeskActReq, error) {
		r := &proto.DeskActReq{Op: "scroll", DX: f.num(0, "dx")}
		if len(f.pos) > 1 {
			return nil, errors.New("只要一个格数")
		}
		if len(f.pos) == 1 {
			n, err := strconv.Atoi(f.pos[0])
			if err != nil {
				return nil, fmt.Errorf("格数要是整数: %s", f.pos[0])
			}
			r.DY = n
		}
		for k := range f.set { // scroll -3 reads as a flag named 3
			if n, err := strconv.Atoi(k); err == nil {
				r.DY = -n
			}
		}
		if a := f.str("at"); a != "" {
			at, err := parsePoint(a)
			if err != nil {
				return nil, err
			}
			r.At = at
		}
		return r, nil
	}},
	"key": {"key <组合键, 如 ctrl+shift+t>", nil, func(f *flags) (*proto.DeskActReq, error) {
		if len(f.pos) != 1 {
			return nil, errors.New("要一个组合键")
		}
		return &proto.DeskActReq{Op: "key", Keys: f.pos[0]}, nil
	}},
	"type": {"type \"文字\" [--paste-key ctrl+shift+v]", []string{"paste-key"}, func(f *flags) (*proto.DeskActReq, error) {
		if len(f.pos) == 0 {
			return nil, errors.New("要给文字")
		}
		return &proto.DeskActReq{Op: "type", Text: strings.Join(f.pos, " "), PasteKey: f.str("paste-key")}, nil
	}},
	"windows": {"windows", nil, func(f *flags) (*proto.DeskActReq, error) { return &proto.DeskActReq{Op: "windows"}, nil }},
	"focus": {"focus <窗口 id 或标题片段>", nil, func(f *flags) (*proto.DeskActReq, error) {
		if len(f.pos) == 0 {
			return nil, errors.New("要给窗口 id 或标题片段")
		}
		return &proto.DeskActReq{Op: "focus", Window: strings.Join(f.pos, " ")}, nil
	}},
}

func onePoint(f *flags) (*proto.DeskPoint, error) {
	if len(f.pos) != 1 {
		return nil, errors.New("要一个坐标 X,Y")
	}
	return parsePoint(f.pos[0])
}

func parsePoint(s string) (*proto.DeskPoint, error) {
	xs, ys, ok := strings.Cut(s, ",")
	x, err1 := strconv.ParseFloat(strings.TrimSpace(xs), 64)
	y, err2 := strconv.ParseFloat(strings.TrimSpace(ys), 64)
	if !ok || err1 != nil || err2 != nil {
		return nil, fmt.Errorf("坐标写成 X,Y: %q", s)
	}
	return &proto.DeskPoint{X: x, Y: y}, nil
}

func parseRect(s string) (*proto.DeskRect, error) {
	p := strings.Split(s, ",")
	if len(p) != 4 {
		return nil, fmt.Errorf("区域写成 x,y,w,h: %q", s)
	}
	var v [4]float64
	for i := range p {
		n, err := strconv.ParseFloat(strings.TrimSpace(p[i]), 64)
		if err != nil {
			return nil, fmt.Errorf("区域写成 x,y,w,h: %q", s)
		}
		v[i] = n
	}
	return &proto.DeskRect{X: v[0], Y: v[1], W: v[2], H: v[3]}, nil
}

// errNoDesk is what hxoa says when the machine has no desktop to drive: the
// same as any command it does not know.
func errNoDesk() error { return usage("未知命令 desk, 运行 hxoa guide 查看用法") }

// deskCall sends a desk request; a machine without a desktop answers it as
// an unknown path, and then desk does not exist for this client.
func deskCall(c *config, path string, body, out any) error {
	err := call(c, "POST", path, nil, body, out)
	var ee *exitErr
	if errors.As(err, &ee) && ee.code == 4 && strings.Contains(ee.msg, "hxoad agent API") {
		if c.Desk {
			c.Desk = false
			saveCfg(c)
		}
		return errNoDesk()
	}
	return err
}

func cmdDesk(c *config, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		if !c.Desk {
			return errNoDesk()
		}
		fmt.Print(deskGuide)
		return nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "shot":
		return cmdDeskShot(c, rest)
	case "layout":
		return cmdDeskLayout(c)
	}
	dc, ok := deskCmds[sub]
	if !ok {
		if !c.Desk {
			return errNoDesk()
		}
		return usage("desk 没有 " + sub + ", 运行 hxoa desk help 查看用法")
	}
	f := parse(rest, dc.vals...)
	req, err := dc.build(f)
	if err != nil {
		return usage("desk " + dc.use + ": " + err.Error())
	}
	req.Shot = f.str("in")
	req.Real = f.has("real-input")
	var r proto.DeskActReply
	if err := deskCall(c, "/v1/desk/act", req, &r); err != nil {
		return err
	}
	printDeskAct(req, &r)
	return nil
}

func printDeskAct(req *proto.DeskActReq, r *proto.DeskActReply) {
	if req.Op == "tree" || req.Op == "find" || req.Op == "elem" {
		for _, e := range r.Elems {
			fmt.Println(elemLine(e, req.Op == "tree"))
		}
		if r.Window != nil {
			meta("窗口 %s %s; %d 个元素; hxoa desk elem <id> press|set|select|value|scroll 经无障碍接口操作, 不动用户的鼠标键盘", r.Window.ID, r.Window.Title, len(r.Elems))
		}
		if r.More {
			meta("元素太多只列了前面的; 用 desk find 缩小范围")
		}
		if r.Note != "" {
			meta("%s", r.Note)
		}
		return
	}
	if req.Op == "windows" {
		for _, w := range r.Windows {
			state := ""
			if w.Active {
				state = " 活动"
			}
			if w.Minimized {
				state += " 最小化"
			}
			fmt.Printf("%s | %s | %.0f,%.0f %.0fx%.0f%s | %s\n", w.ID, w.App, w.Rect.X, w.Rect.Y, w.Rect.W, w.Rect.H, state, w.Title)
		}
		meta("%d 个窗口; hxoa desk focus <id|标题片段> 切换", len(r.Windows))
		return
	}
	line := "ok " + req.Op
	if r.At != nil {
		line += fmt.Sprintf(", 指针在 %.0f,%.0f", r.At.X, r.At.Y)
	}
	if req.Op == "focus" && len(r.Windows) == 1 {
		line += ", 已切到 " + r.Windows[0].Title
	}
	if r.Note != "" {
		line += "; " + r.Note
	}
	fmt.Println(line)
}

// elemLine is one element: id, role, name, where, what it can do, its text.
func elemLine(e proto.DeskElem, indent bool) string {
	b := e.ID + " "
	if indent {
		b += strings.Repeat("  ", max(e.Depth-1, 0))
	}
	b += e.Role
	if e.Name != "" {
		b += " " + strconv.Quote(e.Name)
	}
	if e.Rect != nil {
		b += fmt.Sprintf(" @%.0f,%.0f %.0fx%.0f", e.Rect.X, e.Rect.Y, e.Rect.W, e.Rect.H)
	}
	if len(e.Can) > 0 {
		b += " [" + strings.Join(e.Can, ",") + "]"
	}
	if len(e.States) > 0 {
		b += " (" + strings.Join(e.States, ",") + ")"
	}
	if e.Value != nil {
		b += fmt.Sprintf(" 值=%g", *e.Value)
	}
	if e.Text != "" {
		b += " 文字=" + strconv.Quote(e.Text)
	}
	return b + " | " + e.Path
}

func cmdDeskShot(c *config, args []string) error {
	f := parse(args, "screen", "region", "scale", "o")
	req := &proto.DeskShotReq{Screen: f.str("screen"), Window: f.has("window"), Pointer: f.has("pointer")}
	if s := f.str("region"); s != "" {
		r, err := parseRect(s)
		if err != nil {
			return usage(err.Error())
		}
		req.Region = r
	}
	if s := f.str("scale"); s != "" {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v <= 0 {
			return usage("--scale 是每逻辑像素的图像像素, 如 0.5")
		}
		req.Scale = v
	}
	var r proto.DeskShot
	if err := deskCall(c, "/v1/desk/shot", req, &r); err != nil {
		return err
	}
	out := f.str("o")
	if out == "" {
		out = "desk-" + r.ID + ".jpg"
	}
	if err := os.WriteFile(out, r.JPEG, 0o644); err != nil {
		return err
	}
	if len(r.Layout.Screens) > 0 {
		meta("%s", layoutLine(r.Layout))
	}
	fmt.Printf("%s %s %dx%d %s 区域 %.0f,%.0f %.0fx%.0f 比例 %.3f (逻辑 = 区域起点 + 图上像素/%.3f; 动作加 --in %s 直接用图上坐标)\n",
		r.ID, out, r.W, r.H, human(int64(len(r.JPEG))), r.Crop.X, r.Crop.Y, r.Crop.W, r.Crop.H, r.Scale, r.Scale, r.ID)
	return nil
}

func layoutLine(l proto.DeskLayout) string {
	var b []string
	for i, s := range l.Screens {
		r := s.Rect
		b = append(b, fmt.Sprintf("%d=%s %.0f,%.0f %.0fx%.0f ×%g", i+1, s.Name, r.X, r.Y, r.W, r.H, s.Scale))
	}
	return "屏幕 " + strings.Join(b, "; ")
}

func cmdDeskLayout(c *config) error {
	var r proto.DeskActReply
	if err := deskCall(c, "/v1/desk/act", &proto.DeskActReq{Op: "layout"}, &r); err != nil {
		return err
	}
	if r.Layout == nil {
		return errors.New("hxoad 没回屏幕排布")
	}
	for i, s := range r.Layout.Screens {
		x := s.Rect
		fmt.Printf("%d %s %.0f,%.0f %.0fx%.0f 缩放 %g\n", i+1, s.Name, x.X, x.Y, x.W, x.H, s.Scale)
	}
	b := r.Layout.Box
	meta("整个桌面 %.0f,%.0f %.0fx%.0f (逻辑像素)", b.X, b.Y, b.W, b.H)
	return nil
}
