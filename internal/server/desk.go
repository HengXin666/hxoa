package server

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/desk"
	"github.com/HengXin666/hxoa/internal/proto"
)

// hxoa desk drives the user's KDE Plasma desktop (internal/desk) with a real
// pointer and keyboard of hxoad's own, and the virtual cursor shows the user
// each action as it happens; draw only paints marks that point the user at
// things, touching no input. On any other machine the desk routes answer exactly as an unknown path does and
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
	shots []deskShot // newest last, at most deskShotsKept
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
	img, err := dev.Capture(req.Pointer, req.Marks)
	if err != nil {
		return "", errf(proto.CodeBadRequest, "截图失败: "+err.Error())
	}
	if !req.NoFrame {
		dev.Frame(crop, l) // after the capture, so the outline is never in it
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
	if req.Op != "draw" {
		req.Marks = nil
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
	label := op.label(&req)
	if label != "" && !op.paint {
		// the cursor goes where the pointer goes: a drag shows its start, then its end
		dev.Show(desk.Overlay{At: req.At, Label: label, Click: req.Op == "click"})
	}
	out := proto.DeskActReply{OK: true}
	if err := op.run(deskDo{dev: dev, r: &req, out: &out}); err != nil {
		return deskTarget(&req, label), errf(proto.CodeBadRequest, err.Error())
	}
	if label != "" && !op.paint && req.To != nil {
		dev.Show(desk.Overlay{At: req.To, Label: label})
	}
	if req.To != nil {
		out.At = req.To
	} else if req.At != nil {
		out.At = req.At
	}
	writeJSON(w, 200, out)
	return deskTarget(&req, label), nil
}

// deskPoints maps At, To and the marks' points from shot pixels to logical
// points and holds them to the screens.
func (s *Server) deskPoints(dev desk.Dev, c *reqCtx, req *proto.DeskActReq, need int) error {
	for i, p := range []**proto.DeskPoint{&req.At, &req.To} {
		if i < need && *p == nil {
			return errf(proto.CodeBadRequest, req.Op+" 要给坐标")
		}
		if i >= need && !(i == 0 && req.Op == "scroll") {
			*p = nil
		}
	}
	var pts []*proto.DeskPoint
	for _, p := range []*proto.DeskPoint{req.At, req.To} {
		if p != nil {
			pts = append(pts, p)
		}
	}
	for i := range req.Marks {
		for j := range req.Marks[i].Pts {
			pts = append(pts, &req.Marks[i].Pts[j])
		}
	}
	if len(pts) == 0 {
		return nil
	}
	if req.Shot != "" {
		sh, ok := s.desk.shot(c.tok.ID, req.Shot)
		if !ok {
			return errf(proto.CodeBadRequest, "没有截图 "+req.Shot+" (只记最近 32 张), 先 hxoa desk shot")
		}
		for _, p := range pts {
			if !sh.Inside(*p) {
				return errf(proto.CodeBadRequest, fmt.Sprintf("%.0f,%.0f 不在截图 %s 上", p.X, p.Y, req.Shot))
			}
			*p = sh.Logical(*p)
		}
	}
	l, err := dev.Layout()
	if err != nil {
		return errf(proto.CodeBadRequest, err.Error())
	}
	for _, p := range pts {
		if desk.ScreenAt(l, *p) == "" {
			return errf(proto.CodeBadRequest, fmt.Sprintf("%.0f,%.0f 不在任何屏幕上 (%s)", p.X, p.Y, deskScreens(l)))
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
	for _, m := range r.Marks {
		if len(m.Pts) > 0 {
			t += fmt.Sprintf(" %s %.0f,%.0f", m.Kind, m.Pts[0].X, m.Pts[0].Y)
		}
	}
	if r.Shot != "" {
		t += " (按 " + r.Shot + ")"
	}
	return t
}
