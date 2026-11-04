package domain

import (
	"errors"
	"math"
	"time"
)

const MaxImportedAudio = 8

type AudioReference struct {
	Path   string        `json:"path"`
	Offset time.Duration `json:"offset_ns"`
}

type ImportedAudio struct {
	AudioReference
	Stream   int
	Duration time.Duration
}

func (a ImportedAudio) End() time.Duration { return a.Offset + a.Duration }

func (a ImportedAudio) Validate() error {
	if a.Path == "" || a.Stream < 0 || a.Duration <= 0 || a.Offset > math.MaxInt64-a.Duration {
		return errors.New("invalid imported audio file or timeline position")
	}
	return nil
}

type AudioSlice struct {
	Path     string        `json:"path"`
	Stream   int           `json:"stream"`
	Start    time.Duration `json:"start_ns"`
	End      time.Duration `json:"end_ns"`
	Position time.Duration `json:"position_ns"`
}

func (a ImportedAudio) Slice(start, end time.Duration) (AudioSlice, bool) {
	left, right := max(start, a.Offset), min(end, a.End())
	if left >= right {
		return AudioSlice{}, false
	}
	return AudioSlice{Path: a.Path, Stream: a.Stream, Start: left - a.Offset, End: right - a.Offset, Position: left - start}, true
}

func (a AudioSlice) TimelineEnd() time.Duration { return a.Position + (a.End - a.Start) }

func (a AudioSlice) Validate() error {
	if a.Path == "" || a.Stream < 0 || a.Start < 0 || a.End <= a.Start || a.Position < 0 || a.Position > math.MaxInt64-(a.End-a.Start) {
		return errors.New("invalid external audio range or timeline position")
	}
	return nil
}
