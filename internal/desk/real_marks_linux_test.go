package desk

import (
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// TestRealMarks draws on a live KDE desktop, only with HXOA_DESK_MARKS=1:
// five marks show up in a shot that keeps them and not in one that hides
// them, and Clear ends the qml process. It needs no uinput and touches no
// input. HXOA_DESK_MARKS_CLICK=1 (a test machine only) also puts a window of
// its own under the marks and clicks its button through them with uinput.
func TestRealMarks(t *testing.T) {
	if os.Getenv("HXOA_DESK_MARKS") != "1" {
		t.Skip("HXOA_DESK_MARKS=1 draws on a live KDE desktop")
	}
	out := os.Getenv("HXOA_DESK_OUT")
	if out == "" {
		out = t.TempDir()
	}
	k, err := newKDE()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Rest()
	l, err := k.Layout()
	if err != nil {
		t.Fatal(err)
	}
	scr := l.Screens[0]
	for _, s := range l.Screens {
		if s.Rect.W*s.Rect.H > scr.Rect.W*scr.Rect.H {
			scr = s
		}
	}
	target := proto.DeskRect{X: scr.Rect.X + scr.Rect.W/2 - 100, Y: scr.Rect.Y + scr.Rect.H/2 - 22, W: 200, H: 44}
	var log lockedLog
	click := os.Getenv("HXOA_DESK_MARKS_CLICK") == "1"
	if click {
		form := startForm(t, k, scr, &log)
		defer func() { form.Process.Kill(); form.Wait() }()
		found, err := k.spectacle()
		if err != nil {
			t.Fatal(err)
		}
		box, ok := magentaBox(found, l.Box)
		if !ok {
			t.Fatal("the test window is not on screen; nothing clicked")
		}
		target = proto.DeskRect{X: box.X + 12, Y: box.Y + 100, W: 336, H: 44}
	}
	T := target
	marks := []proto.DeskMark{
		{Kind: "circle", Pts: []proto.DeskPoint{{X: T.X, Y: T.Y}, {X: T.X + T.W, Y: T.Y + T.H}}},
		{Kind: "arrow", Pts: []proto.DeskPoint{{X: T.X + T.W + 200, Y: T.Y - 140}, {X: T.X + T.W + 16, Y: T.Y + 4}}, Text: "点这个按钮"},
		{Kind: "underline", Pts: []proto.DeskPoint{{X: T.X, Y: T.Y + 150}, {X: T.X + T.W, Y: T.Y + 180}}, Color: "blue", Text: "这里写名字"},
		{Kind: "box", Pts: []proto.DeskPoint{{X: T.X - 260, Y: T.Y + 60}, {X: T.X - 60, Y: T.Y + 110}}, Color: "green"},
		{Kind: "text", Pts: []proto.DeskPoint{{X: T.X - 280, Y: T.Y - 150}}, Text: "先保存, 再关窗口 (hxoa test)", Color: "orange"},
	}
	area := proto.DeskRect{X: T.X - 300, Y: T.Y - 170, W: T.W + 560, H: 400}
	if a, ok := Intersect(area, scr.Rect); ok {
		area = a
	}
	if err := k.Draw(marks, 20*time.Second); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	k.ov.mu.Lock()
	cmd := k.ov.cmd
	k.ov.mu.Unlock()
	if cmd == nil {
		t.Fatal("no overlay process; qml missing or it crashed")
	}
	pid := cmd.Process.Pid
	t.Logf("overlay qml pid %d", pid)

	kept, err := k.Capture(false, true)
	if err != nil {
		t.Fatal(err)
	}
	saveCrop(t, kept, l.Box, area, filepath.Join(out, "marks.png"))
	clean, err := k.Capture(false, false)
	if err != nil {
		t.Fatal(err)
	}
	saveCrop(t, clean, l.Box, area, filepath.Join(out, "clean.png"))
	inked, bare := inkPixels(kept, l.Box, area), inkPixels(clean, l.Box, area)
	t.Logf("mark-colored pixels: %d with marks, %d hidden", inked, bare)
	if inked < 2000 || bare*5 > inked {
		t.Errorf("marks not drawn or not hidden: %d with, %d without", inked, bare)
	}

	if click {
		p := proto.DeskPoint{X: T.X + T.W/2, Y: T.Y + T.H/2}
		if err := k.Move(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(60 * time.Millisecond)
		k.Button(Left, true)
		time.Sleep(30 * time.Millisecond)
		k.Button(Left, false)
		time.Sleep(300 * time.Millisecond)
		k.dropDevices()
		if !strings.Contains(log.String(), "CLICKED") {
			t.Errorf("the click did not pass through the marks: %q", log.String())
		}
	}

	if n := k.Clear(); n != len(marks) {
		t.Errorf("Clear said %d marks", n)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err == nil {
		t.Errorf("overlay pid %d still running after Clear", pid)
	}
}

// startForm opens formQML on scr: a window of the test's own that logs clicks.
func startForm(t *testing.T, k *kde, scr proto.DeskScreen, log *lockedLog) *exec.Cmd {
	t.Helper()
	qml := filepath.Join(k.dir, "form.qml")
	os.WriteFile(qml, []byte(fmt.Sprintf(formQML, scr.Name, 400, 300)), 0o600)
	bin, layer := qmlRuntime()
	if bin == "" || !layer {
		t.Fatal("no qml runtime with layer-shell for the test window")
	}
	form := exec.Command(bin, qml)
	form.Env = append(append([]string{}, k.env...), "QT_FORCE_STDERR_LOGGING=1")
	form.Dir = k.dir
	form.Stderr, form.Stdout = log, log
	form.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := form.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	return form
}

// inkPixels counts pixels in r, logical, that look like one of the mark colors.
func inkPixels(img image.Image, box, r proto.DeskRect) int {
	f := float64(img.Bounds().Dx()) / box.W
	n := 0
	for y := int((r.Y - box.Y) * f); y < int((r.Y-box.Y+r.H)*f); y++ {
		for x := int((r.X - box.X) * f); x < int((r.X-box.X+r.W)*f); x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			R, G, B := int(cr>>8), int(cg>>8), int(cb>>8)
			red := R > 190 && G < 90 && B < 90
			blue := B > 200 && R < 90 && G > 100 && G < 160
			green := G > 130 && R < 80 && B < 100
			orange := R > 210 && G > 110 && G < 170 && B < 40
			if red || blue || green || orange {
				n++
			}
		}
	}
	return n
}
