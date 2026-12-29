package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/desk"
	"github.com/HengXin666/hxoa/internal/proto"
)

// fakeDesk is the user's two-screen desk, recording what it was asked to do.
type fakeDesk struct {
	calls []string
	shown []desk.Overlay
	marks []proto.DeskMark // what Draw got, cleared by Clear
	hold  time.Duration
	shots []string // captures and frames, in order
}

var fakeLayout = desk.LayoutOf([]proto.DeskScreen{
	{Name: "HDMI-A-3", Scale: 1.7, Rect: proto.DeskRect{X: 1707, Y: 0, W: 3840 / 1.7, H: 2160 / 1.7}},
	{Name: "eDP-1", Scale: 1.5, Rect: proto.DeskRect{X: 0, Y: 204, W: 2560 / 1.5, H: 1600 / 1.5}},
})

func (f *fakeDesk) Check() error                      { return nil }
func (f *fakeDesk) Layout() (proto.DeskLayout, error) { return fakeLayout, nil }
func (f *fakeDesk) Capture(pointer, marks bool) (image.Image, error) {
	if marks {
		f.calls = append(f.calls, "shot with marks")
	}
	f.shots = append(f.shots, "capture")
	return image.NewRGBA(image.Rect(0, 0, 7932, 2541)), nil
}
func (f *fakeDesk) Move(p proto.DeskPoint) error {
	f.calls = append(f.calls, "move "+fmtPt(p))
	return nil
}
func (f *fakeDesk) Button(b desk.Button, down bool) error {
	f.calls = append(f.calls, map[bool]string{true: "down", false: "up"}[down])
	return nil
}
func (f *fakeDesk) Wheel(dx, dy int) error { f.calls = append(f.calls, "wheel"); return nil }
func (f *fakeDesk) Chord(c desk.Chord) error {
	f.calls = append(f.calls, "chord")
	return nil
}
func (f *fakeDesk) Paste(text string, c desk.Chord) (string, error) {
	f.calls = append(f.calls, "paste "+text)
	return "pasted", nil
}
func (f *fakeDesk) Windows() ([]proto.DeskWindow, error) {
	return []proto.DeskWindow{{ID: "{a}", Title: "终端 — fish", App: "konsole", PID: 41, Active: true, Rect: proto.DeskRect{X: 1800, Y: 50, W: 1000, H: 700}, Client: proto.DeskRect{X: 1800, Y: 90, W: 1000, H: 660}}, {ID: "{b}", Title: "Firefox", App: "firefox"}}, nil
}
func (f *fakeDesk) Focus(id string) error { f.calls = append(f.calls, "focus "+id); return nil }
func (f *fakeDesk) Show(o desk.Overlay)   { f.shown = append(f.shown, o) }
func (f *fakeDesk) Rest()                 { f.calls = append(f.calls, "rest") }
func (f *fakeDesk) Draw(ms []proto.DeskMark, hold time.Duration) error {
	f.marks, f.hold = append(f.marks, ms...), hold
	return nil
}
func (f *fakeDesk) Clear() int { n := len(f.marks); f.marks = nil; return n }
func (f *fakeDesk) Frame(crop proto.DeskRect, l proto.DeskLayout) {
	f.shots = append(f.shots, fmt.Sprintf("frame %.0f,%.0f %.0fx%.0f", crop.X, crop.Y, crop.W, crop.H))
}

func fmtPt(p proto.DeskPoint) string {
	b, _ := json.Marshal([]int{int(p.X + 0.5), int(p.Y + 0.5)})
	return string(b)
}

func deskServer(t *testing.T, dev desk.Dev) (*Server, *Workspace) {
	t.Helper()
	s, ws := scopeWS(t)
	s.desk.probe = func() (desk.Dev, error) {
		if dev == nil {
			return nil, errors.New("not KDE")
		}
		return dev, nil
	}
	return s, ws
}

func helloDesk(t *testing.T, s *Server, tok *Token) bool {
	t.Helper()
	var h proto.Hello
	_, body, _ := agentCall(t, s, tok, "/v1/hello", "")
	if err := json.Unmarshal([]byte(body), &h); err != nil {
		t.Fatal(body)
	}
	return h.Desk
}

// Without a KDE desktop nothing about desk shows: no Hello field, and the
// routes answer byte for byte what an unknown path answers.
func TestDeskAbsentWithoutKDE(t *testing.T) {
	s, ws := deskServer(t, nil)
	tok := scopedToken(t, s, ws, "a", nil, false)
	if _, body, _ := agentCall(t, s, tok, "/v1/hello", ""); strings.Contains(body, "desk") {
		t.Fatalf("hello mentions desk: %s", body)
	}
	_, unknown, _ := agentCall(t, s, tok, "/v1/nothing-here", `{}`)
	for _, p := range []string{"/v1/desk/shot", "/v1/desk/act"} {
		code, body, _ := agentCall(t, s, tok, p, `{"op":"click","at":{"x":10,"y":300}}`)
		if code != 404 || body != unknown {
			t.Fatalf("%s: %d %s, want the unknown-path answer %s", p, code, body, unknown)
		}
	}
	ro := scopedToken(t, s, ws, "ro", nil, true)
	if code, body, _ := agentCall(t, s, ro, "/v1/desk/act", `{"op":"move"}`); code != 404 || body != unknown {
		t.Fatalf("a read-only token learns nothing either: %d %s", code, body)
	}
}

// With a desktop, only a connection that may run commands gets it.
func TestDeskGateFollowsExec(t *testing.T) {
	s, ws := deskServer(t, &fakeDesk{})
	full := scopedToken(t, s, ws, "full", nil, false)
	if !helloDesk(t, s, full) {
		t.Fatal("a full connection on KDE gets desk")
	}
	for _, tok := range []*Token{scopedToken(t, s, ws, "ro", nil, true), scopedToken(t, s, ws, "docs", []string{"docs"}, false)} {
		if helloDesk(t, s, tok) {
			t.Fatalf("%s: hello offers desk", tok.Label)
		}
		if code, body, _ := agentCall(t, s, tok, "/v1/desk/act", `{"op":"move","at":{"x":10,"y":300}}`); code != 403 || !strings.Contains(body, "denied") {
			t.Fatalf("%s: %d %s", tok.Label, code, body)
		}
	}
	ws.Exec = false
	if helloDesk(t, s, full) {
		t.Fatal("exec off hides desk")
	}
	if code, _, _ := agentCall(t, s, full, "/v1/desk/act", `{"op":"move","at":{"x":10,"y":300}}`); code != 403 {
		t.Fatal("exec off refuses desk", code)
	}
}

func act(t *testing.T, s *Server, tok *Token, body string) (int, proto.DeskActReply, string) {
	t.Helper()
	code, raw, _ := agentCall(t, s, tok, "/v1/desk/act", body)
	var r proto.DeskActReply
	json.Unmarshal([]byte(raw), &r)
	return code, r, raw
}

// A click given in a shot's pixels lands on the logical point the pixel
// shows, the virtual cursor follows with a ripple, and the op log names it.
func TestDeskClickInShot(t *testing.T) {
	dev := &fakeDesk{}
	s, ws := deskServer(t, dev)
	tok := scopedToken(t, s, ws, "a", nil, false)
	code, raw, _ := agentCall(t, s, tok, "/v1/desk/shot", `{"screen":"HDMI-A-3","scale":1}`)
	var sh proto.DeskShot
	if json.Unmarshal([]byte(raw), &sh); code != 200 || sh.ID == "" || sh.W != 2259 || len(sh.JPEG) == 0 || len(sh.Layout.Screens) != 2 {
		t.Fatalf("shot: %d %+v", code, sh.ID)
	}
	code, r, raw2 := act(t, s, tok, `{"op":"click","count":2,"shot":"`+sh.ID+`","at":{"x":510,"y":360}}`)
	if code != 200 || r.At == nil || fmtPt(*r.At) != "[2217,360]" {
		t.Fatalf("click: %d %s", code, raw2)
	}
	if got := strings.Join(dev.calls, ","); got != "move [2217,360],down,up,down,up" {
		t.Fatalf("calls %s", got)
	}
	if len(dev.shown) != 1 || !dev.shown[0].Click || dev.shown[0].Label != "双击" {
		t.Fatalf("overlay %+v", dev.shown)
	}
	logged := false
	for _, e := range s.ops.list() {
		logged = logged || (e.Op == "desk-act" && e.OK && strings.Contains(e.Target, "双击 2217,360"))
	}
	if !logged {
		t.Fatal("the click is not in the op log")
	}
	other := scopedToken(t, s, ws, "b", nil, false)
	if code, _, raw := act(t, s, other, `{"op":"click","shot":"`+sh.ID+`","at":{"x":10,"y":10}}`); code != 400 || !strings.Contains(raw, "没有截图") {
		t.Fatalf("another token's shot: %d %s", code, raw)
	}
}

// The op table refuses bad requests before anything moves.
func TestDeskOpTableChecks(t *testing.T) {
	dev := &fakeDesk{}
	s, ws := deskServer(t, dev)
	tok := scopedToken(t, s, ws, "a", nil, false)
	for _, c := range []struct{ body, want string }{
		{`{"op":"teleport"}`, "没有桌面动作"},
		{`{"op":"click"}`, "要给坐标"},
		{`{"op":"click","at":{"x":100,"y":100}}`, "不在任何屏幕上"},
		{`{"op":"click","button":"side","at":{"x":10,"y":300}}`, "按钮"},
		{`{"op":"drag","at":{"x":10,"y":300}}`, "要给坐标"},
		{`{"op":"scroll"}`, "格数"},
		{`{"op":"key","keys":"hyper+x"}`, "不认识的键"},
		{`{"op":"type"}`, "没有给要输入的文字"},
		{`{"op":"focus","window":"fire"}`, ""},
		{`{"op":"focus","window":"zzz"}`, "没有标题含"},
		{`{"op":"click","shot":"s99","at":{"x":10,"y":300}}`, "没有截图"},
		{`{"op":"scroll","dy":3,"at":{"x":2000,"y":600}}`, ""},
		{`{"op":"type","text":"你好, hxoa","paste_key":"ctrl+shift+v"}`, ""},
	} {
		body, want := c.body, c.want
		code, _, raw := act(t, s, tok, body)
		if want == "" {
			if code != 200 {
				t.Fatalf("%s: %d %s", body, code, raw)
			}
			continue
		}
		if code != 400 || !strings.Contains(raw, want) {
			t.Fatalf("%s: %d %s, want %q", body, code, raw, want)
		}
	}
	if got := strings.Join(dev.calls, ","); got != "focus {b},move [2000,600],wheel,wheel,wheel,paste 你好, hxoa" {
		t.Fatalf("only the good requests ran: %s", got)
	}
	code, r, _ := act(t, s, tok, `{"op":"windows"}`)
	if code != 200 || len(r.Windows) != 2 || !r.Windows[0].Active {
		t.Fatalf("windows %d %+v", code, r)
	}
	code, raw, _ := agentCall(t, s, tok, "/v1/desk/shot", `{"window":true}`)
	var sh proto.DeskShot
	if json.Unmarshal([]byte(raw), &sh); code != 200 || sh.Crop.X != 1800 || sh.Crop.W != 1000 {
		t.Fatalf("active window shot: %d %+v", code, sh.Crop)
	}
}

// A session that ends takes the virtual cursor away.
func TestDeskByeRests(t *testing.T) {
	dev := &fakeDesk{}
	s, ws := deskServer(t, dev)
	tok := scopedToken(t, s, ws, "a", nil, false)
	act(t, s, tok, `{"op":"move","at":{"x":10,"y":300}}`)
	agentCall(t, s, tok, "/v1/bye", `{}`)
	if dev.calls[len(dev.calls)-1] != "rest" {
		t.Fatalf("calls %v", dev.calls)
	}
}

// Real input is the default: no flag, no switch. The virtual cursor names
// each action and follows the pointer, a drag from its start to its end.
func TestDeskRealInputByDefault(t *testing.T) {
	dev := &fakeDesk{}
	s, ws := deskServer(t, dev)
	tok := scopedToken(t, s, ws, "a", nil, false)
	for _, body := range []string{
		`{"op":"click","at":{"x":10,"y":300}}`,
		`{"op":"type","text":"你好 hxoa"}`,
		`{"op":"key","keys":"ctrl+a"}`,
		`{"op":"drag","at":{"x":10,"y":300},"to":{"x":200,"y":400}}`,
	} {
		if code, _, raw := act(t, s, tok, body); code != 200 {
			t.Fatalf("%s: %d %s", body, code, raw)
		}
	}
	calls := strings.Join(dev.calls, ",")
	for _, want := range []string{"move [10,300],down,up", "paste 你好 hxoa", "chord", "move [200,400]"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("calls %s, want %s", calls, want)
		}
	}
	var labels []string
	for _, o := range dev.shown {
		l := o.Label
		if o.At != nil {
			l += " " + fmtPt(*o.At)
		}
		labels = append(labels, l)
	}
	if got := strings.Join(labels, ","); got != "点击 [10,300],输入 7 字,按键 ctrl+a,拖动 [10,300],拖动 [200,400]" {
		t.Fatalf("overlay %s", got)
	}
}
