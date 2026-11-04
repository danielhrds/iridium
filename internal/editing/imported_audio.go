package editing

import (
	"errors"
	"math"
	"slices"
	"time"

	"video-editor/internal/domain"
)

func (s *Segments) ImportedRevision() uint64              { return s.importedRevision }
func (s *Segments) ImportedAudio() []domain.ImportedAudio { return slices.Clone(s.imported) }

func (s *Segments) ImportedClip(id uint64) (domain.ImportedAudio, bool) {
	for _, clip := range s.imported {
		if clip.ID == id {
			return clip, true
		}
	}
	return domain.ImportedAudio{}, false
}

func validateImportedAudio(clips []domain.ImportedAudio) error {
	if len(clips) > domain.MaxImportedAudioClips {
		return errors.New("imported audio clip limit reached")
	}
	ids := make(map[uint64]bool, len(clips))
	tracks := make(map[uint64]domain.ImportedAudio)
	var spans []domain.AudioSlice
	for _, clip := range clips {
		if err := clip.Validate(); err != nil {
			return err
		}
		if clip.ID == 0 || clip.Track == 0 || ids[clip.ID] {
			return errors.New("invalid or duplicated imported audio identity")
		}
		ids[clip.ID] = true
		if other, found := tracks[clip.Track]; found && (other.Path != clip.Path || other.Stream != clip.Stream || other.Duration != clip.Duration) {
			return errors.New("audio fragments on a track must reference the same source")
		}
		tracks[clip.Track] = clip
		spans = append(spans, domain.AudioSlice{Track: clip.Track, Position: clip.Offset, Start: clip.SourceStart, End: clip.Out()})
	}
	if len(tracks) > domain.MaxImportedAudio {
		return errors.New("imported audio track limit reached")
	}
	for _, group := range domain.GroupAudioSlices(spans) {
		for i := 1; i < len(group); i++ {
			if group[i].Position < group[i-1].TimelineEnd() {
				return errors.New("audio clips on the same track cannot overlap")
			}
		}
	}
	return nil
}

func (s *Segments) RestoreImportedAudio(clips []domain.ImportedAudio) error {
	clips = slices.Clone(clips)
	var next uint64
	for _, clip := range clips {
		next = max(next, clip.ID, clip.Track)
	}
	for i := range clips {
		if clips[i].ID == 0 {
			if next == math.MaxUint64 {
				return errors.New("imported audio identities exhausted")
			}
			next++
			clips[i].ID = next
		}
		if clips[i].Track == 0 {
			clips[i].Track = clips[i].ID
		}
	}
	if err := validateImportedAudio(clips); err != nil {
		return err
	}
	s.imported, s.nextAudioID = clips, next
	s.importedRevision++
	return nil
}

func (s *Segments) recordImported() {
	s.saveHistoryFor(historyImportedAudio)
	s.importedRevision++
}

func (s *Segments) AddImportedAudio(clip domain.ImportedAudio) (uint64, error) {
	if s.nextAudioID == math.MaxUint64 {
		return 0, errors.New("imported audio identities exhausted")
	}
	clip.ID = s.nextAudioID + 1
	clip.Track = clip.ID
	clips := slices.Concat(s.imported, []domain.ImportedAudio{clip})
	if err := validateImportedAudio(clips); err != nil {
		return 0, err
	}
	s.recordImported()
	s.nextAudioID, s.imported = clip.ID, clips
	return clip.ID, nil
}

func (s *Segments) UpdateImportedAudio(clip domain.ImportedAudio) (bool, error) {
	index := slices.IndexFunc(s.imported, func(a domain.ImportedAudio) bool { return a.ID == clip.ID })
	if index < 0 {
		return false, errors.New("select an imported audio clip")
	}
	old := s.imported[index]
	if clip == old {
		return false, nil
	}
	if clip.Track != old.Track || clip.Path != old.Path || clip.Stream != old.Stream || clip.Duration != old.Duration || clip.SourceStream != old.SourceStream || clip.Detached != old.Detached {
		return false, errors.New("audio edits must preserve the source and track")
	}
	clips := slices.Clone(s.imported)
	clips[index] = clip
	if err := validateImportedAudio(clips); err != nil {
		return false, err
	}
	s.recordImported()
	s.imported = clips
	return true, nil
}

func (s *Segments) SplitImportedAudio(id uint64, position time.Duration) (uint64, error) {
	clip, found := s.ImportedClip(id)
	if !found || position <= clip.Offset || position >= clip.End() {
		return 0, errors.New("place the playhead inside the selected audio clip")
	}
	if s.nextAudioID == math.MaxUint64 {
		return 0, errors.New("imported audio identities exhausted")
	}
	right := clip
	right.ID, right.Offset = s.nextAudioID+1, position
	right.SourceStart = clip.SourceStart + (position - clip.Offset)
	clip.SourceEnd = right.SourceStart
	clips := slices.Clone(s.imported)
	index := slices.IndexFunc(clips, func(a domain.ImportedAudio) bool { return a.ID == id })
	clips[index] = clip
	clips = slices.Insert(clips, index+1, right)
	if err := validateImportedAudio(clips); err != nil {
		return 0, err
	}
	s.recordImported()
	s.nextAudioID, s.imported = right.ID, clips
	return right.ID, nil
}

func (s *Segments) RemoveImportedAudio(id uint64) bool {
	index := slices.IndexFunc(s.imported, func(a domain.ImportedAudio) bool { return a.ID == id })
	if index < 0 {
		return false
	}
	s.recordImported()
	s.imported = slices.Concat(s.imported[:index], s.imported[index+1:])
	return true
}
