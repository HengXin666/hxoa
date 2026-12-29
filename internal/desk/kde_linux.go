package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// kde is the Plasma session of the user hxoad runs as. hxoad's own
// environment often lacks the session variables (it may start before the
// desktop does), so they are derived from the uid and the runtime directory.
type kde struct {
	dir  string   // $XDG_RUNTIME_DIR/hxoa-desk: scratch files, overlay state
	env  []string // the session environment for child processes
	tool map[string]string

	mu      sync.Mutex // the uinput devices and the cached layout
	ptr     *uinput
	kbd     *uinput
	last    [2]int32 // the axis values last sent
	idle    *time.Timer
	layout  proto.DeskLayout
	layoutT time.Time

	kwin sync.Mutex // one KWin script at a time
	ov   overlay
}

// tools hxoa desk needs; qdbus is qdbus6 on Plasma 6, qdbus on some distros.
var tools = []struct {
	name  string
	alts  []string
	about string
}{
	{"spectacle", []string{"spectacle"}, "截图"},
	{"qdbus", []string{"qdbus6", "qdbus-qt6", "qdbus"}, "调 KWin"},
	{"kscreen-doctor", []string{"kscreen-doctor"}, "屏幕布局"},
	{"wl-copy", []string{"wl-copy"}, "粘贴文字"},
	{"wl-paste", []string{"wl-paste"}, "还原剪贴板"},
	{"journalctl", []string{"journalctl"}, "读 KWin 脚本输出"},
}

// Probe returns the desktop when this machine runs KDE Plasma on Wayland
// that hxoad can drive: KWin on the session bus, a Wayland socket and the
// tools above. The error says what is missing.
func Probe() (Dev, error) {
	k, err := newKDE()
	if err != nil {
		return nil, err
	}
	if err := k.Check(); err != nil {
		return nil, err
	}
	return k, nil
}

func newKDE() (*kde, error) {
	env, rt, err := sessionEnv(os.Environ(), os.Getuid())
	if err != nil {
		return nil, err
	}
	k := &kde{dir: filepath.Join(rt, "hxoa-desk"), env: env, tool: map[string]string{}}
	path := os.Getenv("PATH") + ":/usr/bin:/usr/local/bin:/usr/lib/qt6/bin"
	for _, t := range tools {
		for _, a := range t.alts {
			if p := lookIn(path, a); p != "" {
				k.tool[t.name] = p
				break
			}
		}
		if k.tool[t.name] == "" {
			return nil, fmt.Errorf("缺 %s (%s)", t.alts[0], t.about)
		}
	}
	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return nil, err
	}
	return k, nil
}

// sessionEnv is the environment every desktop tool hxoad starts gets: the
// session's XDG_RUNTIME_DIR, WAYLAND_DISPLAY and DBUS_SESSION_BUS_ADDRESS,
// taken from hxoad's own environment when they point at something live and
// derived from the uid otherwise. Qt tools started without them crash, and
// anything that wakes a portal over DBus makes xdg-desktop-portal-kde
// core-dump, so no tool runs without all three.
func sessionEnv(environ []string, uid int) (env []string, rt string, err error) {
	get := func(key string) string {
		for _, kv := range environ {
			if k, v, ok := strings.Cut(kv, "="); ok && k == key {
				return v
			}
		}
		return ""
	}
	rt = get("XDG_RUNTIME_DIR")
	if fi, err := os.Stat(rt); rt == "" || err != nil || !fi.IsDir() {
		rt = fmt.Sprintf("/run/user/%d", uid)
	}
	if fi, err := os.Stat(rt); err != nil || !fi.IsDir() {
		return nil, "", fmt.Errorf("没有会话运行目录 %s", rt)
	}
	wl := get("WAYLAND_DISPLAY")
	if wl == "" || !isSocket(filepath.Join(rt, wl)) {
		wl = ""
		socks, _ := filepath.Glob(filepath.Join(rt, "wayland-*"))
		for _, s := range socks {
			if !strings.HasSuffix(s, ".lock") && isSocket(s) {
				wl = filepath.Base(s)
				break
			}
		}
	}
	if wl == "" {
		return nil, "", errors.New("没有 Wayland 会话")
	}
	bus := get("DBUS_SESSION_BUS_ADDRESS")
	if p, ok := strings.CutPrefix(bus, "unix:path="); bus == "" || ok && !isSocket(strings.SplitN(p, ",", 2)[0]) {
		if !isSocket(filepath.Join(rt, "bus")) {
			return nil, "", errors.New("没有会话 DBus")
		}
		bus = "unix:path=" + filepath.Join(rt, "bus")
	}
	env = []string{"XDG_RUNTIME_DIR=" + rt, "WAYLAND_DISPLAY=" + wl, "DBUS_SESSION_BUS_ADDRESS=" + bus, "QT_QPA_PLATFORM=wayland", "XDG_SESSION_TYPE=wayland"}
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "XDG_RUNTIME_DIR", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "QT_QPA_PLATFORM", "XDG_SESSION_TYPE", "DISPLAY":
			continue
		}
		env = append(env, kv)
	}
	return env, rt, nil
}

// Check confirms the session is still there: KWin answers on the bus, the
// layout reads, and /dev/uinput takes a new device.
func (k *kde) Check() error {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("打不开 /dev/uinput (跑 hxoad 的用户要在 input 组): %v", err)
	}
	f.Close()
	if _, err := k.run(3*time.Second, nil, k.tool["qdbus"], "org.kde.KWin", "/KWin"); err != nil {
		return fmt.Errorf("会话 DBus 上没有 KWin: %v", err)
	}
	l, err := k.readLayout()
	if err != nil {
		return err
	}
	k.mu.Lock()
	k.layout, k.layoutT = l, time.Now()
	k.mu.Unlock()
	return nil
}

func isSocket(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

func lookIn(path, name string) string {
	for _, d := range filepath.SplitList(path) {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// run runs a tool in the session environment and returns its stdout.
func (k *kde) run(timeout time.Duration, stdin []byte, name string, args ...string) ([]byte, error) {
	var out, errb bytes.Buffer
	err := k.start(timeout, stdin, &out, &errb, name, args...)
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return out.Bytes(), fmt.Errorf("%s: %v %s", filepath.Base(name), err, msg)
	}
	return out.Bytes(), nil
}

// start runs a tool to its end. A tool that leaves a server behind, as
// wl-copy does, gets nil out and errb: a server holding our pipes would keep
// Wait from returning.
func (k *kde) start(timeout time.Duration, stdin []byte, out, errb *bytes.Buffer, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = k.env
	cmd.Dir = k.dir
	cmd.WaitDelay = time.Second
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if out != nil {
		cmd.Stdout, cmd.Stderr = out, errb
	}
	return cmd.Run()
}

// readLayout asks kscreen for the enabled outputs; logical size is the mode
// size over the scale, sides swapped when the output is turned a quarter.
func (k *kde) readLayout() (proto.DeskLayout, error) {
	raw, err := k.run(5*time.Second, nil, k.tool["kscreen-doctor"], "-j")
	if err != nil {
		return proto.DeskLayout{}, err
	}
	return parseKScreen(raw)
}

func parseKScreen(raw []byte) (proto.DeskLayout, error) {
	var v struct {
		Outputs []struct {
			Name          string  `json:"name"`
			Enabled       bool    `json:"enabled"`
			Connected     *bool   `json:"connected"`
			Scale         float64 `json:"scale"`
			Rotation      int     `json:"rotation"`
			CurrentModeID string  `json:"currentModeId"`
			Pos           struct{ X, Y float64 }
			Size          struct{ Width, Height float64 }
			Modes         []struct {
				ID   string `json:"id"`
				Size struct{ Width, Height float64 }
			} `json:"modes"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return proto.DeskLayout{}, fmt.Errorf("读不懂 kscreen-doctor -j: %v", err)
	}
	var screens []proto.DeskScreen
	for _, o := range v.Outputs {
		if !o.Enabled || (o.Connected != nil && !*o.Connected) {
			continue
		}
		w, h := o.Size.Width, o.Size.Height
		for _, m := range o.Modes {
			if m.ID == o.CurrentModeID {
				w, h = m.Size.Width, m.Size.Height
			}
		}
		if o.Rotation == 2 || o.Rotation == 8 {
			w, h = h, w
		}
		sc := o.Scale
		if sc <= 0 {
			sc = 1
		}
		screens = append(screens, proto.DeskScreen{Name: o.Name, Scale: sc, Rect: proto.DeskRect{X: o.Pos.X, Y: o.Pos.Y, W: w / sc, H: h / sc}})
	}
	if len(screens) == 0 {
		return proto.DeskLayout{}, errors.New("kscreen 没有开着的屏幕")
	}
	return LayoutOf(screens), nil
}

// Layout is cached for a couple of seconds: actions come in bursts.
func (k *kde) Layout() (proto.DeskLayout, error) {
	k.mu.Lock()
	if time.Since(k.layoutT) < 3*time.Second {
		l := k.layout
		k.mu.Unlock()
		return l, nil
	}
	k.mu.Unlock()
	l, err := k.readLayout()
	if err != nil {
		return l, err
	}
	k.mu.Lock()
	k.layout, k.layoutT = l, time.Now()
	k.mu.Unlock()
	return l, nil
}

func (k *kde) Capture(pointer, marks bool) (image.Image, error) {
	k.ov.hide(true, marks)
	defer k.ov.hide(false, false)
	f := filepath.Join(k.dir, fmt.Sprintf("shot-%d.png", time.Now().UnixNano()))
	defer os.Remove(f)
	args := []string{"-b", "-n", "-f", "-o", f}
	if pointer {
		args = append(args, "-p")
	}
	if _, err := k.run(20*time.Second, nil, k.tool["spectacle"], args...); err != nil {
		return nil, err
	}
	fh, err := os.Open(f)
	if err != nil {
		return nil, fmt.Errorf("spectacle 没写出截图: %v", err)
	}
	defer fh.Close()
	return png.Decode(fh)
}

// absMax is the range of the pointer's axes; the range maps onto the layout's box.
const absMax = 32767

func (k *kde) devices() (*uinput, *uinput, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.idle != nil {
		k.idle.Reset(10 * time.Minute)
	}
	if k.ptr != nil {
		return k.ptr, k.kbd, nil
	}
	p, err := newPointer("hxoa-desk pointer", absMax)
	if err != nil {
		return nil, nil, err
	}
	kb, err := newKeyboard("hxoa-desk keyboard")
	if err != nil {
		p.close()
		return nil, nil, err
	}
	k.ptr, k.kbd, k.last = p, kb, [2]int32{-1, -1}
	k.idle = time.AfterFunc(10*time.Minute, k.dropDevices)
	time.Sleep(600 * time.Millisecond) // libinput picks a new device up in a few hundred ms
	return p, kb, nil
}

// dropDevices removes the virtual devices after a long idle.
func (k *kde) dropDevices() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ptr != nil {
		k.ptr.close()
		k.kbd.close()
		k.ptr, k.kbd = nil, nil
	}
}

func (k *kde) Move(p proto.DeskPoint) error {
	l, err := k.Layout()
	if err != nil {
		return err
	}
	ptr, _, err := k.devices()
	if err != nil {
		return err
	}
	x, y := absValue(p.X, l.Box.X, l.Box.W), absValue(p.Y, l.Box.Y, l.Box.H)
	k.mu.Lock()
	same := k.last == [2]int32{x, y}
	k.last = [2]int32{x, y}
	k.mu.Unlock()
	if same {
		// the kernel drops an axis value equal to the last one, so step aside
		// first: the motion makes KWin pick the surface now under the pointer
		if err := ptr.abs(x^1, y); err != nil {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ptr.abs(x, y)
}

// absValue is the axis value libinput turns back into v: it maps value a of
// 0..absMax to a*W/(absMax+1).
func absValue(v, origin, size float64) int32 {
	a := math.Round((v - origin) * (absMax + 1) / size)
	return int32(math.Max(0, math.Min(absMax, a)))
}

func (k *kde) Button(b Button, down bool) error {
	ptr, _, err := k.devices()
	if err != nil {
		return err
	}
	return ptr.key(uint16(b), down)
}

func (k *kde) Wheel(dx, dy int) error {
	ptr, _, err := k.devices()
	if err != nil {
		return err
	}
	return ptr.wheel(dx, -dy) // evdev counts up as positive; hxoa counts down
}

func (k *kde) Chord(c Chord) error {
	_, kbd, err := k.devices()
	if err != nil {
		return err
	}
	for _, code := range c {
		if err := kbd.key(code, true); err != nil {
			return err
		}
		time.Sleep(12 * time.Millisecond)
	}
	for i := len(c) - 1; i >= 0; i-- {
		if err := kbd.key(c[i], false); err != nil {
			return err
		}
		time.Sleep(12 * time.Millisecond)
	}
	return nil
}

func (k *kde) Rest() { k.ov.stop() }

func (k *kde) Show(o Overlay) { k.ov.show(k, o) }

func (k *kde) Draw(marks []proto.DeskMark, hold time.Duration) error {
	return k.ov.draw(k, marks, hold)
}

func (k *kde) Clear() int { return k.ov.clear() }

func (k *kde) Frame(crop proto.DeskRect, l proto.DeskLayout) {
	k.ov.frame(k, FramePieces(crop, l))
}
