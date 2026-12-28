package server

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/desk"
	"github.com/HengXin666/hxoa/internal/proto"
)

// deskOp is one action: what the virtual cursor and the activity feed call
// it, which points it takes, and how it runs. check sees the request before
// anything moves. A paint op only draws on the overlay, so the cursor stays put.
type deskOp struct {
	label  func(r *proto.DeskActReq) string
	points int // 0, 1 (At) or 2 (At and To); scroll's At is optional
	check  func(r *proto.DeskActReq) error
	run    func(x deskDo) error
	paint  bool
}

const (
	markHold    = 8 * time.Second // how long a mark stays up by default
	markHoldMax = 120             // seconds
	marksMax    = 20              // marks in one draw
	markTextMax = 200             // runes
)

var markNames = map[string]string{"arrow": "箭头", "circle": "圈", "box": "框", "underline": "下划线", "text": "文字"}

// deskDo is one action on its way: the desktop, the request and the reply.
type deskDo struct {
	dev desk.Dev
	r   *proto.DeskActReq
	out *proto.DeskActReply
}

var deskOps = map[string]deskOp{
	"windows": {
		label: func(*proto.DeskActReq) string { return "" },
		run: func(x deskDo) error {
			ws, err := x.dev.Windows()
			x.out.Windows = ws
			if err == nil && ws == nil {
				x.out.Windows = []proto.DeskWindow{}
			}
			return err
		},
	},
	"layout": {
		label: func(*proto.DeskActReq) string { return "" },
		run: func(x deskDo) error {
			l, err := x.dev.Layout()
			x.out.Layout = &l
			return err
		},
	},
	"move": {
		label:  func(*proto.DeskActReq) string { return "移动" },
		points: 1,
		run:    func(x deskDo) error { return x.dev.Move(*x.r.At) },
	},
	"click": {
		label: func(r *proto.DeskActReq) string {
			if r.Count == 2 {
				return "双击"
			}
			if r.Count == 3 {
				return "三击"
			}
			return map[string]string{"": "点击", "left": "点击", "right": "右键", "middle": "中键"}[r.Button]
		},
		points: 1,
		check: func(r *proto.DeskActReq) error {
			if _, ok := desk.Buttons[r.Button]; !ok {
				return fmt.Errorf("按钮只有 left, right, middle")
			}
			if r.Count < 0 || r.Count > 3 {
				return fmt.Errorf("连击次数 1 到 3")
			}
			return nil
		},
		run: func(x deskDo) error {
			if err := x.dev.Move(*x.r.At); err != nil {
				return err
			}
			time.Sleep(40 * time.Millisecond)
			b := desk.Buttons[x.r.Button]
			for i := 0; i < max(x.r.Count, 1); i++ {
				if err := x.dev.Button(b, true); err != nil {
					return err
				}
				time.Sleep(30 * time.Millisecond)
				if err := x.dev.Button(b, false); err != nil {
					return err
				}
				time.Sleep(60 * time.Millisecond)
			}
			return nil
		},
	},
	"drag": {
		label:  func(*proto.DeskActReq) string { return "拖动" },
		points: 2,
		run: func(x deskDo) error {
			dev, r := x.dev, x.r
			if err := dev.Move(*r.At); err != nil {
				return err
			}
			time.Sleep(40 * time.Millisecond)
			if err := dev.Button(desk.Left, true); err != nil {
				return err
			}
			const steps = 15
			for i := 1; i <= steps; i++ {
				time.Sleep(20 * time.Millisecond)
				f := float64(i) / steps
				p := proto.DeskPoint{X: r.At.X + (r.To.X-r.At.X)*f, Y: r.At.Y + (r.To.Y-r.At.Y)*f}
				if err := dev.Move(p); err != nil {
					dev.Button(desk.Left, false)
					return err
				}
			}
			time.Sleep(60 * time.Millisecond)
			return dev.Button(desk.Left, false)
		},
	},
	"scroll": {
		label: func(*proto.DeskActReq) string { return "滚动" },
		check: func(r *proto.DeskActReq) error {
			if r.DX == 0 && r.DY == 0 {
				return fmt.Errorf("滚动要给格数, 正数向下 / 向右")
			}
			if abs(r.DX) > 50 || abs(r.DY) > 50 {
				return fmt.Errorf("一次最多滚 50 格")
			}
			return nil
		},
		run: func(x deskDo) error {
			if x.r.At != nil {
				if err := x.dev.Move(*x.r.At); err != nil {
					return err
				}
				time.Sleep(40 * time.Millisecond)
			}
			for dx, dy := x.r.DX, x.r.DY; dx != 0 || dy != 0; dx, dy = dx-sign(dx), dy-sign(dy) {
				if err := x.dev.Wheel(sign(dx), sign(dy)); err != nil {
					return err
				}
				time.Sleep(25 * time.Millisecond)
			}
			return nil
		},
	},
	"key": {
		label: func(r *proto.DeskActReq) string { return "按键 " + strings.ToLower(r.Keys) },
		check: func(r *proto.DeskActReq) error { _, err := desk.ParseChord(r.Keys); return err },
		run: func(x deskDo) error {
			c, _ := desk.ParseChord(x.r.Keys)
			return x.dev.Chord(c)
		},
	},
	"type": {
		label: func(r *proto.DeskActReq) string { return fmt.Sprintf("输入 %d 字", utf8.RuneCountInString(r.Text)) },
		check: func(r *proto.DeskActReq) error {
			if r.Text == "" {
				return fmt.Errorf("没有给要输入的文字")
			}
			if len(r.Text) > 64<<10 {
				return fmt.Errorf("一次最多输入 64KB")
			}
			_, err := desk.ParseChord(pasteKey(r))
			return err
		},
		run: func(x deskDo) error {
			c, _ := desk.ParseChord(pasteKey(x.r))
			note, err := x.dev.Paste(x.r.Text, c)
			x.out.Note = note
			return err
		},
	},
	"draw": {
		label: func(r *proto.DeskActReq) string {
			var k []string
			for _, m := range r.Marks {
				k = append(k, markNames[m.Kind])
			}
			return "标注 " + strings.Join(k, " ")
		},
		check: checkMarks,
		paint: true,
		run: func(x deskDo) error {
			hold := markHold
			if x.r.Hold > 0 {
				hold = time.Duration(x.r.Hold * float64(time.Second))
			}
			if err := x.dev.Draw(x.r.Marks, hold); err != nil {
				return err
			}
			x.out.Note = fmt.Sprintf("画了 %d 条标注, %g 秒后淡出; 只是画, 没有点击或输入", len(x.r.Marks), hold.Seconds())
			return nil
		},
	},
	"clear": {
		label: func(*proto.DeskActReq) string { return "清除标注" },
		paint: true,
		run: func(x deskDo) error {
			x.out.Note = fmt.Sprintf("清掉 %d 条标注", x.dev.Clear())
			return nil
		},
	},
	"focus": {
		label: func(*proto.DeskActReq) string { return "切换窗口" },
		check: func(r *proto.DeskActReq) error {
			if strings.TrimSpace(r.Window) == "" {
				return fmt.Errorf("要给窗口 id 或标题里的一段")
			}
			return nil
		},
		run: func(x deskDo) error {
			ws, err := x.dev.Windows()
			if err != nil {
				return err
			}
			w, err := pickWindow(ws, x.r.Window)
			if err != nil {
				return err
			}
			x.out.Windows = []proto.DeskWindow{w}
			return x.dev.Focus(w.ID)
		},
	},
}

func pasteKey(r *proto.DeskActReq) string {
	if r.PasteKey == "" {
		return "ctrl+v"
	}
	return r.PasteKey
}

// pickWindow finds a window by its id, or by the one title that contains q.
func pickWindow(ws []proto.DeskWindow, q string) (proto.DeskWindow, error) {
	var hits []proto.DeskWindow
	for _, w := range ws {
		if w.ID == q {
			return w, nil
		}
		if strings.Contains(strings.ToLower(w.Title), strings.ToLower(q)) {
			hits = append(hits, w)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return proto.DeskWindow{}, fmt.Errorf("没有标题含 %q 的窗口, hxoa desk windows 看列表", q)
	}
	return proto.DeskWindow{}, fmt.Errorf("有 %d 个窗口标题含 %q, 用 id", len(hits), q)
}

func sign(n int) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

func abs(n int) int { return n * sign(n) }

// checkMarks holds each mark to its kind's points, its text and a known color.
func checkMarks(r *proto.DeskActReq) error {
	if len(r.Marks) == 0 {
		return fmt.Errorf("没有给标注")
	}
	if len(r.Marks) > marksMax {
		return fmt.Errorf("一次最多画 %d 条", marksMax)
	}
	if r.Hold < 0 || r.Hold > markHoldMax {
		return fmt.Errorf("停留时间 0 到 %d 秒, 0 是默认的 %g 秒", markHoldMax, markHold.Seconds())
	}
	for _, m := range r.Marks {
		k, ok := proto.DeskMarkKinds[m.Kind]
		if !ok {
			return fmt.Errorf("标注只有 arrow, circle, box, underline, text, 没有 %q", m.Kind)
		}
		if len(m.Pts) != k.Points {
			return fmt.Errorf("%s 要 %d 个点, 给了 %d 个", m.Kind, k.Points, len(m.Pts))
		}
		if k.NeedText && strings.TrimSpace(m.Text) == "" {
			return fmt.Errorf("%s 要给文字", m.Kind)
		}
		if utf8.RuneCountInString(m.Text) > markTextMax {
			return fmt.Errorf("标注文字最多 %d 字", markTextMax)
		}
		if _, ok := proto.DeskMarkColors[m.Color]; !ok {
			return fmt.Errorf("颜色只有 red, blue, green, orange, 没有 %q", m.Color)
		}
	}
	return nil
}
