package desktop

import (
	"math"
	"testing"
)

func TestCropSourceProjectionAndHandles(t *testing.T) {
	const width, height = 1920, 1082
	area := cropRect{96, 108, 1152, 757}
	for _, aspect := range []float64{float64(width) / height, float64(width) / height * 4 / 3} {
		for _, rotation := range []int{0, 90, 180, 270} {
			corners, ok := fitVideo(713, 319, aspect, rotation)
			if !ok {
				t.Fatal("source fit failed")
			}
			projection := projectSource(corners, width, height)
			for _, source := range area.corners() {
				got := projection.sourceAt(projection.at(source))
				if math.Abs(got.X-source.X) > 1e-9 || math.Abs(got.Y-source.Y) > 1e-9 {
					t.Fatalf("rotation %d: source point changed from %+v to %+v", rotation, source, got)
				}
			}
			for _, r := range []cropRect{area, fullCrop(width, height)} {
				for i, source := range r.handles() {
					if got := hitCrop(projection.at(source), r, projection, width, height, 6); got != cropHandleEdges[i] {
						t.Errorf("rotation %d, area %+v, handle %d: %d, want %d", rotation, r, i, got, cropHandleEdges[i])
					}
				}
			}
			if got := hitCrop(projection.at(videoPoint{500, 400}), area, projection, width, height, 6); got != cropMove {
				t.Fatal("crop interior did not select movement")
			}
			for _, source := range []videoPoint{{-1, 0}, {0, -1}, {width + 1, height}, {width, height + 1}, {1500, 900}} {
				if hitCrop(projection.at(source), area, projection, width, height, 6) != 0 {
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
		delta videoPoint
		want  cropRect
	}{
		{cropLeft | cropTop, videoPoint{37.4, -24.4}, cropRect{133, 84, 1152, 757}},
		{cropRight | cropBottom, videoPoint{5000, 5000}, cropRect{96, 108, 1920, 1082}},
		{cropLeft | cropBottom, videoPoint{-5000, -5000}, cropRect{0, 108, 1152, 109}},
		{cropRight | cropTop, videoPoint{-5000, 5000}, cropRect{96, 756, 97, 757}},
		{cropMove, videoPoint{5000, -5000}, cropRect{864, 0, 1920, 649}},
		{cropMove, videoPoint{-5000, 5000}, cropRect{0, 433, 1056, 1082}},
		{0, videoPoint{50, 50}, start},
	} {
		if got := dragCrop(start, tc.delta, tc.edge, 1920, 1082); got != tc.want {
			t.Errorf("edge %d: %+v, want %+v", tc.edge, got, tc.want)
		}
	}
}
