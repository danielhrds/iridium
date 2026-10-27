package desktop

import (
	"math"
	"testing"
)

func TestFitVideo(t *testing.T) {
	for _, test := range []struct {
		rotation int
		want     [4]videoPoint
	}{
		{0, [4]videoPoint{{0, 37.5}, {400, 37.5}, {400, 262.5}, {0, 262.5}}},
		{90, [4]videoPoint{{284.375, 0}, {284.375, 300}, {115.625, 300}, {115.625, 0}}},
		{180, [4]videoPoint{{400, 262.5}, {0, 262.5}, {0, 37.5}, {400, 37.5}}},
		{-90, [4]videoPoint{{115.625, 300}, {115.625, 0}, {284.375, 0}, {284.375, 300}}},
	} {
		got, ok := fitVideo(400, 300, 16.0/9, test.rotation)
		if !ok || got != test.want {
			t.Errorf("rotation %d: %+v, want %+v", test.rotation, got, test.want)
		}
	}
	for _, aspect := range []float64{1920.0 / 1082, 4.0 / 3, 2, 0.5} {
		for rotation := 0; rotation < 360; rotation += 90 {
			corners, ok := fitVideo(713, 319, aspect, rotation)
			if !ok {
				t.Fatal("valid viewport rejected")
			}
			minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
			for _, p := range corners {
				minX = math.Min(minX, p.X)
				maxX = math.Max(maxX, p.X)
				minY = math.Min(minY, p.Y)
				maxY = math.Max(maxY, p.Y)
			}
			want := aspect
			if rotation%180 != 0 {
				want = 1 / aspect
			}
			if minX < 0 || minY < 0 || maxX > 713 || maxY > 319 || math.Abs((maxX-minX)/(maxY-minY)-want) > 1e-12 {
				t.Errorf("invalid fit: %+v", corners)
			}
		}
	}
}
func TestFitVideoRejectsInvalidGeometry(t *testing.T) {
	for _, test := range []struct {
		w, h, a float64
		r       int
	}{{0, 100, 1, 0}, {100, -1, 1, 0}, {100, 100, 0, 0}, {math.NaN(), 100, 1, 0}, {100, 100, math.Inf(1), 0}, {100, 100, 1, 45}} {
		if _, ok := fitVideo(test.w, test.h, test.a, test.r); ok {
			t.Errorf("accepted invalid geometry %+v", test)
		}
	}
}
