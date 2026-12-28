package desk

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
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

// Without layer-shell-qt the overlay is still valid QML: no layer-shell
// line is left, and the flags that keep it click-through stay.
func TestOverlayWithoutLayerShell(t *testing.T) {
	src := string(overlaySource(false))
	if strings.Contains(src, "layershell") || strings.Contains(src, "LayerShell") {
		t.Fatalf("layer-shell left in:\n%s", src)
	}
	for _, want := range []string{"Qt.WindowTransparentForInput", "Qt.WindowDoesNotAcceptFocus", "import QtQuick"} {
		if !strings.Contains(src, want) {
			t.Fatalf("lost %s", want)
		}
	}
	if string(overlaySource(true)) != string(overlayQML) {
		t.Fatal("with layer-shell the overlay is as written")
	}
}

// A restore keeps the content, not a side channel: Spectacle's copied
// screenshot comes back as its PNG, not as its suggested file name.
func TestClipTypeKeepsContent(t *testing.T) {
	for _, c := range []struct {
		types []string
		want  string
	}{
		{[]string{"application/x-kde-suggestedfilename", "image/png"}, "image/png"},
		{[]string{"text/html", "text/plain", textType}, textType},
		{[]string{"application/x-kde-cutselection", "text/uri-list", "text/plain"}, "text/plain"},
		{[]string{"application/x-kde-onlyReplaceEmpty", "application/x-qt-image", "image/jpeg"}, "image/jpeg"},
		{[]string{"application/x-kde-suggestedfilename", "application/x-thing"}, "application/x-thing"},
		{[]string{"application/x-kde-suggestedfilename"}, "application/x-kde-suggestedfilename"},
	} {
		if got := clipType(c.types); got != c.want {
			t.Fatalf("%v: %s, want %s", c.types, got, c.want)
		}
	}
}

// The state file carries the marks still up, newest last and at most
// maxMarks, with their paint color; faded ones drop out on the next write.
func TestOverlayMarksState(t *testing.T) {
	o := &overlay{path: filepath.Join(t.TempDir(), "overlay.json")}
	pt := []proto.DeskPoint{{X: 10, Y: 20}, {X: 30, Y: 40}}
	o.add([]proto.DeskMark{{Kind: "box", Pts: pt}}, -time.Second)
	for i := 0; i < maxMarks+4; i++ {
		o.add([]proto.DeskMark{{Kind: "arrow", Pts: pt, Text: "点这里", Color: "blue"}}, 30*time.Second)
	}
	o.write()
	b, err := os.ReadFile(o.path)
	if err != nil {
		t.Fatal(err)
	}
	var got overlayState
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Marks) != maxMarks || got.Marks[0].ID != 6 || got.Marks[maxMarks-1].ID != maxMarks+5 {
		t.Fatalf("marks %d, ids %d..%d", len(got.Marks), got.Marks[0].ID, got.Marks[len(got.Marks)-1].ID)
	}
	m := got.Marks[0]
	if m.Color != "#2d7ff9" || m.Text != "点这里" || m.Until < time.Now().Add(25*time.Second).UnixMilli() {
		t.Fatalf("mark %+v", m)
	}
	if n := o.clear(); n != maxMarks || o.state.Marks != nil {
		t.Fatalf("clear said %d, left %d", n, len(o.state.Marks))
	}
}
