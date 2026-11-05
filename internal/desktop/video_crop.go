package desktop

import (
	"math"

	"video-editor/internal/videogeometry"
)

type cropRect struct {
	Left, Top, Right, Bottom int
}

func fullCrop(width, height int) cropRect { return cropRect{Right: width, Bottom: height} }

func (r cropRect) bounds() videogeometry.Rect {
	return videogeometry.Rect{Left: float64(r.Left), Top: float64(r.Top), Right: float64(r.Right), Bottom: float64(r.Bottom)}
}

func (r cropRect) handles() [8]videogeometry.Point {
	l, t, rr, b := float64(r.Left), float64(r.Top), float64(r.Right), float64(r.Bottom)
	return [8]videogeometry.Point{{X: l, Y: t}, {X: (l + rr) / 2, Y: t}, {X: rr, Y: t}, {X: rr, Y: (t + b) / 2}, {X: rr, Y: b}, {X: (l + rr) / 2, Y: b}, {X: l, Y: b}, {X: l, Y: (t + b) / 2}}
}

type cropHandle uint8

const (
	cropLeft cropHandle = 1 << iota
	cropRight
	cropTop
	cropBottom
	cropMove
)

var cropHandleEdges = [8]cropHandle{cropLeft | cropTop, cropTop, cropRight | cropTop, cropRight, cropRight | cropBottom, cropBottom, cropLeft | cropBottom, cropLeft}

func hitCrop(mouse videogeometry.Point, r cropRect, projection videogeometry.Projection, radius float64) cropHandle {
	best, distance := cropHandle(0), radius*radius
	for i, source := range r.handles() {
		p := projection.ToScreen(source)
		if !projection.Hit(p) {
			continue
		}
		dx, dy := p.X-mouse.X, p.Y-mouse.Y
		if squared := dx*dx + dy*dy; squared <= distance {
			best, distance = cropHandleEdges[i], squared
		}
	}
	if best == 0 && projection.Hit(mouse) && r.bounds().Contains(projection.ToSource(mouse)) {
		return cropMove
	}
	return best
}

func dragCrop(start cropRect, delta videogeometry.Point, edge cropHandle, width, height int) cropRect {
	if math.IsNaN(delta.X) || math.IsNaN(delta.Y) {
		return start
	}
	dx := int(math.Round(max(-float64(width), min(float64(width), delta.X))))
	dy := int(math.Round(max(-float64(height), min(float64(height), delta.Y))))
	if edge == cropMove {
		dx = max(-start.Left, min(width-start.Right, dx))
		dy = max(-start.Top, min(height-start.Bottom, dy))
		return cropRect{start.Left + dx, start.Top + dy, start.Right + dx, start.Bottom + dy}
	}
	r := start
	if edge&cropLeft != 0 {
		r.Left = max(0, min(start.Right-1, start.Left+dx))
	}
	if edge&cropRight != 0 {
		r.Right = max(start.Left+1, min(width, start.Right+dx))
	}
	if edge&cropTop != 0 {
		r.Top = max(0, min(start.Bottom-1, start.Top+dy))
	}
	if edge&cropBottom != 0 {
		r.Bottom = max(start.Top+1, min(height, start.Bottom+dy))
	}
	return r
}
