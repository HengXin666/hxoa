package server

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/desk"
	"github.com/HengXin666/hxoa/internal/proto"
)

// hxoa desk drives the user's KDE Plasma desktop (internal/desk), by default
// without touching the user's pointer, keyboard or focus: elements are found
// and acted on through AT-SPI, and the virtual cursor only shows where. The
// ops that do take over real input need Real in the request. On any
// other machine the desk routes answer exactly as an unknown path does and
// Hello carries no desk, so nothing about it shows. Where there is a desktop,
// a connection that may not run commands (exec off, read only, limited
// paths, strict) is refused, checked here rather than in scopeGate so that
// the machine check comes first.

// deskState is the desktop this hxoad found, probed lazily and again later:
// hxoad may start before the user's Plasma session does.
type deskState struct {
	mu      sync.Mutex
	dev     desk.Dev
	checked time.Time
	probe   func() (desk.Dev, error) // desk.Probe; tests set a fake

	act   sync.Mutex // one action on the one desktop at a time
	n     int
	shots []deskShot            // newest last, at most deskShotsKept
	elems map[string]*deskElems // by token: the last tree's ids
}

type deskShot struct {
	id, tok string
	shot    desk.Shot
}

const (
	deskShotsKept = 32
	deskNoAgain   = 30 * time.Second // a failed probe is retried after this
	deskRecheck   = 5 * time.Minute  // a found desktop is checked again after this
)

// unknownPath is what the agent API answers for a path it does not serve.
var unknownPath = proto.Error{Error: "hxoad agent API; 用 hxoa 客户端连接", Code: proto.CodeNotFound}

// deskDev is the desktop, nil when this machine has none hxoad can drive.
func (s *Server) deskDev() desk.Dev {
	d := &s.desk
	d.mu.Lock()
	defer d.mu.Unlock()
	wait := deskNoAgain
	if d.dev != nil {
		wait = deskRecheck
	}
	if !d.checked.IsZero() && time.Since(d.checked) < wait {
		return d.dev
	}
	d.checked = time.Now()
	if d.dev != nil {
		if d.dev.Check() != nil {
			d.dev.Rest()
			d.dev = nil
		}
		return d.dev
	}
	probe := d.probe
	if probe == nil {
		probe = desk.Probe
	}
	d.dev, _ = probe()
	return d.dev
}

// deskRefusal says why this connection may not drive the desktop, "" when it may.
func deskRefusal(c *reqCtx) string {
	switch {
	case !c.ws.Exec:
		return "这个工作区没有开启命令执行, 桌面操作也关着"
	case c.ro:
		return "这个连接是只读的, 不能操作桌面"
	case c.limited:
		return "这个连接只开放了部分目录, 不能操作桌面"
	case c.strict:
		return "严格模式下不能操作桌面"
	}
	return ""
}

// deskRest takes the virtual cursor away when a session ends.
func (s *Server) deskRest() {
	s.desk.mu.Lock()
	dev := s.desk.dev
	s.desk.mu.Unlock()
	if dev != nil {
		dev.Rest()
	}
}

// deskOn is Hello's desk: the machine has a desktop and this connection may drive it.
func (s *Server) deskOn(c *reqCtx) bool { return deskRefusal(c) == "" && s.deskDev() != nil }

// deskGate is the desktop for a desk request, or the error to answer with.
func (s *Server) deskGate(w http.ResponseWriter, r *http.Request, c *reqCtx) (desk.Dev, error) {
	dev := s.deskDev()
	if dev == nil {
		return nil, errf(unknownPath.Code, unknownPath.Error)
	}
	if why := deskRefusal(c); why != "" {
		return nil, errf(proto.CodeDenied, why)
	}
	if r.Method != http.MethodPost {
		return nil, errf(proto.CodeBadRequest, "用 POST")
	}
	if c.mw != nil {
		c.mw.streamed() // pixels and coordinates, nothing to desensitize
	}
	return dev, nil
}

func (s *Server) deskShot(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	dev, err := s.deskGate(w, r, c)
	if err != nil {
		return "", err
	}
	var req proto.DeskShotReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	d := &s.desk
	d.act.Lock()
	defer d.act.Unlock()
	l, err := dev.Layout()
	if err != nil {
		return "", errf(proto.CodeBadRequest, err.Error())
	}
	crop, err := shotCrop(dev, l, &req)
	if err != nil {
		return "", err
	}
	img, err := dev.Capture(req.Pointer)
	if err != nil {
		return "", errf(proto.CodeBadRequest, "截图失败: "+err.Error())
	}
	full := float64(img.Bounds().Dx()) / l.Box.W
	scale := desk.PickScale(crop, req.Scale, full)
	jpg, iw, ih, err := desk.Render(img, l.Box, crop, scale)
	if err != nil {
		return "", errf(proto.CodeBadRequest, err.Error())
	}
	id := d.remember(c.tok.ID, desk.Shot{Crop: crop, Scale: scale})
	writeJSON(w, 200, proto.DeskShot{OK: true, ID: id, JPEG: jpg, W: iw, H: ih, Crop: crop, Scale: scale, Layout: l})
	return fmt.Sprintf("shot %s %dx%d", id, iw, ih), nil
}

// shotCrop is the logical rectangle a shot request asks for.
func shotCrop(dev desk.Dev, l proto.DeskLayout, req *proto.DeskShotReq) (proto.DeskRect, error) {
	crop := l.Box
	switch {
	case req.Window:
		ws, err := dev.Windows()
		if err != nil {
			return crop, errf(proto.CodeBadRequest, err.Error())
		}
		found := false
		for _, w := range ws {
			if w.Active {
				crop, found = w.Rect, true
			}
		}
		if !found {
			return crop, errf(proto.CodeBadRequest, "现在没有活动窗口")
		}
	case req.Screen != "":
		sc, err := desk.PickScreen(l, req.Screen)
		if err != nil {
			return crop, errf(proto.CodeBadRequest, err.Error())
		}
		crop = sc.Rect
	}
	if req.Region != nil {
		crop = *req.Region
	}
	out, ok := desk.Intersect(crop, l.Box)
	if !ok {
		return crop, errf(proto.CodeBadRequest, "截图区域不在桌面上")
	}
	return out, nil
}

func (d *deskState) remember(tok string, sh desk.Shot) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.n++
	id := fmt.Sprintf("s%d", d.n)
	d.shots = append(d.shots, deskShot{id: id, tok: tok, shot: sh})
	if len(d.shots) > deskShotsKept {
		d.shots = d.shots[len(d.shots)-deskShotsKept:]
	}
	return id
}

// elemsOf is the element ids a token's last tree gave out.
func (d *deskState) elemsOf(tok string) *deskElems {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.elems == nil {
		d.elems = map[string]*deskElems{}
	}
	if d.elems[tok] == nil {
		d.elems[tok] = &deskElems{}
	}
	return d.elems[tok]
}

func (d *deskState) shot(tok, id string) (desk.Shot, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.shots {
		if s.id == id && s.tok == tok {
			return s.shot, true
		}
	}
	return desk.Shot{}, false
}

// deskOp is one action: what the virtual cursor and the activity feed call
// it, which points it takes, whether it takes over the user's input, and how
// it runs. check sees the request before anything moves.
type deskOp struct {
	label  func(r *proto.DeskActReq) string
	points int  // 0, 1 (At) or 2 (At and To); scroll's At is optional
	real   bool // uses the user's real pointer, keyboard or focus: only with Real
	check  func(r *proto.DeskActReq) error
	run    func(x deskDo) error
}

// deskDo is one action on its way: the desktop, the request, the reply, and
// the elements the token's last tree named.
type deskDo struct {
	dev   desk.Dev
	r     *proto.DeskActReq
	out   *proto.DeskActReply
	elems *deskElems
}

var deskOps = map[string]deskOp{
	"tree": {
		label: func(*proto.DeskActReq) string { return "" },
		run:   func(x deskDo) error { return deskTree(x, "") },
	},
	"find": {
		label: func(*proto.DeskActReq) string { return "" },
		check: func(r *proto.DeskActReq) error {
			if strings.TrimSpace(r.Query) == "" {
				return fmt.Errorf("要给名字, 角色或文字里的一段")
			}
			return nil
		},
		run: func(x deskDo) error { return deskTree(x, x.r.Query) },
	},
	"elem": {
		label: func(r *proto.DeskActReq) string {
			l := desk.ElemOps[r.Action]
			if r.Action == "set" {
				l += fmt.Sprintf(" %d 字", utf8.RuneCountInString(r.Text))
			}
			return l
		},
		check: func(r *proto.DeskActReq) error {
			if r.Elem == "" {
				return fmt.Errorf("要给元素 id (desk tree 里的 e12) 或路径")
			}
			if _, ok := desk.ElemOps[r.Action]; !ok {
				return fmt.Errorf("元素动作只有 press, set, select, value, scroll")
			}
			return nil
		},
		run: deskElem,
	},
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
		points: 1, real: true,
		run: func(x deskDo) error { return x.dev.Move(*x.r.At) },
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
		points: 1, real: true,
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
		points: 2, real: true,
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
		real:  true,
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
		real:  true,
		check: func(r *proto.DeskActReq) error { _, err := desk.ParseChord(r.Keys); return err },
		run: func(x deskDo) error {
			c, _ := desk.ParseChord(x.r.Keys)
			return x.dev.Chord(c)
		},
	},
	"type": {
		label: func(r *proto.DeskActReq) string { return fmt.Sprintf("输入 %d 字", utf8.RuneCountInString(r.Text)) },
		real:  true,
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
	"focus": {
		label: func(*proto.DeskActReq) string { return "切换窗口" },
		real:  true,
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

// deskElems are the elements of a token's last tree, by id.
type deskElems struct {
	byID map[string]deskElemRef
}

// deskElemRef is where an element is: its path, and the client origin of its
// window to turn the helper's window-relative rects into desktop ones.
type deskElemRef struct {
	path   string
	origin proto.DeskPoint
	rect   *proto.DeskRect
}

// deskTree reads the window's elements; query keeps those whose name, role
// or text contains it, and the ids name only what was returned.
func deskTree(x deskDo, query string) error {
	ws, err := x.dev.Windows()
	if err != nil {
		return err
	}
	var w proto.DeskWindow
	if x.r.Window == "" {
		found := false
		for _, c := range ws {
			if c.Active {
				w, found = c, true
			}
		}
		if !found {
			return fmt.Errorf("现在没有活动窗口, 用 --window 指定")
		}
	} else if w, err = pickWindow(ws, x.r.Window); err != nil {
		return err
	}
	if w.PID == 0 {
		return fmt.Errorf("KWin 没给出窗口 %s 的进程", w.ID)
	}
	nodes, more, note, err := x.dev.Tree(w.PID, w.Title)
	if err != nil {
		return err
	}
	origin := proto.DeskPoint{X: w.Client.X, Y: w.Client.Y}
	q := strings.ToLower(query)
	x.elems.byID = map[string]deskElemRef{}
	x.out.Elems = []proto.DeskElem{}
	for _, n := range nodes {
		if q != "" && !strings.Contains(strings.ToLower(n.Name+"\n"+n.Role+"\n"+n.Text), q) {
			continue
		}
		e := deskElemOf(n, origin)
		e.ID = fmt.Sprintf("e%d", len(x.out.Elems)+1)
		x.elems.byID[e.ID] = deskElemRef{path: n.Path, origin: origin, rect: e.Rect}
		x.out.Elems = append(x.out.Elems, e)
	}
	x.out.Window, x.out.More, x.out.Note = &w, more, note
	return nil
}

func deskElemOf(n desk.Node, origin proto.DeskPoint) proto.DeskElem {
	e := proto.DeskElem{Path: n.Path, Role: n.Role, Name: n.Name, States: n.States, Can: n.Can, Text: n.Text, Value: n.Value, Depth: n.Depth}
	if n.Rect != nil && n.Rect.W > 0 && n.Rect.H > 0 {
		e.Rect = &proto.DeskRect{X: origin.X + n.Rect.X, Y: origin.Y + n.Rect.Y, W: n.Rect.W, H: n.Rect.H}
	}
	return e
}

// deskElemPath is an element reference resolved: an id from the last tree,
// or a path given as is (then its desktop rect is unknown).
func deskElemPath(elems *deskElems, ref string) (deskElemRef, error) {
	if e, ok := elems.byID[ref]; ok {
		return e, nil
	}
	if strings.Contains(ref, ":") {
		return deskElemRef{path: ref}, nil
	}
	return deskElemRef{}, fmt.Errorf("没有元素 %s (只认最近一次 desk tree / find 给的 id), 或写路径 pid:frame/i/j", ref)
}

func deskElem(x deskDo) error {
	ref, err := deskElemPath(x.elems, x.r.Elem)
	if err != nil {
		return err
	}
	n, err := x.dev.ElemDo(ref.path, desk.ElemAct{Op: x.r.Action, Text: x.r.Text, Index: x.r.Index, Value: x.r.Value})
	if err != nil {
		return err
	}
	e := deskElemOf(n, ref.origin)
	if ref.rect == nil {
		e.Rect = nil
	}
	e.ID = x.r.Elem
	x.out.Elems = []proto.DeskElem{e}
	return nil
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

func (s *Server) deskAct(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
	dev, err := s.deskGate(w, r, c)
	if err != nil {
		return "", err
	}
	var req proto.DeskActReq
	if err := decodeJSON(r, &req); err != nil {
		return "", err
	}
	op, ok := deskOps[req.Op]
	if !ok {
		return req.Op, errf(proto.CodeBadRequest, "没有桌面动作 "+req.Op)
	}
	if op.real && !req.Real {
		return req.Op, errf(proto.CodeDenied, req.Op+" 会占用用户的鼠标和键盘焦点 (用户可能正在用电脑); 先用 desk tree / find / elem 经无障碍接口操作, 用户同意后才加 --real-input")
	}
	if err := s.deskPoints(dev, c, &req, op.points); err != nil {
		return req.Op, err
	}
	if op.check != nil {
		if err := op.check(&req); err != nil {
			return req.Op, errf(proto.CodeBadRequest, err.Error())
		}
	}
	d := &s.desk
	d.act.Lock()
	defer d.act.Unlock()
	elems := d.elemsOf(c.tok.ID)
	label := op.label(&req)
	if label != "" {
		at := req.At
		if req.To != nil {
			at = req.To
		}
		if ref, err := deskElemPath(elems, req.Elem); req.Op == "elem" && err == nil && ref.rect != nil {
			at = &proto.DeskPoint{X: ref.rect.X + ref.rect.W/2, Y: ref.rect.Y + ref.rect.H/2}
		}
		dev.Show(desk.Overlay{At: at, Label: label, Click: req.Op == "click" || req.Action == "press"})
	}
	out := proto.DeskActReply{OK: true}
	if err := op.run(deskDo{dev: dev, r: &req, out: &out, elems: elems}); err != nil {
		return deskTarget(&req, label), errf(proto.CodeBadRequest, err.Error())
	}
	if req.To != nil {
		out.At = req.To
	} else if req.At != nil {
		out.At = req.At
	}
	writeJSON(w, 200, out)
	return deskTarget(&req, label), nil
}

// deskPoints maps At and To from shot pixels to logical points and holds
// them to the screens.
func (s *Server) deskPoints(dev desk.Dev, c *reqCtx, req *proto.DeskActReq, need int) error {
	pts := []**proto.DeskPoint{&req.At, &req.To}
	for i, p := range pts {
		if i < need && *p == nil {
			return errf(proto.CodeBadRequest, req.Op+" 要给坐标")
		}
		if i >= need && !(i == 0 && req.Op == "scroll") {
			*p = nil
		}
	}
	if req.At == nil && req.To == nil {
		return nil
	}
	if req.Shot != "" {
		sh, ok := s.desk.shot(c.tok.ID, req.Shot)
		if !ok {
			return errf(proto.CodeBadRequest, "没有截图 "+req.Shot+" (只记最近 32 张), 先 hxoa desk shot")
		}
		for _, p := range pts {
			if *p == nil {
				continue
			}
			if !sh.Inside(**p) {
				return errf(proto.CodeBadRequest, fmt.Sprintf("%.0f,%.0f 不在截图 %s 上", (*p).X, (*p).Y, req.Shot))
			}
			l := sh.Logical(**p)
			*p = &l
		}
	}
	l, err := dev.Layout()
	if err != nil {
		return errf(proto.CodeBadRequest, err.Error())
	}
	for _, p := range pts {
		if *p != nil && desk.ScreenAt(l, **p) == "" {
			return errf(proto.CodeBadRequest, fmt.Sprintf("%.0f,%.0f 不在任何屏幕上 (%s)", (*p).X, (*p).Y, deskScreens(l)))
		}
	}
	return nil
}

func deskScreens(l proto.DeskLayout) string {
	var b []string
	for _, s := range l.Screens {
		r := s.Rect
		b = append(b, fmt.Sprintf("%s %.0f,%.0f %.0fx%.0f", s.Name, r.X, r.Y, r.W, r.H))
	}
	return strings.Join(b, "; ")
}

// deskTarget is the action as the op log and the activity feed show it.
func deskTarget(r *proto.DeskActReq, label string) string {
	t := r.Op
	if label != "" {
		t = label
	}
	if r.At != nil {
		t += fmt.Sprintf(" %.0f,%.0f", r.At.X, r.At.Y)
	}
	if r.To != nil {
		t += fmt.Sprintf(" -> %.0f,%.0f", r.To.X, r.To.Y)
	}
	if r.Shot != "" {
		t += " (按 " + r.Shot + ")"
	}
	if r.Elem != "" {
		t += " " + r.Elem
	}
	if r.Real {
		t += " [真实输入]"
	}
	return t
}
