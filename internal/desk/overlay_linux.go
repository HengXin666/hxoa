package desk

import (
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed overlay.qml
var overlayQML []byte

// overlay runs the virtual cursor: the qml runtime of qt6-declarative, with
// layer-shell-qt when it is there (both come with Plasma 6), so it adds no
// dependency. Without layer-shell it is a plain frameless window that takes
// no input. It starts on the first action, fades by itself after a few idle
// seconds, and quits after overlayIdle or on Rest.
type overlay struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	state  overlayState
	timer  *time.Timer
	failed bool // no qml runtime; desk works without the cursor
	path   string
}

type overlayState struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Label  string  `json:"label"`
	Clicks int     `json:"clicks"`
	At     int64   `json:"at"`
	Hide   bool    `json:"hide,omitempty"`
	Quit   bool    `json:"quit,omitempty"`
}

const overlayIdle = 2 * time.Minute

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
	if o.failed {
		return
	}
	o.path = filepath.Join(k.dir, "overlay.json")
	o.write()
	if o.cmd == nil {
		o.start(k)
	}
	if o.timer == nil {
		o.timer = time.AfterFunc(overlayIdle, o.stop)
	} else {
		o.timer.Reset(overlayIdle)
	}
}

// hide takes the cursor off screen for a screenshot and puts it back.
func (o *overlay) hide(on bool) {
	o.mu.Lock()
	if o.cmd == nil {
		o.mu.Unlock()
		return
	}
	o.state.Hide = on
	o.write()
	o.mu.Unlock()
	if on {
		time.Sleep(150 * time.Millisecond) // a poll and a frame
	}
}

// write replaces the state file in one rename so a poll never reads half.
func (o *overlay) write() {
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
