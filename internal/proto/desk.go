package proto

// The desk endpoints exist only where hxoad found a KDE Plasma (KWin, Wayland)
// session it can drive; Hello.Desk tells the client. Coordinates are KDE
// logical pixels on the whole desktop unless a request names a shot, in which
// case they are pixels of that shot's image.

// DeskRect is a rectangle in logical pixels.
type DeskRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// DeskScreen is one output as KWin lays it out.
type DeskScreen struct {
	Name  string   `json:"name"`
	Rect  DeskRect `json:"rect"`
	Scale float64  `json:"scale"`
}

// DeskLayout is every enabled output and their bounding box.
type DeskLayout struct {
	Screens []DeskScreen `json:"screens"`
	Box     DeskRect     `json:"box"`
}

// DeskShotReq picks what to capture. Screen is a name or a 1-based index;
// Region is logical; Window crops to the active window. Scale is image pixels
// per logical pixel; 0 picks a size that keeps text readable.
type DeskShotReq struct {
	Screen  string    `json:"screen,omitempty"`
	Region  *DeskRect `json:"region,omitempty"`
	Window  bool      `json:"window,omitempty"`
	Scale   float64   `json:"scale,omitempty"`
	Pointer bool      `json:"pointer,omitempty"`
	Marks   bool      `json:"marks,omitempty"`    // keep the drawn marks in the shot
	NoFrame bool      `json:"no_frame,omitempty"` // do not outline the area on the user's screen afterwards
}

// DeskShot is a JPEG and how its pixels map back: logical = Crop.X + px/Scale.
type DeskShot struct {
	OK     bool       `json:"ok"`
	ID     string     `json:"id"`
	JPEG   []byte     `json:"jpeg"`
	W      int        `json:"w"`
	H      int        `json:"h"`
	Crop   DeskRect   `json:"crop"`
	Scale  float64    `json:"scale"`
	Layout DeskLayout `json:"layout"`
}

// DeskPoint is a position, logical unless the request names a shot.
type DeskPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// DeskActReq is one action, each op reading only its own fields: windows and
// layout only read; move, click, drag, scroll, key, type and focus drive the
// desktop with hxoad's own pointer and keyboard, as a person would; draw and
// clear only paint on the click-through overlay.
type DeskActReq struct {
	Op       string     `json:"op"`
	At       *DeskPoint `json:"at,omitempty"`   // move, click, drag start, scroll
	To       *DeskPoint `json:"to,omitempty"`   // drag end
	Shot     string     `json:"shot,omitempty"` // At and To are pixels of this shot
	Button   string     `json:"button,omitempty"`
	Count    int        `json:"count,omitempty"`
	DX       int        `json:"dx,omitempty"`
	DY       int        `json:"dy,omitempty"`
	Keys     string     `json:"keys,omitempty"`      // key: a chord such as ctrl+shift+t
	Text     string     `json:"text,omitempty"`      // type
	PasteKey string     `json:"paste_key,omitempty"` // type: the chord that pastes, ctrl+v when empty
	Window   string     `json:"window,omitempty"`    // focus: an id or part of a title
	Marks    []DeskMark `json:"marks,omitempty"`     // draw
	Hold     float64    `json:"hold,omitempty"`      // draw: seconds before the marks fade, 0 for the default
}

// DeskMark is one hand-drawn mark. Pts are, by Kind: arrow tail and tip;
// circle, box and underline two corners of the rectangle they mark; text the
// top left of its bubble. Text is the bubble's words for text and a note
// beside the mark for the others. Color is a name from DeskMarkColors.
type DeskMark struct {
	Kind  string      `json:"kind"`
	Pts   []DeskPoint `json:"pts"`
	Text  string      `json:"text,omitempty"`
	Color string      `json:"color,omitempty"`
}

// DeskMarkKinds is how many points each kind takes and whether it needs text.
var DeskMarkKinds = map[string]struct {
	Points   int
	NeedText bool
}{
	"arrow":     {2, false},
	"circle":    {2, false},
	"box":       {2, false},
	"underline": {2, false},
	"text":      {1, true},
}

// DeskMarkColors maps the color names a mark may use to what the overlay paints; "" is red.
var DeskMarkColors = map[string]string{
	"":       "#e5383b",
	"red":    "#e5383b",
	"blue":   "#2d7ff9",
	"green":  "#2f9e44",
	"orange": "#f08c00",
}

// DeskWindow is one window KWin manages.
type DeskWindow struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	App       string   `json:"app"`
	PID       int      `json:"pid,omitempty"`
	Rect      DeskRect `json:"rect"`
	Client    DeskRect `json:"client"` // the area inside the frame
	Active    bool     `json:"active,omitempty"`
	Minimized bool     `json:"minimized,omitempty"`
}

// DeskActReply says where the pointer ended, logical, and what else happened.
type DeskActReply struct {
	OK      bool         `json:"ok"`
	At      *DeskPoint   `json:"at,omitempty"`
	Note    string       `json:"note,omitempty"`
	Windows []DeskWindow `json:"windows,omitempty"`
	Layout  *DeskLayout  `json:"layout,omitempty"`
}
