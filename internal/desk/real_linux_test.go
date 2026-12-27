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

// formQML is a throwaway window of the test's own: a layer-shell surface at a
// known place that takes keyboard focus only when clicked, with a text field
// and a button that log what they get.
const formQML = `import QtQuick
import QtQuick.Window
import QtQuick.Controls
import org.kde.layershell 1.0 as LayerShell
Window {
    title: "hxoa-desk-test"
    width: 360; height: 160; visible: true; color: "#ff00ff"
    Rectangle { anchors.fill: parent; anchors.margins: 4; color: "#2b2b2b" }
    screen: { var l = Qt.application.screens; for (var i = 0; i < l.length; i++) if (l[i].name === %q) return l[i]; return l[0]; }
    LayerShell.Window.layer: LayerShell.Window.LayerTop
    LayerShell.Window.anchors: LayerShell.Window.AnchorTop | LayerShell.Window.AnchorLeft
    LayerShell.Window.margins.left: %d
    LayerShell.Window.margins.top: %d
    LayerShell.Window.exclusionZone: -1
    LayerShell.Window.keyboardInteractivity: LayerShell.Window.KeyboardInteractivityOnDemand
    LayerShell.Window.activateOnShow: false
    LayerShell.Window.scope: "hxoa-desk-test"
    onActiveChanged: console.warn("ACTIVE", active)
    Label { x: 12; y: 10; text: "hxoa desk 测试窗口"; color: "white" }
    TextField { x: 12; y: 40; width: 336; height: 40; focus: true; onTextChanged: console.warn("TEXT", text) }
    Button { x: 12; y: 100; width: 336; height: 44; text: "测试按钮"; onClicked: console.warn("CLICKED") }
    Timer { interval: 20000; running: true; onTriggered: Qt.quit() }
}
`

// TestRealKDE runs on the user's live desktop, only with HXOA_DESK_REAL=1,
// and takes a few seconds: absolute moves on every screen checked against
// KWin's cursorPos with the virtual cursor following, then a click and a
// paste into a window of its own, which it closes. The pointer and the
// clipboard are put back.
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
	defer k.dropDevices()
	defer k.Rest()
	for _, kv := range k.env[:3] {
		t.Logf("env %s", kv)
	}
	l, _ := k.Layout()
	t.Logf("layout %s, box %.0fx%.0f", ScreenNames(l), l.Box.W, l.Box.H)
	clipBefore, err := k.clipSave()
	if err != nil {
		t.Fatal(err)
	}
	home, err := k.cursor()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { k.Move(home) }()
	ws, _ := k.Windows()
	active := activeOf(ws)

	worst := 0.0
	for _, s := range l.Screens {
		r := s.Rect
		for _, p := range []proto.DeskPoint{{X: r.X + r.W/2, Y: r.Y + r.H/2}, {X: r.X + 8, Y: r.Y + 8}, {X: r.X + r.W - 9, Y: r.Y + r.H - 9}} {
			k.Show(Overlay{At: &p, Label: "移动"})
			if err := k.Move(p); err != nil {
				t.Fatal(err)
			}
			time.Sleep(60 * time.Millisecond)
			got, err := k.cursor()
			if err != nil {
				t.Fatal(err)
			}
			d := math.Max(math.Abs(got.X-math.Floor(p.X)), math.Abs(got.Y-math.Floor(p.Y)))
			worst = math.Max(worst, d)
			t.Logf("move %s %.1f,%.1f -> KWin %.1f,%.1f (off %.1f)", s.Name, p.X, p.Y, got.X, got.Y, d)
		}
	}
	if worst > 1 {
		t.Errorf("absolute move off by %.1f px", worst)
	}

	// a throwaway window of our own on the largest screen
	scr := l.Screens[0]
	for _, s := range l.Screens {
		if s.Rect.W*s.Rect.H > scr.Rect.W*scr.Rect.H {
			scr = s
		}
	}
	mx, my := 400, 300
	qml := filepath.Join(k.dir, "form.qml")
	os.WriteFile(qml, []byte(fmt.Sprintf(formQML, scr.Name, mx, my)), 0o600)
	defer os.Remove(qml)
	bin, layer := qmlRuntime()
	if bin == "" || !layer {
		t.Fatal("no qml runtime with layer-shell for the test window")
	}
	var log lockedLog
	form := exec.Command(bin, qml)
	form.Env = append(append([]string{}, k.env...), "QT_FORCE_STDERR_LOGGING=1")
	form.Dir = k.dir
	form.Stderr, form.Stdout = &log, &log
	form.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := form.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { form.Process.Kill(); form.Wait() }()
	time.Sleep(1200 * time.Millisecond)
	// where the compositor put it: the bounding box of its magenta border;
	// nothing is clicked unless it is there as itself
	found, err := k.spectacle()
	if err != nil {
		t.Fatal(err)
	}
	box, ok := magentaBox(found, l.Box)
	if !ok || math.Abs(box.W-360) > 8 || math.Abs(box.H-160) > 8 {
		t.Fatalf("the test window is not on screen as itself (%v %+v); nothing clicked", ok, box)
	}
	t.Logf("test window at %.0f,%.0f %.0fx%.0f", box.X, box.Y, box.W, box.H)
	click := func(p proto.DeskPoint, label string) {
		k.Show(Overlay{At: &p, Label: label, Click: true})
		if err := k.Move(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(40 * time.Millisecond)
		k.Button(Left, true)
		time.Sleep(30 * time.Millisecond)
		k.Button(Left, false)
		time.Sleep(250 * time.Millisecond)
	}
	field := proto.DeskPoint{X: box.X + box.W/2, Y: box.Y + 60}
	button := proto.DeskPoint{X: box.X + box.W/2, Y: box.Y + 122}
	click(field, "点击")
	// a paste goes wherever the keyboard focus is: only into our own window
	if !strings.Contains(log.String(), "ACTIVE true") {
		t.Fatalf("the test window did not take the keyboard on click; nothing typed: %q", log.String())
	}
	text := "你好 hxoa 中文"
	k.Show(Overlay{Label: fmt.Sprintf("输入 %d 字", len([]rune(text)))})
	paste, _ := ParseChord("ctrl+v")
	note, err := k.Paste(text, paste)
	time.Sleep(300 * time.Millisecond)
	if err != nil || !strings.Contains(log.String(), "TEXT "+text) {
		t.Errorf("paste: %v %q", err, log.String())
	}
	t.Logf("paste: %s", note)
	click(button, "点击")
	if !strings.Contains(log.String(), "CLICKED") {
		t.Errorf("click did not reach the button: %q", log.String())
	}
	shot, err := k.spectacle()
	if err == nil {
		saveCrop(t, shot, l.Box, proto.DeskRect{X: box.X - 20, Y: box.Y - 20, W: box.W + 160, H: box.H + 60}, filepath.Join(out, "overlay.png"))
	}
	form.Process.Kill()
	form.Wait()
	time.Sleep(300 * time.Millisecond)

	clipAfter, err := k.clipSave()
	if err != nil || !sameClip(clipBefore, clipAfter) {
		t.Errorf("clipboard not restored: %v", err)
	}
	if ws2, _ := k.Windows(); activeOf(ws2) != active {
		t.Errorf("the active window changed")
	}
	t.Logf("worst move error %.1f px; clipboard restored; active window unchanged", worst)
}

func sameClip(a, b *clip) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.typ == b.typ && string(a.data) == string(b.data) && a.types == b.types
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
