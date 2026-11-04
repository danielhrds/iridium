package videogeometry

import (
	"image"
	"math"
	"testing"
)

func TestAsymmetricSourceTransform(t *testing.T) {
	viewport := Rect{17, 31, 820, 522}
	clip := Rect{43, 60, 790, 490}
	domain := Rect{193.2, 162.3, 1248.9, 811.5}
	rotationCorners := [4][4]int{{0, 1, 2, 3}, {1, 2, 3, 0}, {2, 3, 0, 1}, {3, 0, 1, 2}}
	horizontal := [4]int{1, 0, 3, 2}
	vertical := [4]int{3, 2, 1, 0}
	count := 0
	for _, pixelAspect := range []float64{1, 4.0 / 3} {
		for metadataTurn := range 4 {
			for userTurn := range 4 {
				for flips := range 4 {
					for _, mode := range []ScaleMode{Fit, Fill, Stretch} {
						source := Source{Width: 1920, Height: 1082, PixelAspect: pixelAspect, RotationCW: metadataTurn * 90}
						settings := Transform{Crop: domain, QuarterTurns: userTurn - 4, FlipH: flips&1 != 0, FlipV: flips&2 != 0, Mode: mode}
						p, ok := Project(source, settings, viewport, clip)
						if !ok {
							t.Fatalf("valid geometry rejected: %+v, %+v", source, settings)
						}
						turn := (metadataTurn + userTurn) % 4
						w, h := domain.Width()*pixelAspect, domain.Height()
						if turn%2 != 0 {
							w, h = h, w
						}
						scale := min(viewport.Width()/w, viewport.Height()/h)
						if mode == Fill {
							scale = max(viewport.Width()/w, viewport.Height()/h)
						}
						w, h = w*scale, h*scale
						if mode == Stretch {
							w, h = viewport.Width(), viewport.Height()
						}
						left, top := viewport.Left+(viewport.Width()-w)/2, viewport.Top+(viewport.Height()-h)/2
						display := [4]Point{{left, top}, {left + w, top}, {left + w, top + h}, {left, top + h}}
						for index, sourcePoint := range domain.Corners() {
							corner := index
							if settings.FlipH {
								corner = horizontal[corner]
							}
							if settings.FlipV {
								corner = vertical[corner]
							}
							want := display[rotationCorners[turn][corner]]
							got := p.ToScreen(sourcePoint)
							if !nearPoint(got, want) || !nearPoint(p.ToSource(want), sourcePoint) {
								t.Fatalf("corner %d, source=%+v, settings=%+v: got %+v, want %+v", index, source, settings, got, want)
							}
						}
						for _, sourcePoint := range []Point{{0, 0}, {1919, 1081}, {513.7, 397.2}} {
							if !nearPoint(p.ToSource(p.ToScreen(sourcePoint)), sourcePoint) {
								t.Fatalf("source round trip changed %+v", sourcePoint)
							}
						}
						for _, pointer := range []Point{{42, 250}, {500, 59}, {791, 250}, {500, 491}, {400, 260}} {
							visible := pointer.X >= max(left, clip.Left) && pointer.X <= min(left+w, clip.Right) && pointer.Y >= max(top, clip.Top) && pointer.Y <= min(top+h, clip.Bottom)
							if p.Hit(pointer) != visible {
								t.Fatalf("wrong visible hit for %+v: %+v", pointer, p.Visible)
							}
						}
						count++
					}
				}
			}
		}
	}
	t.Logf("%d crop/metadata/user-rotation/flip/scale/pixel-aspect combinations passed", count)
}

func TestReflectedCropGoldenCorners(t *testing.T) {
	source := Source{Width: 160, Height: 100, PixelAspect: 2, RotationCW: 90}
	view := Rect{17, 31, 617, 431}
	settings := Transform{Crop: Rect{20, 10, 120, 70}, FlipH: true, Mode: Stretch}
	p, ok := Project(source, settings, view, view)
	if !ok {
		t.Fatal("valid asymmetric crop rejected")
	}
	want := [4]Point{{617, 431}, {617, 31}, {17, 31}, {17, 431}}
	if got := p.Corners(settings.Crop); got != want {
		t.Fatalf("source-axis reflection after metadata rotation: %+v, want %+v", got, want)
	}
	if got, ok := p.SourcePixels(Rect{117, 71, 217, 151}); !ok || got != image.Rect(90, 50, 110, 60) {
		t.Fatalf("reflected/rotated inverse pixel bounds: %v, %t", got, ok)
	}
	settings.QuarterTurns = 1
	p, ok = Project(source, settings, view, view)
	want = [4]Point{{17, 431}, {617, 431}, {617, 31}, {17, 31}}
	if !ok || p.Corners(settings.Crop) != want {
		t.Fatal("metadata and user quarter turns did not compose")
	}
}

func TestVisibleSourcePixelBounds(t *testing.T) {
	source := Source{Width: 200, Height: 100, PixelAspect: 1}
	view := Rect{10, 20, 110, 120}
	p, ok := Project(source, Transform{Crop: Rect{20, 10, 140, 70}, Mode: Fill}, view, view)
	if !ok {
		t.Fatal("valid Fill rejected")
	}
	if got, ok := p.SourcePixels(view); !ok || got != image.Rect(50, 10, 110, 70) {
		t.Fatalf("Fill did not clip hidden source pixels: %v, %t", got, ok)
	}
	if _, ok := p.SourcePixels(Rect{110, 20, 140, 120}); ok {
		t.Fatal("invisible source pixels were selected")
	}
	for _, tc := range []struct {
		bounds Rect
		want   image.Rectangle
	}{
		{Rect{192, 162.3, 1248, 811.5}, image.Rect(192, 162, 1248, 812)},
		{Rect{-10, -5, 2000, 1100}, image.Rect(0, 0, 1920, 1082)},
		{Rect{1919.1, 1081.2, 1920, 1082}, image.Rect(1919, 1081, 1920, 1082)},
	} {
		if got, ok := EnclosingPixels(tc.bounds, 1920, 1082); !ok || got != tc.want {
			t.Fatalf("pixel enclosure for %+v: %v, want %v", tc.bounds, got, tc.want)
		}
	}
	for _, bounds := range []Rect{{}, {20, 10, 10, 20}, {1930, 0, 1940, 10}, {0, math.NaN(), 10, 20}} {
		if _, ok := EnclosingPixels(bounds, 1920, 1082); ok {
			t.Fatalf("invalid pixel bounds accepted: %+v", bounds)
		}
	}
}

func TestProjectionRejectsInvalidTransforms(t *testing.T) {
	view := Rect{Right: 400, Bottom: 300}
	source := Source{Width: 1920, Height: 1082, PixelAspect: 1}
	for _, invalid := range []Source{{Width: 0, Height: 1082, PixelAspect: 1}, {Width: 1920, Height: -1, PixelAspect: 1}, {Width: 1920, Height: 1082}, {Width: 1920, Height: 1082, PixelAspect: math.Inf(1)}, {Width: 1920, Height: 1082, PixelAspect: 1, RotationCW: 45}} {
		if _, ok := Project(invalid, Transform{}, view, view); ok {
			t.Fatalf("invalid source accepted: %+v", invalid)
		}
	}
	for _, settings := range []Transform{{Crop: Rect{10, 0, 0, 20}}, {Crop: Rect{-1, 0, 100, 100}}, {Crop: Rect{0, 0, 1921, 1082}}, {Crop: Rect{0, math.NaN(), 100, 100}}, {Mode: ScaleMode(255)}} {
		if _, ok := Project(source, settings, view, view); ok {
			t.Fatalf("invalid transform accepted: %+v", settings)
		}
	}
	p, ok := Project(source, Transform{}, view, Rect{500, 500, 600, 600})
	if !ok || p.Hit(Point{550, 550}) || p.Visible != (Rect{}) {
		t.Fatal("completely clipped viewport retained visible content")
	}
}

func nearPoint(a, b Point) bool { return math.Abs(a.X-b.X) < 1e-9 && math.Abs(a.Y-b.Y) < 1e-9 }

var benchmarkPoint Point

func BenchmarkProjection(b *testing.B) {
	source := Source{Width: 1920, Height: 1082, PixelAspect: 4.0 / 3, RotationCW: 90}
	settings := Transform{Crop: Rect{193.2, 162.3, 1248.9, 811.5}, QuarterTurns: 2, FlipH: true, Mode: Fill}
	view := Rect{17, 31, 820, 522}
	b.ReportAllocs()
	for b.Loop() {
		p, _ := Project(source, settings, view, view)
		benchmarkPoint = p.ToSource(p.ToScreen(Point{513.7, 397.2}))
	}
}
