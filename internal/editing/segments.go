package editing

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"video-editor/internal/domain"
)

const historyLimit = 100

// Segments stores ordered, non-overlapping source ranges in nanoseconds.
// A nil sequence represents the unedited source. An explicitly empty sequence
// is a timeline from which all clips were deleted.
type Segments struct {
	items            []segment
	trackMutes       []int
	trackGains       []domain.AudioGain
	trackDetached    []int
	mutedClips       int
	gainClips        int
	detachedClips    int
	past, future     []segmentSnapshot
	total            time.Duration
	revision         uint64
	audioRevision    uint64
	imported         []domain.ImportedAudio
	importedRevision uint64
	nextAudioID      uint64
	updating         bool
	updateIndex      int
	updateSaved      bool
}

type segment struct {
	domain.TimeRange
	muted    []int
	gains    []domain.AudioGain
	detached []int
}

type historyScope uint8

const (
	historyVideo historyScope = iota
	historySourceAudio
	historyImportedAudio
)

type segmentSnapshot struct {
	items         []segment
	trackMutes    []int
	trackGains    []domain.AudioGain
	imported      []domain.ImportedAudio
	scope         historyScope
	trackDetached []int
}

func (s *Segments) Len() int                { return len(s.items) }
func (s *Segments) WholeSource() bool       { return s.items == nil }
func (s *Segments) Empty() bool             { return len(s.items) == 0 && !s.WholeSource() }
func (s *Segments) Duration() time.Duration { return s.total }
func (s *Segments) CanUndo() bool           { return len(s.past) > 0 }
func (s *Segments) CanRedo() bool           { return len(s.future) > 0 }
func (s *Segments) Ranges() []domain.TimeRange {
	if s.WholeSource() {
		return nil
	}
	ranges := make([]domain.TimeRange, len(s.items))
	for index, clip := range s.items {
		ranges[index] = clip.TimeRange
	}
	return ranges
}
func (s *Segments) Revision() uint64 { return s.revision }
func (s *Segments) At(index int) (start, end time.Duration) {
	r := s.items[index]
	return time.Duration(r.Start.Ticks), time.Duration(r.End.Ticks)
}

func timestamp(value time.Duration) domain.Timestamp {
	return domain.Timestamp{Ticks: int64(value), TimeBase: domain.Rational{Numerator: 1, Denominator: int64(time.Second)}}
}

func RestoreSegments(ranges []domain.TimeRange, duration time.Duration) (Segments, error) {
	segments := Segments{revision: 1}
	if ranges != nil {
		segments.items = make([]segment, len(ranges))
		for index, span := range ranges {
			segments.items[index].TimeRange = span
		}
	}
	sorted := slices.Clone(ranges)
	slices.SortFunc(sorted, func(a, b domain.TimeRange) int { return cmp.Compare(a.Start.Ticks, b.Start.Ticks) })
	var end int64
	for _, span := range sorted {
		if span.Start != timestamp(time.Duration(span.Start.Ticks)) || span.End != timestamp(time.Duration(span.End.Ticks)) ||
			span.Validate(timestamp(duration)) != nil || span.Start.Ticks < end {
			return Segments{}, errors.New("project contains invalid or overlapping kept ranges")
		}
		end = span.End.Ticks
	}
	segments.recount()
	return segments, nil
}

func (s *Segments) Validate(duration time.Duration) error {
	for _, r := range s.items {
		if err := r.Validate(timestamp(duration)); err != nil {
			return errors.New("A kept range is outside this video's duration. Update or remove it.")
		}
	}
	return nil
}

func (s *Segments) validateRange(start, end, duration time.Duration, except int) (domain.TimeRange, error) {
	r := domain.TimeRange{Start: timestamp(start), End: timestamp(end)}
	if duration <= 0 || r.Validate(timestamp(duration)) != nil {
		return domain.TimeRange{}, errors.New("Keep In before Out, within the video.")
	}
	for index, other := range s.items {
		if index != except && r.Start.Ticks < other.End.Ticks && other.Start.Ticks < r.End.Ticks {
			return domain.TimeRange{}, errors.New("This selection overlaps a kept range.")
		}
	}
	return r, nil
}

func (s *Segments) Add(start, end, duration time.Duration) error {
	if err := s.Validate(duration); err != nil {
		return err
	}
	r, err := s.validateRange(start, end, duration, -1)
	if err != nil {
		return err
	}
	s.record()
	s.items = append(s.items, segment{TimeRange: r})
	s.total += end - start
	return nil
}

func (s *Segments) Update(index int, start, end, duration time.Duration) error {
	if index < 0 || index >= s.Len() {
		return errors.New("Select a kept range first.")
	}
	r, err := s.validateRange(start, end, duration, index)
	if err != nil {
		return err
	}
	if r == s.items[index].TimeRange {
		return nil
	}
	grouped := s.updating && s.updateIndex == index
	if !grouped || !s.updateSaved {
		s.record()
		s.updating, s.updateIndex, s.updateSaved = grouped, index, grouped
	} else {
		s.revision++
	}
	s.items[index].TimeRange = r
	s.recount()
	return nil
}

// BeginUpdate groups successful changes to one range into a single undo action.
func (s *Segments) BeginUpdate(index int) {
	s.EndUpdate()
	if index >= 0 && index < s.Len() {
		s.updating, s.updateIndex = true, index
	}
}

func (s *Segments) EndUpdate() { s.updating, s.updateSaved = false, false }

func (s *Segments) Remove(index int) bool {
	if index < 0 || index >= s.Len() {
		return false
	}
	s.record()
	s.items = slices.Delete(s.items, index, index+1)
	if len(s.items) == 0 {
		s.items = nil
	}
	s.recount()
	return true
}

func (s *Segments) Move(from, to int) bool {
	if from < 0 || to < 0 || from >= s.Len() || to >= s.Len() || from == to {
		return false
	}
	s.record()
	r := s.items[from]
	s.items = slices.Delete(s.items, from, from+1)
	s.items = slices.Insert(s.items, to, r)
	return true
}

func (s *Segments) record() {
	s.revision++
	s.saveHistoryFor(historyVideo)
}

func (s *Segments) saveHistory() {
	s.saveHistoryFor(historySourceAudio)
}

func (s *Segments) saveHistoryFor(scope historyScope) {
	s.EndUpdate()
	s.past = pushHistory(s.past, s, scope)
	s.future = nil
}

func pushHistory(history []segmentSnapshot, s *Segments, scope historyScope) []segmentSnapshot {
	if len(history) == historyLimit {
		copy(history, history[1:])
		history = history[:historyLimit-1]
	}
	snapshot := segmentSnapshot{imported: slices.Clone(s.imported), scope: scope}
	if scope != historyImportedAudio {
		snapshot.items = slices.Clone(s.items)
		snapshot.trackMutes, snapshot.trackGains = s.trackMutes, s.trackGains
		snapshot.trackDetached = s.trackDetached
	}
	return append(history, snapshot)
}

func (s *Segments) Undo() bool {
	s.EndUpdate()
	if !s.CanUndo() {
		return false
	}
	s.future = pushHistory(s.future, s, s.past[len(s.past)-1].scope)
	s.restoreSnapshot(s.past[len(s.past)-1])
	s.past[len(s.past)-1] = segmentSnapshot{}
	s.past = s.past[:len(s.past)-1]
	return true
}

func (s *Segments) Redo() bool {
	s.EndUpdate()
	if !s.CanRedo() {
		return false
	}
	s.past = pushHistory(s.past, s, s.future[len(s.future)-1].scope)
	s.restoreSnapshot(s.future[len(s.future)-1])
	s.future[len(s.future)-1] = segmentSnapshot{}
	s.future = s.future[:len(s.future)-1]
	return true
}

func (s *Segments) restoreSnapshot(snapshot segmentSnapshot) {
	if snapshot.scope == historyVideo {
		s.revision++
	}
	if snapshot.scope != historyImportedAudio {
		s.items, s.trackMutes, s.trackGains = snapshot.items, snapshot.trackMutes, snapshot.trackGains
		s.recount()
		s.trackDetached = snapshot.trackDetached
		s.audioRevision++
	}
	if !slices.Equal(s.imported, snapshot.imported) {
		s.importedRevision++
	}
	s.imported = snapshot.imported
}

func (s *Segments) recount() {
	s.total = 0
	s.mutedClips = 0
	s.gainClips = 0
	s.detachedClips = 0
	for _, r := range s.items {
		s.total += time.Duration(r.End.Ticks - r.Start.Ticks)
		if len(r.muted) != 0 {
			s.mutedClips++
		}
		if len(r.gains) != 0 {
			s.gainClips++
		}
		if len(r.detached) != 0 {
			s.detachedClips++
		}
	}
}
