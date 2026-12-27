package desk

import (
	"math"
	"testing"
)

// kscreen-doctor -j of the user's desk, trimmed to the fields read.
const kscreenJSON = `{"outputs":[
 {"name":"HDMI-A-3","enabled":true,"connected":true,"scale":1.7,"rotation":1,"currentModeId":"3",
  "pos":{"x":1707,"y":0},"size":{"width":3840,"height":2160},"modes":[{"id":"3","size":{"width":3840,"height":2160}}]},
 {"name":"eDP-1","enabled":true,"connected":true,"scale":1.5,"rotation":1,"currentModeId":"1",
  "pos":{"x":0,"y":204},"size":{"width":2560,"height":1600},"modes":[{"id":"1","size":{"width":2560,"height":1600}}]},
 {"name":"DP-2","enabled":false,"connected":false,"scale":1,"pos":{"x":0,"y":0},"size":{"width":0,"height":0},"modes":[]},
 {"name":"DP-3","enabled":true,"connected":true,"scale":1,"rotation":2,"currentModeId":"9",
  "pos":{"x":3966,"y":0},"size":{"width":1920,"height":1080},"modes":[{"id":"9","size":{"width":1920,"height":1080}}]}
]}`

func TestParseKScreen(t *testing.T) {
	l, err := parseKScreen([]byte(kscreenJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Screens) != 3 {
		t.Fatalf("screens %+v", l.Screens)
	}
	edp := l.Screens[1].Rect
	if edp.X != 0 || edp.Y != 204 || !near(edp.W, 2560/1.5) || !near(edp.H, 1600/1.5) {
		t.Fatalf("eDP-1 %+v", edp)
	}
	if r := l.Screens[2].Rect; r.W != 1080 || r.H != 1920 {
		t.Fatalf("a screen turned a quarter swaps its sides: %+v", r)
	}
	if _, err := parseKScreen([]byte(`{"outputs":[]}`)); err == nil {
		t.Fatal("no screens")
	}
}

// absValue is the inverse of libinput's mapping a*W/(absMax+1); measured on
// the user's desk it lands with no error, so the inverse must round-trip.
func TestAbsValueRoundTrip(t *testing.T) {
	box := twoScreens.Box
	for _, x := range []float64{0, 5, 300, 1706, 1707, 2217, 3960, box.W - 1} {
		a := absValue(x, box.X, box.W)
		back := float64(a) * box.W / (absMax + 1)
		if math.Abs(back-x) > 0.5 {
			t.Fatalf("x=%v -> %d -> %v", x, a, back)
		}
	}
	if absValue(-50, 0, box.W) != 0 || absValue(box.W+50, 0, box.W) != absMax {
		t.Fatal("off-desk values clamp to the range")
	}
}
