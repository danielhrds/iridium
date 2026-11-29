package desktop

import (
	"crypto/sha256"
	"math"
	"time"
)

type timelineMediaKey struct {
	identity   [sha256.Size]byte
	generation uint64
}

type timelineViewport struct {
	start time.Duration
	zoom  float64
}

func (v *timelineViewport) span(duration time.Duration) time.Duration {
	if duration <= 0 {
		v.start, v.zoom = 0, 1
		return 0
	}
	minimum := min(time.Millisecond, duration)
	v.zoom = max(1, min(v.zoom, float64(duration)/float64(minimum)))
	span := max(minimum, min(duration, time.Duration(math.Round(float64(duration)/v.zoom))))
	v.start = max(0, min(v.start, duration-span))
	return span
}

func (v *timelineViewport) setZoom(zoom, anchor float64, duration time.Duration) {
	previous := v.span(duration)
	anchor = max(0, min(anchor, 1))
	position := v.start + time.Duration(float64(previous)*anchor)
	v.zoom = zoom
	span := v.span(duration)
	v.start = max(0, min(position-time.Duration(float64(span)*anchor), duration-span))
}

func (v *timelineViewport) position(fraction float64, duration time.Duration) time.Duration {
	span := v.span(duration)
	return v.start + time.Duration(math.Round(float64(span)*max(0, min(fraction, 1))))
}

func timelineTickStep(minimum time.Duration) time.Duration {
	if minimum <= 1 {
		return 1
	}
	power := math.Pow10(int(math.Floor(math.Log10(float64(minimum)))))
	for _, multiplier := range [...]float64{1, 2, 5, 10} {
		step := power * multiplier
		if step >= float64(minimum) {
			if step >= float64(math.MaxInt64) {
				return time.Duration(math.MaxInt64)
			}
			return time.Duration(step)
		}
	}
	return minimum
}
