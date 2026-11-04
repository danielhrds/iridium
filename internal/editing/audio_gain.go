package editing

import (
	"cmp"
	"errors"
	"slices"

	"video-editor/internal/domain"
)

type AudioGains struct {
	Tracks []domain.AudioGain `json:"tracks,omitempty"`
	Clips  []ClipGain         `json:"clips,omitempty"`
}

type ClipGain struct {
	Clip  int                `json:"clip"`
	Gains []domain.AudioGain `json:"gains"`
}

func (s *Segments) AudioGainDB(index, stream int) int {
	gains := s.gainsAt(index)
	if gains == nil {
		return 0
	}
	position, found := slices.BinarySearchFunc(*gains, stream, compareGainStream)
	if found {
		return (*gains)[position].Decibels
	}
	return 0
}

func (s *Segments) HasAudioEdits() bool {
	return s.HasAudioMutes() || len(s.trackGains) != 0 || s.gainClips != 0 || s.HasDetachedAudio()
}

func (s *Segments) HasClipAudioEdits() bool {
	return s.mutedClips != 0 || s.gainClips != 0 || s.detachedClips != 0
}

func (s *Segments) HasAudioEditsForClip(index int) bool {
	if len(s.trackDetached) != 0 || index >= 0 && index < len(s.items) && len(s.items[index].detached) != 0 {
		return true
	}
	if s.HasAudioMutesForClip(index) {
		return true
	}
	for _, gain := range s.trackGains {
		if gain.Decibels+s.AudioGainDB(index, gain.Stream) != 0 {
			return true
		}
	}
	if index >= 0 && index < len(s.items) {
		for _, gain := range s.items[index].gains {
			if s.AudioGainDB(-1, gain.Stream) == 0 {
				return true
			}
		}
	}
	return false
}

func (s *Segments) SetAudioGainDB(index, stream, gain int) bool {
	gains := s.gainsAt(index)
	if gains == nil || stream < 0 || gain < domain.MinAudioGainDB || gain > domain.MaxAudioGainDB {
		return false
	}
	position, found := slices.BinarySearchFunc(*gains, stream, compareGainStream)
	if !found && gain == 0 || found && (*gains)[position].Decibels == gain {
		return false
	}
	s.saveHistory()
	s.audioRevision++
	wasEdited := len(*gains) != 0
	end := position
	if found {
		end++
	}
	if gain == 0 {
		*gains = slices.Concat((*gains)[:position], (*gains)[end:])
	} else {
		*gains = slices.Concat((*gains)[:position], []domain.AudioGain{{Stream: stream, Decibels: gain}}, (*gains)[end:])
	}
	if index >= 0 {
		if !wasEdited {
			s.gainClips++
		} else if len(*gains) == 0 {
			s.gainClips--
		}
	}
	return true
}

func (s *Segments) gainsAt(index int) *[]domain.AudioGain {
	if index == -1 {
		return &s.trackGains
	}
	if index >= 0 && index < len(s.items) {
		return &s.items[index].gains
	}
	return nil
}

func compareGainStream(gain domain.AudioGain, stream int) int {
	return cmp.Compare(gain.Stream, stream)
}

func (s *Segments) AudioGains() AudioGains {
	result := AudioGains{Tracks: slices.Clone(s.trackGains)}
	for index, clip := range s.items {
		if len(clip.gains) != 0 {
			result.Clips = append(result.Clips, ClipGain{Clip: index, Gains: slices.Clone(clip.gains)})
		}
	}
	return result
}

func (s *Segments) RestoreAudioGains(gains AudioGains, audioStreams []int) error {
	valid := func(gains []domain.AudioGain) bool {
		seen := make(map[int]bool, len(gains))
		for _, gain := range gains {
			if gain.Decibels == 0 || gain.Decibels < domain.MinAudioGainDB || gain.Decibels > domain.MaxAudioGainDB ||
				seen[gain.Stream] || !slices.Contains(audioStreams, gain.Stream) {
				return false
			}
			seen[gain.Stream] = true
		}
		return true
	}
	if !valid(gains.Tracks) {
		return errors.New("project contains invalid audio track gains")
	}
	seen := make(map[int]bool, len(gains.Clips))
	for _, clip := range gains.Clips {
		if clip.Clip < 0 || clip.Clip >= s.Len() || seen[clip.Clip] || !valid(clip.Gains) {
			return errors.New("project contains invalid audio clip gains")
		}
		seen[clip.Clip] = true
	}
	sorted := func(gains []domain.AudioGain) []domain.AudioGain {
		result := slices.Clone(gains)
		slices.SortFunc(result, func(a, b domain.AudioGain) int { return compareGainStream(a, b.Stream) })
		return result
	}
	s.trackGains = sorted(gains.Tracks)
	for index := range s.items {
		s.items[index].gains = nil
	}
	for _, clip := range gains.Clips {
		s.items[clip.Clip].gains = sorted(clip.Gains)
	}
	s.recount()
	s.audioRevision++
	return nil
}
