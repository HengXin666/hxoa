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

// DeskActReq is one action, each op reading only its own fields:
//   - tree, find (Query), elem (Elem, Action, Text, Index, Value): elements
//     through AT-SPI, which moves no pointer and takes no keyboard focus;
//   - windows, layout: read only;
//   - move, click, drag, scroll, key, type, focus: the user's real pointer,
//     keyboard and focus, refused unless Real is set.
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
	Window   string     `json:"window,omitempty"`    // focus, tree, find: an id or part of a title; tree's default is the active window
	Query    string     `json:"query,omitempty"`     // find: part of a name, role or text
	Elem     string     `json:"elem,omitempty"`      // elem: an id from this token's last tree (e12) or an element path (pid:frame/i/j)
	Action   string     `json:"action,omitempty"`    // elem: press, set, select, value, scroll
	Index    int        `json:"index,omitempty"`     // elem select: the child to select
	Value    float64    `json:"value,omitempty"`     // elem value
	Real     bool       `json:"real,omitempty"`      // allow the ops that use the user's real pointer and keyboard
}

// DeskElem is one accessible element; Rect is logical, on the whole desktop.
type DeskElem struct {
	ID     string    `json:"id"`
	Path   string    `json:"path"`
	Role   string    `json:"role"`
	Name   string    `json:"name,omitempty"`
	Rect   *DeskRect `json:"rect,omitempty"`
	States []string  `json:"states,omitempty"`
	Can    []string  `json:"can,omitempty"` // press, set, select, value
	Text   string    `json:"text,omitempty"`
	Value  *float64  `json:"value,omitempty"`
	Depth  int       `json:"depth"`
}

// DeskWindow is one window KWin manages.
type DeskWindow struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	App       string   `json:"app"`
	PID       int      `json:"pid,omitempty"`
	Rect      DeskRect `json:"rect"`
	Client    DeskRect `json:"client"` // the area inside the frame; element rects are relative to it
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
	Elems   []DeskElem   `json:"elems,omitempty"`
	Window  *DeskWindow  `json:"window,omitempty"` // tree, find: the window read
	More    bool         `json:"more,omitempty"`   // tree stopped at its node limit
}
