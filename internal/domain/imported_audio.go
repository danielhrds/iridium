package domain

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"time"
)

const (
	MaxImportedAudio      = 8
	MaxImportedAudioClips = 64
)

type AudioReference struct {
	Path         string        `json:"path"`
	Offset       time.Duration `json:"offset_ns"`
	ID           uint64        `json:"clip_id,omitempty"`
	Track        uint64        `json:"track_id,omitempty"`
	SourceStart  time.Duration `json:"source_start_ns,omitempty"`
	SourceEnd    time.Duration `json:"source_end_ns,omitempty"`
	Muted        bool          `json:"muted,omitempty"`
	GainDB       int           `json:"gain_db,omitempty"`
	SourceStream int           `json:"source_stream"`
	Detached     bool          `json:"detached,omitempty"`
}

type ImportedAudio struct {
	AudioReference
	Stream   int
	Duration time.Duration
}

func (a ImportedAudio) Out() time.Duration {
	if a.SourceEnd != 0 {
		return a.SourceEnd
	}
	return a.Duration
}

func (a ImportedAudio) Length() time.Duration { return a.Out() - a.SourceStart }
func (a ImportedAudio) End() time.Duration    { return a.Offset + a.Length() }

func (a ImportedAudio) Validate() error {
	if a.Path == "" || a.Stream < 0 || a.SourceStream < -1 || a.Duration <= 0 || a.SourceStart < 0 || a.Out() <= a.SourceStart || a.Out() > a.Duration ||
		a.Offset > math.MaxInt64-a.Length() || a.GainDB < MinCombinedAudioGainDB || a.GainDB > MaxCombinedAudioGainDB {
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
	Track    uint64        `json:"track_id,omitempty"`
	Muted    bool          `json:"muted,omitempty"`
	GainDB   int           `json:"gain_db,omitempty"`
}

func (a ImportedAudio) Slice(start, end time.Duration) (AudioSlice, bool) {
	left, right := max(start, a.Offset), min(end, a.End())
	if left >= right {
		return AudioSlice{}, false
	}
	return AudioSlice{Path: a.Path, Stream: a.Stream, Start: a.SourceStart + (left - a.Offset), End: a.SourceStart + (right - a.Offset),
		Position: left - start, Track: a.Track, Muted: a.Muted, GainDB: a.GainDB}, true
}

func (a AudioSlice) TimelineEnd() time.Duration { return a.Position + (a.End - a.Start) }

func (a AudioSlice) Validate() error {
	if a.Path == "" || a.Stream < 0 || a.Start < 0 || a.End <= a.Start || a.Position < 0 || a.Position > math.MaxInt64-(a.End-a.Start) ||
		a.GainDB < MinCombinedAudioGainDB || a.GainDB > MaxCombinedAudioGainDB {
		return errors.New("invalid external audio range or timeline position")
	}
	return nil
}

func GroupAudioSlices(inputs []AudioSlice) [][]AudioSlice {
	var groups [][]AudioSlice
	tracks := make(map[uint64]int)
	for _, audio := range inputs {
		index, found := tracks[audio.Track]
		if !found || audio.Track == 0 {
			index = len(groups)
			groups = append(groups, nil)
			tracks[audio.Track] = index
		}
		groups[index] = append(groups[index], audio)
	}
	for _, group := range groups {
		slices.SortStableFunc(group, func(a, b AudioSlice) int { return cmp.Compare(a.Position, b.Position) })
	}
	return groups
}
