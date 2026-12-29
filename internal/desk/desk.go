// Package desk drives a KDE Plasma desktop on Wayland for hxoa desk: an
// absolute uinput pointer and keyboard, spectacle screenshots, clipboard
// pastes, KWin scripts for windows, and a click-through overlay that shows the
// user where the AI points and the marks it draws. Probe finds out whether this machine has one;
// everything else is reached through Dev.
package desk

import (
	"image"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Dev is a desktop hxoad can drive. Points are KDE logical pixels.
type Dev interface {
	// Check confirms the session is still there.
	Check() error
	Layout() (proto.DeskLayout, error)
	// Capture shoots the whole desktop; the image covers Layout().Box at one
	// uniform factor. The virtual cursor is hidden while it runs, and the
	// drawn marks too unless marks is set.
	Capture(pointer, marks bool) (image.Image, error)
	Move(p proto.DeskPoint) error
	Button(b Button, down bool) error
	Wheel(dx, dy int) error
	Chord(c Chord) error
	// Paste types text through the clipboard with the paste chord and puts
	// the clipboard back; note says what the user may notice.
	Paste(text string, paste Chord) (note string, err error)
	Windows() ([]proto.DeskWindow, error)
	Focus(id string) error
	// Show moves the virtual cursor; Rest takes it and the marks away.
	Show(o Overlay)
	// Draw adds marks to the overlay, checked by the caller, each fading
	// after hold; nothing else on the desktop is touched. It fails when the
	// overlay cannot run.
	Draw(marks []proto.DeskMark, hold time.Duration) error
	// Clear takes the marks away and says how many were still up.
	Clear() int
	// Frame outlines crop on the overlay for about a second after a shot,
	// so the user sees what the AI looked at; it is hidden like the cursor
	// while a shot is taken and does nothing when the overlay cannot run.
	Frame(crop proto.DeskRect, l proto.DeskLayout)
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
