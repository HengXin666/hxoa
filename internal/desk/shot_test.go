package desk

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// twoScreens is the user's desk: a 2560x1600 laptop panel at 1.5 below-left
// of a 3840x2160 monitor at 1.7, as kscreen reports them.
var twoScreens = LayoutOf([]proto.DeskScreen{
	{Name: "HDMI-A-3", Scale: 1.7, Rect: proto.DeskRect{X: 1707, Y: 0, W: 3840 / 1.7, H: 2160 / 1.7}},
	{Name: "eDP-1", Scale: 1.5, Rect: proto.DeskRect{X: 0, Y: 204, W: 2560 / 1.5, H: 1600 / 1.5}},
})

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestLayoutBox(t *testing.T) {
	b := twoScreens.Box
	if b.X != 0 || b.Y != 0 || !near(b.W, 1707+3840/1.7) || !near(b.H, 1600/1.5+204) {
		t.Fatalf("box %+v", b)
	}
	if ScreenAt(twoScreens, proto.DeskPoint{X: 100, Y: 100}) != "" {
		t.Fatal("the gap above the laptop panel is on no screen")
	}
	if ScreenAt(twoScreens, proto.DeskPoint{X: 1706, Y: 700}) != "eDP-1" || ScreenAt(twoScreens, proto.DeskPoint{X: 1707, Y: 700}) != "HDMI-A-3" {
		t.Fatal("the seam between the screens")
	}
	if s, err := PickScreen(twoScreens, "2"); err != nil || s.Name != "eDP-1" {
		t.Fatal("pick by index", s, err)
	}
	if _, err := PickScreen(twoScreens, "DP-9"); err == nil {
		t.Fatal("a screen that is not there")
	}
}

// A point read off a shot maps back to the logical point it shows, whatever
// screen, crop and scale the shot was taken at.
func TestShotMapsBackAcrossScales(t *testing.T) {
	hdmi, _ := PickScreen(twoScreens, "HDMI-A-3")
	edp, _ := PickScreen(twoScreens, "eDP-1")
	for _, c := range []struct {
		name  string
		crop  proto.DeskRect
		scale float64
		want  proto.DeskPoint
	}{
		{"whole desk at the default size", twoScreens.Box, PickScale(twoScreens.Box, 0, 2), proto.DeskPoint{X: 2217, Y: 360}},
		{"laptop panel at its own scale", edp.Rect, 1.5, proto.DeskPoint{X: 300, Y: 600}},
		{"monitor at its own scale", hdmi.Rect, 1.7, proto.DeskPoint{X: 3800, Y: 1200}},
		{"zoomed region at capture resolution", proto.DeskRect{X: 2100, Y: 300, W: 220, H: 120}, 2, proto.DeskPoint{X: 2217, Y: 360}},
	} {
		s := Shot{Crop: c.crop, Scale: c.scale}
		px := proto.DeskPoint{X: (c.want.X - c.crop.X) * c.scale, Y: (c.want.Y - c.crop.Y) * c.scale}
		if !s.Inside(px) {
			t.Fatalf("%s: %v is off the image", c.name, px)
		}
		if got := s.Logical(px); !near(got.X, c.want.X) || !near(got.Y, c.want.Y) {
			t.Fatalf("%s: pixel %v maps to %v, want %v", c.name, px, got, c.want)
		}
	}
	if (Shot{Crop: edp.Rect, Scale: 1}).Inside(proto.DeskPoint{X: 2000, Y: 10}) {
		t.Fatal("a pixel right of the image")
	}
}

func TestPickScale(t *testing.T) {
	if s := PickScale(twoScreens.Box, 0, 2); !near(s*twoScreens.Box.W, MaxSide) {
		t.Fatalf("whole desk default scale %v", s)
	}
	if s := PickScale(proto.DeskRect{W: 300, H: 200}, 0, 2); s != 2 {
		t.Fatalf("a small region gets the capture's full resolution, got %v", s)
	}
	if s := PickScale(twoScreens.Box, 5, 2); s != 2 {
		t.Fatalf("never above the capture, got %v", s)
	}
}

// Render crops where the mapping says: a dot drawn at a logical point on the
// capture shows up at the pixel the shot maps to that point.
func TestRenderPutsPixelsWhereShotSays(t *testing.T) {
	box := twoScreens.Box
	f := 2.0 // spectacle's capture of this desk: 7932x2541
	img := image.NewRGBA(image.Rect(0, 0, int(math.Round(box.W*f)), int(math.Round(box.H*f))))
	dot := proto.DeskPoint{X: 2217, Y: 360}
	for y := -6; y <= 6; y++ {
		for x := -6; x <= 6; x++ {
			img.Set(int(dot.X*f)+x, int(dot.Y*f)+y, color.RGBA{255, 0, 255, 255})
		}
	}
	crop := proto.DeskRect{X: 1707, Y: 0, W: 3840 / 1.7, H: 2160 / 1.7}
	scale := PickScale(crop, 0, f)
	raw, w, h, err := Render(img, box, crop, scale)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if out.Bounds().Dx() != w || out.Bounds().Dy() != h || w != MaxSide {
		t.Fatalf("size %dx%d, image %v", w, h, out.Bounds())
	}
	px := proto.DeskPoint{X: (dot.X - crop.X) * scale, Y: (dot.Y - crop.Y) * scale}
	r, g, b, _ := out.At(int(px.X), int(px.Y)).RGBA()
	if r>>8 < 180 || g>>8 > 90 || b>>8 < 180 {
		t.Fatalf("pixel %v is %d,%d,%d, want the magenta dot", px, r>>8, g>>8, b>>8)
	}
	if got := (Shot{Crop: crop, Scale: scale}).Logical(px); !near(got.X, dot.X) || !near(got.Y, dot.Y) {
		t.Fatalf("maps back to %v", got)
	}
	if _, _, _, err := Render(image.NewRGBA(image.Rect(0, 0, 100, 900)), box, crop, 1); err == nil {
		t.Fatal("a capture that does not match the desk's shape")
	}
}

func TestParseChord(t *testing.T) {
	for in, want := range map[string]Chord{
		"ctrl+v":       {29, 47},
		"Ctrl+Shift+T": {29, 42, 20},
		"Return":       {28},
		"F5":           {63},
		"F12":          {88},
		"super":        {125},
		"alt+tab":      {56, 15},
		"ctrl++":       {29, 42, 13},
		"0":            {11},
	} {
		got, err := ParseChord(in)
		if err != nil || len(got) != len(want) {
			t.Fatalf("%q: %v %v", in, got, err)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%q: %v, want %v", in, got, want)
			}
		}
	}
	for _, bad := range []string{"", "ctrl+", "hyper+x", "中"} {
		if _, err := ParseChord(bad); err == nil {
			t.Fatalf("%q should not parse", bad)
		}
	}
}
