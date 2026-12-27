// Package desk drives a KDE Plasma desktop on Wayland for hxoa desk: an
// absolute uinput pointer and keyboard, spectacle screenshots, clipboard
// pastes, KWin scripts for windows, and a click-through overlay that shows the
// user where the AI points. Probe finds out whether this machine has one;
// everything else is reached through Dev.
package desk

import (
	"image"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Dev is a desktop hxoad can drive. Points are KDE logical pixels.
type Dev interface {
	// Check confirms the session is still there.
	Check() error
	Layout() (proto.DeskLayout, error)
	// Capture shoots the whole desktop; the image covers Layout().Box at one
	// uniform factor. The overlay is hidden while it runs.
	Capture(pointer bool) (image.Image, error)
	Move(p proto.DeskPoint) error
	Button(b Button, down bool) error
	Wheel(dx, dy int) error
	Chord(c Chord) error
	// Paste types text through the clipboard with the paste chord and puts
	// the clipboard back; note says what the user may notice.
	Paste(text string, paste Chord) (note string, err error)
	Windows() ([]proto.DeskWindow, error)
	Focus(id string) error
	// Tree reads the accessible elements of a program's window (the frame
	// titled title, or all its frames); note says what changed on the way.
	Tree(pid int, title string) (nodes []Node, truncated bool, note string, err error)
	// ElemDo acts on an element through AT-SPI: no pointer, no focus.
	ElemDo(path string, a ElemAct) (Node, error)
	// Show moves the virtual cursor; Rest takes it away.
	Show(o Overlay)
	Rest()
}

// Overlay is what the virtual cursor shows: where the AI points (nil keeps
// the last point), a label for the action, and a ripple when Click is set.
type Overlay struct {
	At    *proto.DeskPoint
	Label string
	Click bool
}

// Button is a mouse button by its evdev code.
type Button uint16

const (
	Left   Button = 0x110
	Right  Button = 0x111
	Middle Button = 0x112
)

// Buttons names the buttons a request may give.
var Buttons = map[string]Button{"": Left, "left": Left, "right": Right, "middle": Middle}
