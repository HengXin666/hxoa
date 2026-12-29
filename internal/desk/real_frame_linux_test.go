package desk

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// TestRealFrame outlines a shot's area on a live KDE desktop, only with
// HXOA_DESK_FRAME_TEST=1: a raw grab right after Frame shows the outline,
// and a shot through Capture taken while it plays does not. It touches no input.
func TestRealFrame(t *testing.T) {
	if os.Getenv("HXOA_DESK_FRAME_TEST") != "1" {
		t.Skip("HXOA_DESK_FRAME_TEST=1 draws on a live KDE desktop")
	}
	out := os.Getenv("HXOA_DESK_OUT")
	if out == "" {
		out = t.TempDir()
	}
	k, err := newKDE()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Rest()
	l, err := k.Layout()
	if err != nil {
		t.Fatal(err)
	}
	scr := l.Screens[0].Rect
	area := proto.DeskRect{X: scr.X + scr.W/4, Y: scr.Y + scr.H/4, W: scr.W / 2, H: scr.H / 2}
	pad := proto.DeskRect{X: area.X - 30, Y: area.Y - 30, W: area.W + 60, H: area.H + 60}

	base, err := k.Capture(false, false)
	if err != nil {
		t.Fatal(err)
	}
	k.Frame(area, l) // starts the overlay
	time.Sleep(2500 * time.Millisecond)

	best, seen := 0, image.Image(nil)
	for _, wait := range []time.Duration{0, 150, 300, 450} {
		k.Frame(area, l)
		time.Sleep(wait * time.Millisecond)
		raw, err := k.spectacle()
		if err != nil {
			t.Fatal(err)
		}
		if n := edgeDiff(raw, base, l.Box, area); n > best {
			best, seen = n, raw
		}
		time.Sleep(1200 * time.Millisecond)
	}
	k.Frame(area, l)
	time.Sleep(150 * time.Millisecond)
	shot, err := k.Capture(false, false)
	if err != nil {
		t.Fatal(err)
	}
	hidden := edgeDiff(shot, base, l.Box, area)
	t.Logf("edge pixels changed: %d with the frame up, %d in a Capture while it plays", best, hidden)
	if seen != nil {
		saveCrop(t, seen, l.Box, pad, filepath.Join(out, "frame-visible.png"))
	}
	saveCrop(t, shot, l.Box, pad, filepath.Join(out, "frame-shot.png"))
	if best < 500 || hidden*10 > best {
		t.Errorf("frame not shown or not hidden: %d shown, %d in the shot", best, hidden)
	}
}

// edgeDiff counts pixels in a 6 logical pixel band inside r's edges that
// differ clearly between a and b.
func edgeDiff(a, b image.Image, box, r proto.DeskRect) int {
	f := float64(a.Bounds().Dx()) / box.W
	x0, y0 := int((r.X-box.X)*f), int((r.Y-box.Y)*f)
	x1, y1 := int((r.X-box.X+r.W)*f), int((r.Y-box.Y+r.H)*f)
	band := int(6 * f)
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x-x0 >= band && x1-1-x >= band && y-y0 >= band && y1-1-y >= band {
				continue
			}
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			if d := absInt(int(ar>>8)-int(br>>8)) + absInt(int(ag>>8)-int(bg>>8)) + absInt(int(ab>>8)-int(bb>>8)); d > 40 {
				n++
			}
		}
	}
	return n
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
