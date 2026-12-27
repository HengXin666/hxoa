package desk

// Node is one accessible element as the AT-SPI helper reports it; Rect is
// relative to its window's client area (Wayland gives apps no global position).
type Node struct {
	Path   string    `json:"path"`
	Role   string    `json:"role"`
	Name   string    `json:"name"`
	Rect   *NodeRect `json:"rect,omitempty"`
	States []string  `json:"states,omitempty"`
	Can    []string  `json:"can,omitempty"`
	Text   string    `json:"text,omitempty"`
	Value  *float64  `json:"value,omitempty"`
	Depth  int       `json:"depth"`
	Frame  string    `json:"frame,omitempty"`
}

type NodeRect struct {
	X, Y, W, H float64
}

// ElemAct is one thing done to an element: press, set (Text), select
// (Index), value (Value) or scroll (into view).
type ElemAct struct {
	Op    string  `json:"op"`
	Text  string  `json:"text,omitempty"`
	Index int     `json:"index,omitempty"`
	Value float64 `json:"value,omitempty"`
}

// ElemOps are the element actions and what each needs.
var ElemOps = map[string]string{"press": "按下", "set": "填入", "select": "选择", "value": "设值", "scroll": "滚到"}
