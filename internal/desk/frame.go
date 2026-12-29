package desk

import (
	"slices"

	"github.com/HengXin666/hxoa/internal/proto"
)

// FramePiece is the part of a shot's area on one screen and the edges of it
// the overlay outlines: the seams where it meets another screen's part are
// left out, so a shot across screens gets one outline and a whole-desktop
// shot traces the screens' outer edges.
type FramePiece struct {
	Rect  proto.DeskRect `json:"rect"`
	Edges []FrameEdge    `json:"edges"`
}

// FrameEdge is a run along one side of its piece: Side is l, t, r or b, and
// From and To are logical y for l and r, x for t and b.
type FrameEdge struct {
	Side string  `json:"side"`
	From float64 `json:"from"`
	To   float64 `json:"to"`
}

const seamSlack = 1 // logical pixels; KWin rounds scaled sizes

// FramePieces cuts crop by the screens of l.
func FramePieces(crop proto.DeskRect, l proto.DeskLayout) []FramePiece {
	var rects []proto.DeskRect
	for _, s := range l.Screens {
		if r, ok := Intersect(crop, s.Rect); ok {
			rects = append(rects, r)
		}
	}
	out := make([]FramePiece, 0, len(rects))
	for i, r := range rects {
		p := FramePiece{Rect: r}
		for _, side := range []string{"l", "t", "r", "b"} {
			line, from, to := edgeOf(r, side)
			var cover [][2]float64
			for j, o := range rects {
				if j == i {
					continue
				}
				ol, of, ot := edgeOf(o, opposite[side])
				if abs(ol-line) <= seamSlack {
					cover = append(cover, [2]float64{max(of, from), min(ot, to)})
				}
			}
			for _, run := range uncovered(from, to, cover) {
				p.Edges = append(p.Edges, FrameEdge{Side: side, From: run[0], To: run[1]})
			}
		}
		out = append(out, p)
	}
	return out
}

var opposite = map[string]string{"l": "r", "r": "l", "t": "b", "b": "t"}

// edgeOf is the line a side of r lies on and the span it runs along.
func edgeOf(r proto.DeskRect, side string) (line, from, to float64) {
	switch side {
	case "l":
		return r.X, r.Y, r.Y + r.H
	case "r":
		return r.X + r.W, r.Y, r.Y + r.H
	case "t":
		return r.Y, r.X, r.X + r.W
	}
	return r.Y + r.H, r.X, r.X + r.W
}

// uncovered is what is left of [from, to] after taking out the cover spans,
// dropping runs too short to see.
func uncovered(from, to float64, cover [][2]float64) [][2]float64 {
	slices.SortFunc(cover, func(a, b [2]float64) int {
		switch {
		case a[0] < b[0]:
			return -1
		case a[0] > b[0]:
			return 1
		}
		return 0
	})
	var out [][2]float64
	at := from
	for _, c := range cover {
		if c[1] <= c[0] {
			continue
		}
		if c[0] > at {
			out = append(out, [2]float64{at, c[0]})
		}
		at = max(at, c[1])
	}
	if at < to {
		out = append(out, [2]float64{at, to})
	}
	return slices.DeleteFunc(out, func(r [2]float64) bool { return r[1]-r[0] < 2 })
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
