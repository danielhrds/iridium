package editing

import (
	"errors"
	"math"
	"slices"
	"time"

	"video-editor/internal/domain"
)

type AudioDetachments struct {
	Tracks []int              `json:"tracks,omitempty"`
	Clips  []ClipAudioStreams `json:"clips,omitempty"`
}

func (s *Segments) HasDetachedAudio() bool { return len(s.trackDetached) != 0 || s.detachedClips != 0 }

func (s *Segments) AudioDetached(index, stream int) bool {
	if _, found := slices.BinarySearch(s.trackDetached, stream); found {
		return true
	}
	if index >= 0 && index < len(s.items) {
		_, found := slices.BinarySearch(s.items[index].detached, stream)
		return found
	}
	return false
}

func (s *Segments) AudioDetachments() AudioDetachments {
	d := AudioDetachments{Tracks: slices.Clone(s.trackDetached)}
	for i, clip := range s.items {
		if len(clip.detached) != 0 {
			d.Clips = append(d.Clips, ClipAudioStreams{Clip: i, Streams: slices.Clone(clip.detached)})
		}
	}
	return d
}

func (s *Segments) RestoreAudioDetachments(d AudioDetachments, streams []int) error {
	tracks, clips, err := restoreAudioStreamEdits(d.Tracks, d.Clips, streams, s.Len())
	if err != nil {
		return err
	}
	s.trackDetached = tracks
	for i := range s.items {
		s.items[i].detached = clips[i]
	}
	s.recount()
	s.audioRevision++
	return nil
}

func (s *Segments) HasLinkedAudio(stream, first, last int) bool {
	for index := first; index < last; index++ {
		if !s.AudioDetached(index, stream) {
			return true
		}
	}
	return false
}

func (s *Segments) DetachAudio(index int, sources []domain.ImportedAudio, duration time.Duration) ([]uint64, error) {
	var timeline Timeline
	timeline.Sync(s, duration)
	if timeline.Err() != nil || timeline.Len() == 0 || index < -1 || index >= timeline.Len() {
		return nil, errors.New("select a video clip with linked audio")
	}
	first, last := 0, timeline.Len()
	if index >= 0 {
		first, last = index, index+1
	}
	clips := slices.Clone(s.imported)
	next := s.nextAudioID
	var added []uint64
	var detached []int
	seen := make(map[int]bool)
	for _, source := range sources {
		if err := source.Validate(); err != nil {
			return nil, err
		}
		if seen[source.Stream] {
			return nil, errors.New("source audio selection is duplicated")
		}
		seen[source.Stream] = true
		var track uint64
		for _, clip := range s.imported {
			if clip.Detached && clip.Path == source.Path && clip.Stream == source.Stream {
				track = clip.Track
				break
			}
		}
		changed := false
		for i := first; i < last; i++ {
			if s.AudioDetached(i, source.Stream) {
				continue
			}
			span := timeline.At(i)
			if next == math.MaxUint64 {
				return nil, errors.New("audio identities exhausted")
			}
			next++
			if track == 0 {
				track = next
			}
			clip := source
			clip.AudioReference = domain.AudioReference{Path: source.Path, ID: next, Track: track, Offset: span.Start,
				SourceStart: span.SourceStart, SourceEnd: span.SourceEnd, SourceStream: source.Stream, Detached: true,
				Muted: s.TrackMuted(source.Stream) || s.ClipMuted(i, source.Stream), GainDB: s.AudioGainDB(-1, source.Stream) + s.AudioGainDB(i, source.Stream)}
			clips = append(clips, clip)
			added = append(added, clip.ID)
			changed = true
		}
		if changed {
			detached = append(detached, source.Stream)
		}
	}
	if len(added) == 0 {
		return nil, errors.New("the selected audio is already detached or unavailable")
	}
	if err := validateImportedAudio(clips); err != nil {
		return nil, err
	}
	s.saveHistoryFor(historySourceAudio)
	for _, stream := range detached {
		if s.WholeSource() {
			s.trackDetached = toggleStream(s.trackDetached, stream)
			continue
		}
		for i := first; i < last; i++ {
			if !s.AudioDetached(i, stream) {
				s.items[i].detached = toggleStream(s.items[i].detached, stream)
			}
		}
	}
	s.imported, s.nextAudioID = clips, next
	s.audioRevision++
	s.importedRevision++
	s.recount()
	return added, nil
}
