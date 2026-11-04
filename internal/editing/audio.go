package editing

import (
	"errors"
	"slices"
)

type AudioMutes struct {
	Tracks []int      `json:"tracks,omitempty"`
	Clips  []ClipMute `json:"clips,omitempty"`
}

type ClipAudioStreams struct {
	Clip    int   `json:"clip"`
	Streams []int `json:"streams"`
}

type ClipMute = ClipAudioStreams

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
	tracks, clips, err := restoreAudioStreamEdits(mutes.Tracks, mutes.Clips, audioStreams, s.Len())
	if err != nil {
		return err
	}
	s.trackMutes = tracks
	for i := range s.items {
		s.items[i].muted = clips[i]
	}
	s.recount()
	s.audioRevision++
	return nil
}

func restoreAudioStreamEdits(tracks []int, clips []ClipAudioStreams, audioStreams []int, count int) ([]int, [][]int, error) {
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
	if !validStreams(tracks) {
		return nil, nil, errors.New("project contains invalid audio track references")
	}
	seen := make(map[int]bool, len(clips))
	for _, clip := range clips {
		if clip.Clip < 0 || clip.Clip >= count || seen[clip.Clip] || !validStreams(clip.Streams) {
			return nil, nil, errors.New("project contains invalid audio clip references")
		}
		seen[clip.Clip] = true
	}
	tracks = slices.Clone(tracks)
	slices.Sort(tracks)
	result := make([][]int, count)
	for _, clip := range clips {
		streams := slices.Clone(clip.Streams)
		slices.Sort(streams)
		result[clip.Clip] = streams
	}
	return tracks, result, nil
}
