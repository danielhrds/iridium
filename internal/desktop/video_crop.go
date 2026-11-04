package desktop

import "math"

type videoProjection struct {
	origin, xAxis, yAxis videoPoint
}

func projectSource(corners [4]videoPoint, width, height int) videoProjection {
	return videoProjection{
		origin: corners[0],
		xAxis:  videoPoint{(corners[1].X - corners[0].X) / float64(width), (corners[1].Y - corners[0].Y) / float64(width)},
		yAxis:  videoPoint{(corners[3].X - corners[0].X) / float64(height), (corners[3].Y - corners[0].Y) / float64(height)},
	}
}

func (p videoProjection) at(source videoPoint) videoPoint {
	return videoPoint{p.origin.X + p.xAxis.X*source.X + p.yAxis.X*source.Y, p.origin.Y + p.xAxis.Y*source.X + p.yAxis.Y*source.Y}
}

func (p videoProjection) sourceAt(screen videoPoint) videoPoint {
	x, y := screen.X-p.origin.X, screen.Y-p.origin.Y
	determinant := p.xAxis.X*p.yAxis.Y - p.xAxis.Y*p.yAxis.X
	return videoPoint{(x*p.yAxis.Y - y*p.yAxis.X) / determinant, (y*p.xAxis.X - x*p.xAxis.Y) / determinant}
}

type cropRect struct {
	Left, Top, Right, Bottom int
}

func fullCrop(width, height int) cropRect { return cropRect{Right: width, Bottom: height} }

func (r cropRect) contains(p videoPoint) bool {
	return p.X >= float64(r.Left) && p.X <= float64(r.Right) && p.Y >= float64(r.Top) && p.Y <= float64(r.Bottom)
}

func (r cropRect) corners() [4]videoPoint {
	return [4]videoPoint{{float64(r.Left), float64(r.Top)}, {float64(r.Right), float64(r.Top)}, {float64(r.Right), float64(r.Bottom)}, {float64(r.Left), float64(r.Bottom)}}
}

func (r cropRect) handles() [8]videoPoint {
	l, t, rr, b := float64(r.Left), float64(r.Top), float64(r.Right), float64(r.Bottom)
	return [8]videoPoint{{l, t}, {(l + rr) / 2, t}, {rr, t}, {rr, (t + b) / 2}, {rr, b}, {(l + rr) / 2, b}, {l, b}, {l, (t + b) / 2}}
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

func hitCrop(mouse videoPoint, r cropRect, projection videoProjection, width, height int, radius float64) cropHandle {
	opposite := projection.at(videoPoint{float64(width), float64(height)})
	if mouse.X < min(projection.origin.X, opposite.X) || mouse.X > max(projection.origin.X, opposite.X) || mouse.Y < min(projection.origin.Y, opposite.Y) || mouse.Y > max(projection.origin.Y, opposite.Y) {
		return 0
	}
	best, distance := cropHandle(0), radius*radius
	for i, source := range r.handles() {
		p := projection.at(source)
		dx, dy := p.X-mouse.X, p.Y-mouse.Y
		if squared := dx*dx + dy*dy; squared <= distance {
			best, distance = cropHandleEdges[i], squared
		}
	}
	if best == 0 && r.contains(projection.sourceAt(mouse)) {
		return cropMove
	}
	return best
}

func dragCrop(start cropRect, delta videoPoint, edge cropHandle, width, height int) cropRect {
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
