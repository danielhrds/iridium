package waveform

import (
	"math"
	"time"
)

const (
	Bins     = 1024
	BaseSpan = 16 * time.Second
)

type Peak struct {
	Low, High int16
	RMS       uint16
}

func mergeRMS(a, b uint16) uint16 {
	if a == 0 && b == 0 {
		return 0
	}
	fa, fb := float64(a), float64(b)
	return uint16(math.Round(math.Sqrt(0.5 * (fa*fa + fb*fb))))
}

func (p Peak) Merge(other Peak) Peak {
	return Peak{
		Low:  min(p.Low, other.Low),
		High: max(p.High, other.High),
		RMS:  mergeRMS(p.RMS, other.RMS),
	}
}

type Tile [2 * Bins]Peak

func (t *Tile) Add(bin int, sample int16) {
	p := &t[Bins+bin]
	p.Low, p.High = min(p.Low, sample), max(p.High, sample)
	mag := int32(sample)
	if mag < 0 {
		mag = -mag
	}
	// Fallback RMS approximation when callers push raw samples without SetRMS.
	est := uint16(mag * 62 / 100)
	if est > p.RMS {
		p.RMS = est
	}
}

func (t *Tile) SetRMS(bin int, rms uint16) {
	t[Bins+bin].RMS = rms
}

func (t *Tile) Build() {
	for node := Bins - 1; node > 0; node-- {
		t[node] = t[2*node].Merge(t[2*node+1])
	}
}

func Join(left, right *Tile) *Tile {
	parent := new(Tile)
	for half, child := range [...]*Tile{left, right} {
		for bin := range Bins / 2 {
			parent[Bins+half*Bins/2+bin] = child[Bins+2*bin].Merge(child[Bins+2*bin+1])
		}
	}
	parent.Build()
	return parent
}

func (t *Tile) Range(from, to int) Peak {
	var peak Peak
	have := false
	for from, to = from+Bins, to+Bins; from < to; from, to = from/2, to/2 {
		if from&1 != 0 {
			if !have {
				peak, have = t[from], true
			} else {
				peak = peak.Merge(t[from])
			}
			from++
		}
		if to&1 != 0 {
			to--
			if !have {
				peak, have = t[to], true
			} else {
				peak = peak.Merge(t[to])
			}
		}
	}
	return peak
}
