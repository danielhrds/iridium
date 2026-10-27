package desktop

import (
	"errors"
	"time"

	"video-editor/internal/domain"
)

type selectionEdge uint8

const (
	selectionNone selectionEdge = iota
	selectionIn
	selectionOut
)

type rangeSelection struct {
	interval domain.TimeRange
	duration time.Duration
}

func selectionTimestamp(value time.Duration) domain.Timestamp {
	return domain.Timestamp{Ticks: int64(value), TimeBase: domain.Rational{Numerator: 1, Denominator: int64(time.Second)}}
}

func (s rangeSelection) ready() bool           { return s.duration > 0 }
func (s rangeSelection) start() time.Duration  { return time.Duration(s.interval.Start.Ticks) }
func (s rangeSelection) end() time.Duration    { return time.Duration(s.interval.End.Ticks) }
func (s rangeSelection) length() time.Duration { return s.end() - s.start() }

func (s *rangeSelection) set(start, end time.Duration) error {
	if !s.ready() {
		return errors.New("Open a video with a known duration first.")
	}
	interval := domain.TimeRange{Start: selectionTimestamp(start), End: selectionTimestamp(end)}
	if err := interval.Validate(selectionTimestamp(s.duration)); err != nil {
		return errors.New("Keep In before Out, within the video.")
	}
	s.interval = interval
	return nil
}

func (s *rangeSelection) setEdge(edge selectionEdge, position time.Duration) error {
	if edge == selectionIn {
		return s.set(position, s.end())
	}
	return s.set(s.start(), position)
}

func (s *rangeSelection) updateDuration(duration time.Duration) {
	if duration <= 0 || duration == s.duration {
		return
	}
	start, end, previous := s.start(), s.end(), s.duration
	s.duration = duration
	if previous == 0 || start >= duration {
		start, end = 0, duration
	} else if end == previous || end > duration {
		end = duration
	}
	_ = s.set(start, end)
}

func (s *rangeSelection) drag(edge selectionEdge, position time.Duration) {
	if !s.ready() {
		return
	}
	minimum := min(time.Millisecond, s.duration)
	if edge == selectionIn {
		position = max(0, min(position, s.end()-minimum))
		if position == s.start() {
			return
		}
	} else {
		position = min(s.duration, max(position, s.start()+minimum))
		if position == s.end() {
			return
		}
	}
	_ = s.setEdge(edge, position)
}
