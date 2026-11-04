package waveform

import "time"

const (
	Bins     = 1024
	BaseSpan = 16 * time.Second
)

type Peak struct{ Low, High int16 }

func (p Peak) Merge(other Peak) Peak {
	return Peak{Low: min(p.Low, other.Low), High: max(p.High, other.High)}
}

type Tile [2 * Bins]Peak

func (t *Tile) Add(bin int, sample int16) {
	p := &t[Bins+bin]
	p.Low, p.High = min(p.Low, sample), max(p.High, sample)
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
	for from, to = from+Bins, to+Bins; from < to; from, to = from/2, to/2 {
		if from&1 != 0 {
			peak = peak.Merge(t[from])
			from++
		}
		if to&1 != 0 {
			to--
			peak = peak.Merge(t[to])
		}
	}
	return peak
}
