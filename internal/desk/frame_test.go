package desk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

func pieceString(ps []FramePiece) string {
	var b []string
	for _, p := range ps {
		var es []string
		for _, e := range p.Edges {
			es = append(es, fmt.Sprintf("%s%.0f-%.0f", e.Side, e.From, e.To))
		}
		r := p.Rect
		b = append(b, fmt.Sprintf("%.0f,%.0f %.0fx%.0f [%s]", r.X, r.Y, r.W, r.H, strings.Join(es, " ")))
	}
	return strings.Join(b, "; ")
}

func TestFramePieces(t *testing.T) {
	for _, c := range []struct {
		name string
		crop proto.DeskRect
		want string
	}{
		{"region on one screen", proto.DeskRect{X: 2000, Y: 100, W: 400, H: 300},
			"2000,100 400x300 [l100-400 t2000-2400 r100-400 b2000-2400]"},
		{"one whole screen traces its edges", proto.DeskRect{X: 0, Y: 204, W: 1707, H: 1067},
			"0,204 1707x1067 [l204-1271 t0-1707 r204-1271 b0-1707]"},
		{"region across the seam has no line on it", proto.DeskRect{X: 1500, Y: 300, W: 400, H: 200},
			"1707,300 193x200 [t1707-1900 r300-500 b1707-1900]; 1500,300 207x200 [l300-500 t1500-1707 b1500-1707]"},
		{"whole desktop keeps the part of the seam no screen covers", twoScreens.Box,
			"1707,0 2259x1271 [l0-204 t1707-3966 r0-1271 b1707-3966]; 0,204 1707x1067 [l204-1271 t0-1707 b0-1707]"},
	} {
		if got := pieceString(FramePieces(c.crop, twoScreens)); got != c.want {
			t.Errorf("%s:\n got  %s\n want %s", c.name, got, c.want)
		}
	}
	if ps := FramePieces(proto.DeskRect{X: 0, Y: 0, W: 300, H: 100}, twoScreens); len(ps) != 0 {
		t.Errorf("a crop off every screen: %s", pieceString(ps))
	}
}
