package videogeometry

import (
	"image"
	"math"
)

type Point struct{ X, Y float64 }

type Rect struct{ Left, Top, Right, Bottom float64 }

func (r Rect) Width() float64  { return r.Right - r.Left }
func (r Rect) Height() float64 { return r.Bottom - r.Top }

func (r Rect) valid() bool {
	return finite(r.Left) && finite(r.Top) && finite(r.Right) && finite(r.Bottom) && r.Width() > 0 && r.Height() > 0
}

func (r Rect) Contains(p Point) bool {
	return r.valid() && p.X >= r.Left && p.X <= r.Right && p.Y >= r.Top && p.Y <= r.Bottom
}

func (r Rect) Corners() [4]Point {
	return [4]Point{{r.Left, r.Top}, {r.Right, r.Top}, {r.Right, r.Bottom}, {r.Left, r.Bottom}}
}

func (r Rect) Intersect(other Rect) Rect {
	result := Rect{max(r.Left, other.Left), max(r.Top, other.Top), min(r.Right, other.Right), min(r.Bottom, other.Bottom)}
	if !r.valid() || !other.valid() || !result.valid() {
		return Rect{}
	}
	return result
}

func EnclosingPixels(r Rect, width, height int) (image.Rectangle, bool) {
	if width <= 0 || height <= 0 || !r.valid() {
		return image.Rectangle{}, false
	}
	r = r.Intersect(Rect{Right: float64(width), Bottom: float64(height)})
	if !r.valid() {
		return image.Rectangle{}, false
	}
	right, bottom := width, height
	if r.Right < float64(width) {
		right = int(math.Ceil(r.Right))
	}
	if r.Bottom < float64(height) {
		bottom = int(math.Ceil(r.Bottom))
	}
	return image.Rect(int(math.Floor(r.Left)), int(math.Floor(r.Top)), right, bottom), true
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
