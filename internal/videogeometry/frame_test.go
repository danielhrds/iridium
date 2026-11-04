package videogeometry

import (
	"image"
	"testing"
)

func TestOutputFrameLayout(t *testing.T) {
	source := Source{Width: 160, Height: 96, PixelAspect: 1}
	transform := Transform{Crop: Rect{Left: 10, Top: 8, Right: 138, Bottom: 72}}
	viewport := Rect{Left: 10, Top: 20, Right: 410, Bottom: 348}
	clip := Rect{Left: 30, Top: 20, Right: 400, Bottom: 330}
	for _, test := range []struct {
		mode    ScaleMode
		content image.Rectangle
		visible Rect
		padded  Rect
	}{
		{Fit, image.Rect(0, 16, 100, 66), Rect{Left: 30, Top: 84, Right: 400, Bottom: 284}, Rect{Left: 30, Top: 120, Right: 400, Bottom: 320}},
		{Fill, image.Rect(-32, 0, 132, 82), clip, Rect{Left: 30, Top: 56, Right: 400, Bottom: 330}},
		{Stretch, image.Rect(0, 0, 100, 82), clip, Rect{Left: 30, Top: 56, Right: 400, Bottom: 330}},
	} {
		transform.Mode = test.mode
		frame, ok := LayoutFrame(source, transform, image.Pt(100, 82), 2)
		if !ok || frame.Content != test.content {
			t.Fatalf("mode %d: %+v, want %+v", test.mode, frame, test.content)
		}
		projection, ok := frame.Project(source, transform, viewport, clip)
		if !ok || projection.Visible != test.visible {
			t.Fatalf("mode %d clipped output: %+v", test.mode, projection)
		}
		point := Point{X: 37, Y: 24}
		if got := projection.ToSource(projection.ToScreen(point)); !nearPoint(got, point) {
			t.Fatalf("output projection lost source coordinates: %+v", got)
		}
		resized := viewport
		resized.Bottom += 72
		projection, ok = frame.Project(source, transform, resized, clip)
		if !ok || projection.Visible != test.padded || !nearPoint(projection.ToSource(projection.ToScreen(point)), point) {
			t.Fatalf("panel resize changed output framing or hit testing: %+v", projection)
		}
	}
	for _, size := range []image.Point{{}, {99, 82}, {100, -2}, {2, 8192}} {
		transform.Mode = Fit
		if _, ok := LayoutFrame(source, transform, size, 2); ok {
			t.Fatalf("accepted invalid or unrepresentable output size: %+v", size)
		}
	}
}
