package videogeometry

import (
	"image"
	"math"
)

type FrameLayout struct {
	Size    image.Point
	Content image.Rectangle
}

func LayoutFrame(source Source, transform Transform, size image.Point, alignment int) (FrameLayout, bool) {
	frame := FrameLayout{Size: size}
	if alignment < 1 || size.X < alignment || size.Y < alignment || size.X%alignment != 0 || size.Y%alignment != 0 {
		return frame, false
	}
	bounds := Rect{Right: float64(size.X), Bottom: float64(size.Y)}
	projection, ok := Project(source, transform, bounds, bounds)
	if !ok {
		return frame, false
	}
	w, h := math.Round(projection.Content.Width()), math.Round(projection.Content.Height())
	if w > math.MaxInt32 || h > math.MaxInt32 {
		return frame, false
	}
	width, height := int(w), int(h)
	if transform.Mode == Fill {
		width, height = (width+alignment-1)/alignment*alignment, (height+alignment-1)/alignment*alignment
	} else {
		width, height = width/alignment*alignment, height/alignment*alignment
	}
	if width < alignment || height < alignment {
		return frame, false
	}
	x, y := (size.X-width)/2/alignment*alignment, (size.Y-height)/2/alignment*alignment
	frame.Content = image.Rect(x, y, x+width, y+height)
	return frame, true
}

func (f FrameLayout) Project(source Source, transform Transform, viewport, clip Rect) (Projection, bool) {
	canvas, ok := Project(Source{Width: f.Size.X, Height: f.Size.Y, PixelAspect: 1}, Transform{}, viewport, clip)
	if !ok || f.Content.Empty() {
		return Projection{}, false
	}
	low := canvas.ToScreen(Point{X: float64(f.Content.Min.X), Y: float64(f.Content.Min.Y)})
	high := canvas.ToScreen(Point{X: float64(f.Content.Max.X), Y: float64(f.Content.Max.Y)})
	content := Rect{Left: low.X, Top: low.Y, Right: high.X, Bottom: high.Y}
	transform.Mode = Stretch
	return Project(source, transform, content, canvas.Content.Intersect(clip))
}
