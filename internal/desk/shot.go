package desk

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"strconv"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Shot is how a screenshot's pixels map back to the desktop:
// logical = Crop origin + pixel / Scale.
type Shot struct {
	Crop  proto.DeskRect
	Scale float64
}

// Logical maps a pixel of the shot's image to a logical point.
func (s Shot) Logical(p proto.DeskPoint) proto.DeskPoint {
	return proto.DeskPoint{X: s.Crop.X + p.X/s.Scale, Y: s.Crop.Y + p.Y/s.Scale}
}

// Inside reports whether a pixel lies on the shot's image.
func (s Shot) Inside(p proto.DeskPoint) bool {
	return p.X >= 0 && p.Y >= 0 && p.X < s.Crop.W*s.Scale && p.Y < s.Crop.H*s.Scale
}

// LayoutOf builds a layout from its screens; Box is their union.
func LayoutOf(screens []proto.DeskScreen) proto.DeskLayout {
	l := proto.DeskLayout{Screens: screens}
	if len(screens) == 0 {
		return l
	}
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range screens {
		r := s.Rect
		x0, y0 = math.Min(x0, r.X), math.Min(y0, r.Y)
		x1, y1 = math.Max(x1, r.X+r.W), math.Max(y1, r.Y+r.H)
	}
	l.Box = proto.DeskRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	return l
}

// ScreenAt names the screen a logical point lies on, "" when none.
func ScreenAt(l proto.DeskLayout, p proto.DeskPoint) string {
	for _, s := range l.Screens {
		r := s.Rect
		if p.X >= r.X && p.Y >= r.Y && p.X < r.X+r.W && p.Y < r.Y+r.H {
			return s.Name
		}
	}
	return ""
}

// PickScreen finds a screen by name or 1-based index.
func PickScreen(l proto.DeskLayout, sel string) (proto.DeskScreen, error) {
	for _, s := range l.Screens {
		if strings.EqualFold(s.Name, sel) {
			return s, nil
		}
	}
	if n, err := strconv.Atoi(sel); err == nil && n >= 1 && n <= len(l.Screens) {
		return l.Screens[n-1], nil
	}
	return proto.DeskScreen{}, fmt.Errorf("没有屏幕 %q, 有: %s", sel, ScreenNames(l))
}

// ScreenNames lists the screens for an error message.
func ScreenNames(l proto.DeskLayout) string {
	var n []string
	for i, s := range l.Screens {
		n = append(n, fmt.Sprintf("%d=%s", i+1, s.Name))
	}
	return strings.Join(n, ", ")
}

// Intersect clips a to b; ok is false when nothing is left.
func Intersect(a, b proto.DeskRect) (proto.DeskRect, bool) {
	x0, y0 := math.Max(a.X, b.X), math.Max(a.Y, b.Y)
	x1, y1 := math.Min(a.X+a.W, b.X+b.W), math.Min(a.Y+a.H, b.Y+b.H)
	if x1-x0 < 1 || y1-y0 < 1 {
		return proto.DeskRect{}, false
	}
	return proto.DeskRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, true
}

// MaxSide is the longest side a shot gets when the request names no scale.
const MaxSide = 1920

// PickScale is image pixels per logical pixel: the one asked for, or the
// largest that keeps the longest side within MaxSide; never above what the
// capture holds (full is its pixels per logical pixel).
func PickScale(crop proto.DeskRect, asked, full float64) float64 {
	s := asked
	if s <= 0 {
		s = MaxSide / math.Max(crop.W, crop.H)
	}
	return math.Min(s, full)
}

// Render crops a desktop capture to crop (logical) and scales it to scale
// image pixels per logical pixel; box is what the capture covers.
func Render(img image.Image, box, crop proto.DeskRect, scale float64) ([]byte, int, int, error) {
	b := img.Bounds()
	f := float64(b.Dx()) / box.W
	if fy := float64(b.Dy()) / box.H; math.Abs(f-fy) > 0.02*f {
		return nil, 0, 0, fmt.Errorf("截图 %dx%d 与桌面 %.0fx%.0f 比例不一致", b.Dx(), b.Dy(), box.W, box.H)
	}
	src := image.Rect(
		b.Min.X+int(math.Round((crop.X-box.X)*f)), b.Min.Y+int(math.Round((crop.Y-box.Y)*f)),
		b.Min.X+int(math.Round((crop.X-box.X+crop.W)*f)), b.Min.Y+int(math.Round((crop.Y-box.Y+crop.H)*f)),
	).Intersect(b)
	w, h := int(math.Round(crop.W*scale)), int(math.Round(crop.H*scale))
	if src.Empty() || w < 1 || h < 1 {
		return nil, 0, 0, fmt.Errorf("截图区域是空的")
	}
	out := shrink(toRGBA(img, src), w, h)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 82}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}

func toRGBA(img image.Image, r image.Rectangle) *image.RGBA {
	if m, ok := img.(*image.RGBA); ok {
		return m.SubImage(r).(*image.RGBA)
	}
	m := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(m, m.Bounds(), img, r.Min, draw.Src)
	return m
}

// shrink resizes by averaging the source area under each output pixel, which
// keeps thin text legible when going down; going up it repeats pixels.
func shrink(src *image.RGBA, w, h int) *image.RGBA {
	sb := src.Bounds()
	if sb.Dx() == w && sb.Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	fx, fy := float64(sb.Dx())/float64(w), float64(sb.Dy())/float64(h)
	for y := 0; y < h; y++ {
		y0 := sb.Min.Y + int(float64(y)*fy)
		y1 := max(y0+1, sb.Min.Y+int(float64(y+1)*fy))
		for x := 0; x < w; x++ {
			x0 := sb.Min.X + int(float64(x)*fx)
			x1 := max(x0+1, sb.Min.X+int(float64(x+1)*fx))
			var r, g, b, a, n uint32
			for yy := y0; yy < y1 && yy < sb.Max.Y; yy++ {
				i := src.PixOffset(x0, yy)
				for xx := x0; xx < x1 && xx < sb.Max.X; xx++ {
					p := src.Pix[i : i+4 : i+4]
					r, g, b, a = r+uint32(p[0]), g+uint32(p[1]), b+uint32(p[2]), a+uint32(p[3])
					n++
					i += 4
				}
			}
			if n == 0 {
				continue
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(b/n), uint8(a/n)
		}
	}
	return dst
}
