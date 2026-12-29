package desk

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

//go:embed overlay.qml
var overlayQML []byte

// overlay runs the virtual cursor and the drawn marks: the qml runtime of
// qt6-declarative, with layer-shell-qt when it is there (both come with
// Plasma 6), so it adds no dependency. Without layer-shell it is a plain
// frameless window that takes no input. It starts on the first action or
// mark; the cursor fades by itself after a few idle seconds and each mark at
// its own time; it quits after overlayIdle with nothing up, on Clear or on Rest.
type overlay struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	state  overlayState
	timer  *time.Timer
	failed bool // no qml runtime; desk works without the cursor
	path   string
	marks  int // the last mark id
	frames int // the last frame id
}

type overlayState struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Label  string  `json:"label"`
	Clicks int     `json:"clicks"`
	At     int64   `json:"at"`
	Hide   bool    `json:"hide,omitempty"`
	Quit   bool    `json:"quit,omitempty"`
	// HideMarks hides the marks for a screenshot; Marks are the ones up, oldest first.
	HideMarks bool        `json:"hide_marks,omitempty"`
	Marks     []markState `json:"marks"`
	// Frame is the area the last shot looked at; a new id plays it once.
	Frame *frameState `json:"frame,omitempty"`
}

type frameState struct {
	ID     int          `json:"id"`
	At     int64        `json:"at"`
	Pieces []FramePiece `json:"pieces"`
}

// markState is one mark as the overlay draws it: its id seeds the wobble so
// a redraw looks the same, Color is what to paint, Until is unix ms.
type markState struct {
	ID    int               `json:"id"`
	Kind  string            `json:"kind"`
	Pts   []proto.DeskPoint `json:"pts"`
	Text  string            `json:"text,omitempty"`
	Color string            `json:"color"`
	Until int64             `json:"until"`
}

const (
	frameShown  = 2 * time.Second // a frame older than this is not played again
	overlayIdle = 2 * time.Minute
	maxMarks    = 20 // a draw past this drops the oldest
)

var qmlDirs = []string{"/usr/lib/qt6/qml", "/usr/lib64/qt6/qml", "/usr/lib/x86_64-linux-gnu/qt6/qml", "/usr/lib/aarch64-linux-gnu/qt6/qml"}

// qmlRuntime finds the Qt 6 qml tool and whether the layer-shell module is installed.
func qmlRuntime() (bin string, layer bool) {
	for _, p := range []string{"/usr/lib/qt6/bin/qml", "/usr/lib64/qt6/bin/qml", "/usr/lib/x86_64-linux-gnu/qt6/bin/qml", "/usr/lib/aarch64-linux-gnu/qt6/bin/qml"} {
		if _, err := os.Stat(p); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		bin = lookIn(os.Getenv("PATH")+":/usr/bin", "qml6")
	}
	if bin == "" {
		return "", false
	}
	for _, d := range qmlDirs {
		if _, err := os.Stat(filepath.Join(d, "org/kde/layershell/qmldir")); err == nil {
			return bin, true
		}
	}
	return bin, false
}

// overlaySource is the overlay's QML; without layer-shell its lines are
// dropped and the window flags alone keep it click-through and unfocused.
func overlaySource(layer bool) []byte {
	if layer {
		return overlayQML
	}
	var out []string
	for _, l := range strings.Split(string(overlayQML), "\n") {
		if !strings.Contains(l, "LayerShell") && !strings.Contains(l, "org.kde.layershell") {
			out = append(out, l)
		}
	}
	return []byte(strings.Join(out, "\n"))
}

func (o *overlay) show(k *kde, v Overlay) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if v.At != nil {
		o.state.X, o.state.Y = v.At.X, v.At.Y
	} else if o.state.At == 0 {
		o.state.X, o.state.Y = -100, -100 // nowhere to point yet
	}
	o.state.Label, o.state.At, o.state.Hide = v.Label, time.Now().UnixMilli(), false
	if v.Click {
		o.state.Clicks++
	}
	o.publish(k)
}

func (o *overlay) draw(k *kde, ms []proto.DeskMark, hold time.Duration) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.add(ms, hold)
	o.publish(k)
	if o.failed {
		o.state.Marks = nil
		return errors.New("画不了标注: 没有 Qt 6 的 qml 运行时 (qt6-declarative), 或它起不来")
	}
	return nil
}

func (o *overlay) add(ms []proto.DeskMark, hold time.Duration) {
	until := time.Now().Add(hold).UnixMilli()
	for _, m := range ms {
		o.marks++
		o.state.Marks = append(o.state.Marks, markState{ID: o.marks, Kind: m.Kind, Pts: m.Pts, Text: m.Text, Color: proto.DeskMarkColors[m.Color], Until: until})
	}
	o.state.HideMarks = false
}

// frame plays the outline of a shot's area once.
func (o *overlay) frame(k *kde, ps []FramePiece) {
	if len(ps) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.frames++
	o.state.Frame = &frameState{ID: o.frames, At: time.Now().UnixMilli(), Pieces: ps}
	o.publish(k)
}

// clear takes every mark away by quitting the overlay; the next action or
// draw starts it again. It says how many marks were still up.
func (o *overlay) clear() int {
	o.mu.Lock()
	n := len(o.live())
	o.mu.Unlock()
	o.stop()
	return n
}

// publish writes the state, starting the overlay if it is not up, and keeps
// it up for overlayIdle or until the last mark has faded.
func (o *overlay) publish(k *kde) {
	if o.failed {
		return
	}
	o.path = filepath.Join(k.dir, "overlay.json")
	o.write()
	if o.cmd == nil {
		o.start(k)
	}
	keep := overlayIdle
	for _, m := range o.state.Marks {
		keep = max(keep, time.Until(time.UnixMilli(m.Until))+5*time.Second)
	}
	if o.timer == nil {
		o.timer = time.AfterFunc(keep, o.stop)
	} else {
		o.timer.Reset(keep)
	}
}

// live is the marks that have not faded, at most maxMarks of the newest.
func (o *overlay) live() []markState {
	now := time.Now().UnixMilli()
	var out []markState
	for _, m := range o.state.Marks {
		if m.Until > now {
			out = append(out, m)
		}
	}
	if len(out) > maxMarks {
		out = out[len(out)-maxMarks:]
	}
	return out
}

// hide takes the cursor and the frame, and the marks unless keepMarks, off
// screen for a screenshot and puts them back.
func (o *overlay) hide(on, keepMarks bool) {
	o.mu.Lock()
	if o.cmd == nil {
		o.mu.Unlock()
		return
	}
	o.state.Hide = on
	o.state.HideMarks = on && !keepMarks
	o.write()
	o.mu.Unlock()
	if on {
		time.Sleep(150 * time.Millisecond) // a poll and a frame
	}
}

// write replaces the state file in one rename so a poll never reads half.
func (o *overlay) write() {
	o.state.Marks = o.live()
	if f := o.state.Frame; f != nil && time.Since(time.UnixMilli(f.At)) > frameShown {
		o.state.Frame = nil
	}
	b, _ := json.Marshal(o.state)
	tmp := o.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, o.path)
	}
}

func (o *overlay) start(k *kde) {
	bin, layer := qmlRuntime()
	if bin == "" {
		o.failed = true
		return
	}
	qml := filepath.Join(k.dir, "overlay.qml")
	if err := os.WriteFile(qml, overlaySource(layer), 0o600); err != nil {
		o.failed = true
		return
	}
	cmd := exec.Command(bin, qml, "--", "file://"+o.path)
	cmd.Env = append(append([]string{}, k.env...), "QML_XHR_ALLOW_FILE_READ=1", "QT_FORCE_STDERR_LOGGING=1")
	cmd.Dir = k.dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	if err := cmd.Start(); err != nil {
		o.failed = true
		return
	}
	o.cmd = cmd
	go func() {
		cmd.Wait()
		o.mu.Lock()
		if o.cmd == cmd {
			o.cmd = nil
		}
		o.mu.Unlock()
	}()
}

// stop asks the overlay to quit and kills it if it does not.
func (o *overlay) stop() {
	o.mu.Lock()
	cmd := o.cmd
	o.cmd = nil
	o.state.Marks, o.state.Frame = nil, nil
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
	if cmd != nil {
		o.state.Quit = true
		o.write()
		o.state.Quit = false
	}
	o.mu.Unlock()
	if cmd == nil {
		return
	}
	time.AfterFunc(time.Second, func() { cmd.Process.Kill() })
}
