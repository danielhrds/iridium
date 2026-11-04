package videogeometry

import "image"

type ScaleMode uint8

const (
	Fit ScaleMode = iota
	Fill
	Stretch
)

type Source struct {
	Width, Height int
	PixelAspect   float64
	RotationCW    int
}

func (s Source) Bounds() Rect { return Rect{Right: float64(s.Width), Bottom: float64(s.Height)} }

type Transform struct {
	Crop         Rect
	QuarterTurns int
	// Flips use original-source axes before metadata and clockwise user rotations.
	FlipH, FlipV bool
	Mode         ScaleMode
}

type Orientation struct {
	QuarterTurns int
	FlipH        bool
}

func (t Transform) Orientation(rotationCW int) Orientation {
	turns := (rotationCW/90%4 + t.QuarterTurns%4) % 4
	if t.FlipV {
		turns += 2
	}
	if turns < 0 {
		turns += 4
	}
	return Orientation{QuarterTurns: turns % 4, FlipH: t.FlipH != t.FlipV}
}

type Projection struct {
	Domain, Content, Visible Rect
	origin, xAxis, yAxis     Point
	inverseX, inverseY       Point
	width, height            int
}

func Project(source Source, transform Transform, viewport, clip Rect) (Projection, bool) {
	if source.Width <= 0 || source.Height <= 0 || !finite(source.PixelAspect) || source.PixelAspect <= 0 || source.RotationCW%90 != 0 || !viewport.valid() || !clip.valid() || transform.Mode > Stretch {
		return Projection{}, false
	}
	domain := transform.Crop
	if domain == (Rect{}) {
		domain = source.Bounds()
	}
	if !domain.valid() || domain.Left < 0 || domain.Top < 0 || domain.Right > float64(source.Width) || domain.Bottom > float64(source.Height) {
		return Projection{}, false
	}
	orientation := transform.Orientation(source.RotationCW)
	turns := orientation.QuarterTurns
	aspect := domain.Width() * source.PixelAspect / domain.Height()
	if turns%2 != 0 {
		aspect = 1 / aspect
	}
	w, h := viewport.Width(), viewport.Width()/aspect
	if transform.Mode == Stretch {
		h = viewport.Height()
	} else if transform.Mode == Fit && h > viewport.Height() || transform.Mode == Fill && h < viewport.Height() {
		h = viewport.Height()
		w = h * aspect
	}
	if !finite(w) || !finite(h) || w <= 0 || h <= 0 {
		return Projection{}, false
	}
	a, b, c, d, x, y := 1.0, 0.0, 0.0, 1.0, 0.0, 0.0
	if orientation.FlipH {
		a, x = -1, 1
	}
	for range turns {
		a, b, c, d, x, y = -b, a, -d, c, 1-y, x
	}
	p := Projection{
		Domain: domain, width: source.Width, height: source.Height,
		origin: Point{viewport.Left + (viewport.Width()-w)/2 + x*w, viewport.Top + (viewport.Height()-h)/2 + y*h},
		xAxis:  Point{a * w / domain.Width(), b * h / domain.Width()},
		yAxis:  Point{c * w / domain.Height(), d * h / domain.Height()},
	}
	determinant := p.xAxis.X*p.yAxis.Y - p.xAxis.Y*p.yAxis.X
	if determinant == 0 || !finite(determinant) || !finite(p.origin.X) || !finite(p.origin.Y) {
		return Projection{}, false
	}
	p.inverseX = Point{p.yAxis.Y / determinant, -p.yAxis.X / determinant}
	p.inverseY = Point{-p.xAxis.Y / determinant, p.xAxis.X / determinant}
	if !finite(p.inverseX.X) || !finite(p.inverseX.Y) || !finite(p.inverseY.X) || !finite(p.inverseY.Y) {
		return Projection{}, false
	}
	p.Content = p.ScreenBounds(domain)
	if !p.Content.valid() {
		return Projection{}, false
	}
	p.Visible = p.Content.Intersect(viewport).Intersect(clip)
	return p, true
}

func (p Projection) ToScreen(source Point) Point {
	delta := p.ScreenVector(Point{source.X - p.Domain.Left, source.Y - p.Domain.Top})
	return Point{p.origin.X + delta.X, p.origin.Y + delta.Y}
}

func (p Projection) ScreenVector(source Point) Point {
	return Point{p.xAxis.X*source.X + p.yAxis.X*source.Y, p.xAxis.Y*source.X + p.yAxis.Y*source.Y}
}

func (p Projection) ToSource(screen Point) Point {
	x, y := screen.X-p.origin.X, screen.Y-p.origin.Y
	return Point{p.Domain.Left + p.inverseX.X*x + p.inverseX.Y*y, p.Domain.Top + p.inverseY.X*x + p.inverseY.Y*y}
}

func (p Projection) Corners(source Rect) [4]Point {
	points := source.Corners()
	for i := range points {
		points[i] = p.ToScreen(points[i])
	}
	return points
}

func (p Projection) ScreenBounds(source Rect) Rect {
	points := p.Corners(source)
	bounds := Rect{points[0].X, points[0].Y, points[0].X, points[0].Y}
	for _, point := range points[1:] {
		bounds.Left, bounds.Top = min(bounds.Left, point.X), min(bounds.Top, point.Y)
		bounds.Right, bounds.Bottom = max(bounds.Right, point.X), max(bounds.Bottom, point.Y)
	}
	return bounds
}

func (p Projection) Hit(screen Point) bool { return p.Visible.Contains(screen) }

func (p Projection) SourcePixels(screen Rect) (image.Rectangle, bool) {
	screen = screen.Intersect(p.Visible)
	if !screen.valid() {
		return image.Rectangle{}, false
	}
	a, b := p.ToSource(Point{screen.Left, screen.Top}), p.ToSource(Point{screen.Right, screen.Bottom})
	source := Rect{min(a.X, b.X), min(a.Y, b.Y), max(a.X, b.X), max(a.Y, b.Y)}.Intersect(p.Domain)
	return EnclosingPixels(source, p.width, p.height)
}
