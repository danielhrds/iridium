package editing

import (
	"errors"
	"slices"
)

type AudioMutes struct {
	Tracks []int      `json:"tracks,omitempty"`
	Clips  []ClipMute `json:"clips,omitempty"`
}

type ClipMute struct {
	Clip    int   `json:"clip"`
	Streams []int `json:"streams"`
}

func (s *Segments) AudioRevision() uint64 { return s.audioRevision }

func (s *Segments) TrackMuted(stream int) bool {
	_, muted := slices.BinarySearch(s.trackMutes, stream)
	return muted
}

func (s *Segments) ClipMuted(index, stream int) bool {
	if index < 0 || index >= len(s.items) {
		return false
	}
	_, muted := slices.BinarySearch(s.items[index].muted, stream)
	return muted
}

func (s *Segments) HasAudioMutes() bool {
	return len(s.trackMutes) != 0 || s.mutedClips != 0
}

func (s *Segments) HasAudioMutesForClip(index int) bool {
	return len(s.trackMutes) != 0 || index >= 0 && index < len(s.items) && len(s.items[index].muted) != 0
}

func (s *Segments) ToggleAudioMute(index, stream int) bool {
	if stream < 0 || index < -1 || index >= len(s.items) {
		return false
	}
	s.saveHistory()
	s.audioRevision++
	if index == -1 {
		s.trackMutes = toggleStream(s.trackMutes, stream)
	} else {
		clip := &s.items[index]
		wasMuted := len(clip.muted) != 0
		clip.muted = toggleStream(clip.muted, stream)
		if !wasMuted {
			s.mutedClips++
		} else if len(clip.muted) == 0 {
			s.mutedClips--
		}
	}
	return true
}

func toggleStream(streams []int, stream int) []int {
	index, found := slices.BinarySearch(streams, stream)
	if found {
		return slices.Concat(streams[:index], streams[index+1:])
	}
	return slices.Concat(streams[:index], []int{stream}, streams[index:])
}

func (s *Segments) AudioMutes() AudioMutes {
	settings := AudioMutes{Tracks: slices.Clone(s.trackMutes)}
	for index, clip := range s.items {
		if len(clip.muted) > 0 {
			settings.Clips = append(settings.Clips, ClipMute{Clip: index, Streams: slices.Clone(clip.muted)})
		}
	}
	return settings
}

func (s *Segments) RestoreAudioMutes(mutes AudioMutes, audioStreams []int) error {
	validStreams := func(streams []int) bool {
		seen := make(map[int]bool, len(streams))
		for _, stream := range streams {
			if seen[stream] || !slices.Contains(audioStreams, stream) {
				return false
			}
			seen[stream] = true
		}
		return true
	}
	if !validStreams(mutes.Tracks) {
		return errors.New("project contains invalid audio track mutes")
	}
	seen := make(map[int]bool, len(mutes.Clips))
	for _, clip := range mutes.Clips {
		if clip.Clip < 0 || clip.Clip >= s.Len() || seen[clip.Clip] || !validStreams(clip.Streams) {
			return errors.New("project contains invalid audio clip mutes")
		}
		seen[clip.Clip] = true
	}
	s.trackMutes = slices.Clone(mutes.Tracks)
	slices.Sort(s.trackMutes)
	for index := range s.items {
		s.items[index].muted = nil
	}
	for _, clip := range mutes.Clips {
		streams := slices.Clone(clip.Streams)
		slices.Sort(streams)
		s.items[clip.Clip].muted = streams
	}
	s.recount()
	s.audioRevision++
	return nil
}
