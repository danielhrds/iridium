package desktop

import (
	"math"
	"testing"

	"video-editor/internal/videogeometry"
)

func TestCropSourceProjectionAndHandles(t *testing.T) {
	const width, height = 1920, 1082
	area := cropRect{96, 108, 1152, 757}
	for _, aspect := range []float64{float64(width) / height, float64(width) / height * 4 / 3} {
		for _, rotation := range []int{0, 90, 180, 270} {
			viewport := videogeometry.Rect{Right: 713, Bottom: 319}
			projection, ok := videogeometry.Project(videogeometry.Source{Width: width, Height: height, PixelAspect: aspect * height / width, RotationCW: rotation}, videogeometry.Transform{}, viewport, viewport)
			if !ok {
				t.Fatal("source fit failed")
			}
			for _, source := range area.bounds().Corners() {
				got := projection.ToSource(projection.ToScreen(source))
				if math.Abs(got.X-source.X) > 1e-9 || math.Abs(got.Y-source.Y) > 1e-9 {
					t.Fatalf("rotation %d: source point changed from %+v to %+v", rotation, source, got)
				}
			}
			for _, r := range []cropRect{area, fullCrop(width, height)} {
				for i, source := range r.handles() {
					center := projection.ToScreen(source)
					if got := hitCrop(center, r, projection, 6); got != cropHandleEdges[i] {
						t.Errorf("rotation %d, area %+v, handle %d: %d, want %d", rotation, r, i, got, cropHandleEdges[i])
					}
					imageCenter := projection.ToScreen(videogeometry.Point{X: width / 2, Y: height / 2})
					dx, dy := center.X-imageCenter.X, center.Y-imageCenter.Y
					length := math.Hypot(dx, dy)
					outer := videogeometry.Point{X: center.X + 3*dx/length, Y: center.Y + 3*dy/length}
					if viewport.Contains(outer) && hitCrop(outer, r, projection, 6) != cropHandleEdges[i] {
						t.Errorf("rotation %d, area %+v, handle %d lost its visible outer hit area", rotation, r, i)
					}
				}
			}
			clipped, ok := videogeometry.Project(videogeometry.Source{Width: width, Height: height, PixelAspect: aspect * height / width, RotationCW: rotation}, videogeometry.Transform{}, viewport, videogeometry.Rect{Right: viewport.Right / 2, Bottom: viewport.Bottom})
			if !ok {
				t.Fatal("clipped source projection failed")
			}
			for _, source := range fullCrop(width, height).handles() {
				point := clipped.ToScreen(source)
				if !clipped.Hit(point) && hitCrop(point, fullCrop(width, height), clipped, 6) != 0 {
					t.Fatal("a clipped handle acquired crop input")
				}
			}
			if got := hitCrop(projection.ToScreen(videogeometry.Point{X: 500, Y: 400}), area, projection, 6); got != cropMove {
				t.Fatal("crop interior did not select movement")
			}
			for _, source := range []videogeometry.Point{{X: -1}, {Y: -1}, {X: width + 1, Y: height}, {X: width, Y: height + 1}, {X: 1500, Y: 900}} {
				if hitCrop(projection.ToScreen(source), area, projection, 6) != 0 {
					t.Fatal("letterbox or outside selection started a crop drag")
				}
			}
		}
	}
}

func TestCropDragPixelBounds(t *testing.T) {
	start := cropRect{96, 108, 1152, 757}
	for _, tc := range []struct {
		edge  cropHandle
		delta videogeometry.Point
		want  cropRect
	}{
		{cropLeft | cropTop, videogeometry.Point{X: 37.4, Y: -24.4}, cropRect{133, 84, 1152, 757}},
		{cropRight | cropBottom, videogeometry.Point{X: 5000, Y: 5000}, cropRect{96, 108, 1920, 1082}},
		{cropLeft | cropBottom, videogeometry.Point{X: -5000, Y: -5000}, cropRect{0, 108, 1152, 109}},
		{cropRight | cropTop, videogeometry.Point{X: -5000, Y: 5000}, cropRect{96, 756, 97, 757}},
		{cropMove, videogeometry.Point{X: 5000, Y: -5000}, cropRect{864, 0, 1920, 649}},
		{cropMove, videogeometry.Point{X: -5000, Y: 5000}, cropRect{0, 433, 1056, 1082}},
		{0, videogeometry.Point{X: 50, Y: 50}, start},
	} {
		if got := dragCrop(start, tc.delta, tc.edge, 1920, 1082); got != tc.want {
			t.Errorf("edge %d: %+v, want %+v", tc.edge, got, tc.want)
		}
	}
}
