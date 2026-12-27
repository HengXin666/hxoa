package desk

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// formQML is a throwaway window of the test's own: a layer-shell surface that
// takes no keyboard focus, with one control of each kind AT-SPI acts on.
const formQML = `import QtQuick
import QtQuick.Window
import QtQuick.Controls
import QtQuick.Layouts
import org.kde.layershell 1.0 as LayerShell
Window {
    title: "hxoa-a11y-test"
    width: 360; height: 220; visible: true; color: "#ff00ff"
    Rectangle { anchors.fill: parent; anchors.margins: 4; color: "#2b2b2b" }
    screen: { var l = Qt.application.screens; for (var i = 0; i < l.length; i++) if (l[i].name === %q) return l[i]; return l[0]; }
    LayerShell.Window.layer: LayerShell.Window.LayerTop
    LayerShell.Window.anchors: LayerShell.Window.AnchorTop | LayerShell.Window.AnchorLeft
    LayerShell.Window.margins.left: %d
    LayerShell.Window.margins.top: %d
    LayerShell.Window.exclusionZone: -1
    LayerShell.Window.keyboardInteractivity: LayerShell.Window.KeyboardInteractivityNone
    LayerShell.Window.activateOnShow: false
    LayerShell.Window.scope: "hxoa-a11y-test"
    ColumnLayout {
        anchors.fill: parent; anchors.margins: 12
        Label { text: "hxoa desk AT-SPI 测试窗口"; color: "white" }
        TextField { Accessible.name: "名字"; Layout.fillWidth: true; onTextChanged: console.warn("TEXT", text) }
        Button { text: "提交测试"; Accessible.name: "提交测试"; onClicked: console.warn("CLICKED") }
        ComboBox { model: ["苹果", "香蕉", "橙子"]; Accessible.name: "水果"; onCurrentIndexChanged: console.warn("COMBO", currentText) }
        Slider { from: 0; to: 100; Accessible.name: "音量"; onValueChanged: console.warn("SLIDER", Math.round(value)) }
    }
    Timer { interval: 30000; running: true; onTriggered: Qt.quit() }
}
`

// TestRealKDE runs on the user's live desktop, only with HXOA_DESK_REAL=1.
// It never moves the user's pointer or sends keys: a read-only screenshot, a
// read of the active window's elements, and AT-SPI actions on a window of
// its own that takes no focus, with the virtual cursor shown over it.
func TestRealKDE(t *testing.T) {
	if os.Getenv("HXOA_DESK_REAL") != "1" {
		t.Skip("HXOA_DESK_REAL=1 runs this on a live KDE desktop")
	}
	out := os.Getenv("HXOA_DESK_OUT")
	if out == "" {
		out = t.TempDir()
	}
	dev, err := Probe()
	if err != nil {
		t.Fatal("probe: ", err)
	}
	k := dev.(*kde)
	defer k.Rest()
	l, _ := k.Layout()
	t.Logf("layout %s, box %.0fx%.0f", ScreenNames(l), l.Box.W, l.Box.H)

	start := time.Now()
	img, err := k.Capture(false)
	if err != nil {
		t.Fatal(err)
	}
	jpg, w, h, err := Render(img, l.Box, l.Box, PickScale(l.Box, 0, float64(img.Bounds().Dx())/l.Box.W))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("shot: capture %dx%d, jpeg %dx%d %d KB in %v", img.Bounds().Dx(), img.Bounds().Dy(), w, h, len(jpg)>>10, time.Since(start).Round(time.Millisecond))

	ws, err := k.Windows()
	if err != nil {
		t.Fatal(err)
	}
	active := activeOf(ws)
	turned, err := k.a11yEnable()
	if err != nil {
		t.Fatal(err)
	}
	if turned {
		defer k.run(3*time.Second, nil, lookIn(pathOf(k.env)+":/usr/bin", "busctl"), "--user", "set-property", "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled", "b", "false")
		time.Sleep(1500 * time.Millisecond)
	}
	for _, win := range ws {
		if win.Active {
			start = time.Now()
			nodes, _, _, err := k.Tree(win.PID, win.Title)
			t.Logf("active window (%s): %d elements in %v, err=%v", win.App, len(nodes), time.Since(start).Round(time.Millisecond), err)
		}
	}

	// a throwaway window of our own on the largest screen
	scr := l.Screens[0]
	for _, s := range l.Screens {
		if s.Rect.W*s.Rect.H > scr.Rect.W*scr.Rect.H {
			scr = s
		}
	}
	mx, my := 400.0, 300.0
	qml := filepath.Join(k.dir, "form.qml")
	os.WriteFile(qml, []byte(fmt.Sprintf(formQML, scr.Name, int(mx), int(my))), 0o600)
	defer os.Remove(qml)
	bin := qmlRuntime()
	if bin == "" {
		t.Fatal("no qml runtime with layer-shell")
	}
	var log lockedLog
	form := exec.Command(bin, qml)
	form.Env = append(append([]string{}, k.env...), "QT_FORCE_STDERR_LOGGING=1")
	form.Stderr, form.Stdout = &log, &log
	form.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := form.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { form.Process.Kill(); form.Wait() }()
	var nodes []Node
	for i := 0; i < 20 && len(nodes) < 5; i++ {
		time.Sleep(250 * time.Millisecond)
		nodes, _, _, _ = k.Tree(form.Process.Pid, "hxoa-a11y-test")
	}
	if len(nodes) < 5 {
		t.Fatalf("the test window did not show up on the accessibility bus: %+v", nodes)
	}
	// where the compositor put it: the bounding box of its magenta border
	found, err := k.spectacle()
	if err != nil {
		t.Fatal(err)
	}
	box, ok := magentaBox(found, l.Box)
	if !ok || math.Abs(box.W-360) > 8 || math.Abs(box.H-220) > 8 {
		t.Fatalf("the test window is not on screen as itself (%v %+v); no crop of the user's screen", ok, box)
	}
	origin := proto.DeskPoint{X: box.X, Y: box.Y}
	t.Logf("test window at %.0f,%.0f %.0fx%.0f", box.X, box.Y, box.W, box.H)
	byRole := map[string]Node{}
	for _, n := range nodes {
		if _, ok := byRole[n.Role]; !ok {
			byRole[n.Role] = n
		}
	}
	show := func(n Node, label string, click bool) {
		if n.Rect != nil {
			k.Show(Overlay{At: &proto.DeskPoint{X: origin.X + n.Rect.X + n.Rect.W/2, Y: origin.Y + n.Rect.Y + n.Rect.H/2}, Label: label, Click: click})
		}
	}
	check := func(what, want string, err error) {
		time.Sleep(300 * time.Millisecond)
		ok := err == nil && strings.Contains(log.String(), want)
		t.Logf("AT-SPI %s: ok=%v err=%v", what, ok, err)
		if !ok {
			t.Errorf("%s did not take effect", what)
		}
	}
	field := byRole["text"]
	show(field, "填入 8 字", false)
	n, err := k.ElemDo(field.Path, ElemAct{Op: "set", Text: "你好 hxoa 中文"})
	check("set text", "TEXT 你好 hxoa 中文", err)
	if n.Text != "你好 hxoa 中文" {
		t.Errorf("read back %q", n.Text)
	}
	slider := byRole["slider"]
	show(slider, "设值 42", false)
	_, err = k.ElemDo(slider.Path, ElemAct{Op: "value", Value: 42})
	check("set value", "SLIDER 42", err)
	button, ok := byRole["button"] // "push button" before at-spi2-core 2.52
	if !ok {
		button = byRole["push button"]
	}
	show(button, "按下", true)
	_, err = k.ElemDo(button.Path, ElemAct{Op: "press"})
	check("press", "CLICKED", err)
	time.Sleep(250 * time.Millisecond)
	shot, err := k.spectacle()
	if err != nil {
		t.Fatal(err)
	}
	saveCrop(t, shot, l.Box, box, filepath.Join(out, "overlay.png"))
	_, err = k.ElemDo(byRole["combo box"].Path, ElemAct{Op: "select", Index: 1})
	t.Logf("AT-SPI select on a QML ComboBox: err=%v (known gap: it exposes no Selection)", err)

	if ws2, _ := k.Windows(); activeOf(ws2) != active {
		t.Errorf("the active window changed")
	}
	if k.ptr != nil || k.kbd != nil {
		t.Errorf("a uinput device was made")
	}
	t.Logf("no uinput device made; active window unchanged")
}

// magentaBox is the logical bounding box of the pure magenta pixels.
func magentaBox(img image.Image, desk proto.DeskRect) (proto.DeskRect, bool) {
	b := img.Bounds()
	x0, y0, x1, y1 := b.Max.X, b.Max.Y, -1, -1
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		for x := b.Min.X; x < b.Max.X; x += 2 {
			r, g, bl, _ := img.At(x, y).RGBA()
			if r>>8 > 250 && g>>8 < 5 && bl>>8 > 250 {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
			}
		}
	}
	if x1 < 0 {
		return proto.DeskRect{}, false
	}
	f := float64(b.Dx()) / desk.W
	return proto.DeskRect{X: desk.X + float64(x0-b.Min.X)/f, Y: desk.Y + float64(y0-b.Min.Y)/f, W: float64(x1-x0+2) / f, H: float64(y1-y0+2) / f}, true
}

// lockedLog collects the form's output while the test reads it.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func activeOf(ws []proto.DeskWindow) string {
	for _, w := range ws {
		if w.Active {
			return w.ID
		}
	}
	return ""
}

// spectacle shoots the desktop with the overlay left on, for evidence.
func (k *kde) spectacle() (image.Image, error) {
	f := filepath.Join(k.dir, "real-test.png")
	defer os.Remove(f)
	if _, err := k.run(20*time.Second, nil, k.tool["spectacle"], "-b", "-n", "-f", "-o", f); err != nil {
		return nil, err
	}
	fh, err := os.Open(f)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	return png.Decode(fh)
}

func saveCrop(t *testing.T, img image.Image, box, r proto.DeskRect, path string) {
	f := float64(img.Bounds().Dx()) / box.W
	src := toRGBA(img, image.Rect(int((r.X-box.X)*f), int((r.Y-box.Y)*f), int((r.X-box.X+r.W)*f), int((r.Y-box.Y+r.H)*f)))
	fh, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	png.Encode(fh, src)
	t.Logf("overlay crop saved to %s", path)
}
