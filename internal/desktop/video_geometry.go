package desktop

import "math"

type videoPoint struct{ X, Y float64 }

// fitVideo maps original-source corners into a centered, aspect-correct viewport.
func fitVideo(width, height, aspect float64, rotation int) ([4]videoPoint, bool) {
	var corners [4]videoPoint
	if width <= 0 || height <= 0 || aspect <= 0 || math.IsNaN(width+height+aspect) || math.IsInf(width+height+aspect, 0) || rotation%90 != 0 {
		return corners, false
	}
	turns := (rotation/90%4 + 4) % 4
	if turns%2 != 0 {
		aspect = 1 / aspect
	}
	w, h := width, width/aspect
	if h > height {
		h = height
		w = h * aspect
	}
	left, top := (width-w)/2, (height-h)/2
	source := [4]videoPoint{{0, 0}, {1, 0}, {1, 1}, {0, 1}}
	for i, p := range source {
		for turn := 0; turn < turns; turn++ {
			p = videoPoint{1 - p.Y, p.X}
		}
		corners[i] = videoPoint{left + p.X*w, top + p.Y*h}
	}
	return corners, true
}
