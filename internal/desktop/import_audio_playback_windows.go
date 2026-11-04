package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"time"

	"video-editor/internal/playback"
)

type audioTail struct {
	active   bool
	position time.Duration
	started  time.Time
}

func (t audioTail) playing() bool { return !t.started.IsZero() }

func (t audioTail) at(now time.Time, end time.Duration) time.Duration {
	if t.playing() {
		return min(end, t.position+min(now.Sub(t.started), end-t.position))
	}
	return min(end, t.position)
}

func (v *Preview) timelineDuration() time.Duration {
	return max(v.timeline.index.Duration(), v.importedAudio.end)
}

func (v *Preview) inAudioTail() bool { return v.importedAudio.tail.active }

func (v *Preview) timelinePlaying() bool {
	return v.importedAudio.tail.playing() || v.sequence.move != 0 || !v.player.Paused()
}

func (v *Preview) setAudioTail(position time.Duration, playing bool, now time.Time) {
	v.clearSequencePlayback()
	v.seekFinish, v.seekResume = 0, false
	if !v.player.Paused() {
		v.player.SetPaused(true)
	}
	tail := &v.importedAudio.tail
	tail.active, tail.position = true, min(position, v.timelineDuration())
	if playing && tail.position < v.timelineDuration() {
		tail.started = now
	}
}

func (v *Preview) stepAudioTail(direction int) {
	end := v.timelineDuration()
	position := v.importedAudio.tail.at(time.Now(), end)
	frame := time.Second / 30
	if v.encoding.fps > 0 {
		frame = time.Second / time.Duration(v.encoding.fps)
	}
	if direction > 0 {
		position += min(frame, end-position)
	} else if videoEnd := v.timeline.index.Duration(); position-frame < videoEnd && videoEnd > 0 {
		position = videoEnd - time.Nanosecond
	} else {
		position = max(0, position-frame)
	}
	v.seekTimelineAt(position, false)
}

const (
	audioPreviewPreroll   = time.Second
	audioPreviewTolerance = 120 * time.Millisecond
	audioPreviewSettle    = 350 * time.Millisecond
)

func (v *Preview) updateImportedAudio(now time.Time) {
	a := &v.importedAudio
	if !a.retireDone() || len(a.clips) == 0 || !v.controlsAvailable() {
		return
	}
	v.syncTimeline()
	end, videoEnd := v.timelineDuration(), v.timeline.index.Duration()
	if a.tail.active {
		position := a.tail.at(now, end)
		if position < videoEnd {
			resume := a.tail.playing()
			a.tail = audioTail{}
			v.seekTimelineAt(position, resume)
		} else if position >= end {
			a.tail = audioTail{active: true, position: end}
		}
	} else if a.wasPlaying && v.state.EOF && v.state.Paused && v.state.RangeEnd == 0 && !v.player.Moving() && end > videoEnd {
		v.setAudioTail(videoEnd, true, now)
	}
	position, onTimeline := v.editorTimelinePosition()
	sourceSelection := v.state.RangeEnd != 0 && v.sequence.move == 0
	playingVideo := !a.tail.active && !sourceSelection && !v.player.Paused() && !v.state.Paused && !v.player.Moving() && !v.state.Seeking
	playing := onTimeline && !v.scrubbing && (a.tail.playing() || playingVideo)
	a.wasPlaying = playing && !a.tail.active
	for i := range a.clips {
		clip := &a.clips[i]
		if clip.player == nil && onTimeline && position < clip.End() && (clip.Offset <= 0 || position >= clip.Offset-audioPreviewPreroll) {
			clip.player = playback.New(playback.Options{MediaPath: clip.Path, SharedLibrary: v.library, AudioOnly: true, Notify: func() { C.host_wake() }})
			clip.player.Start()
		}
		if clip.player == nil {
			continue
		}
		s := clip.player.Snapshot()
		if a.previewError == "" && (s.Error != "" || s.ControlError != "") {
			a.previewError = fmt.Sprintf("%s: %s%s", clip.name, s.Error, s.ControlError)
		}
		if !playing || position < clip.Offset || position >= clip.End() {
			if clip.move != 0 {
				clip.player.SetPaused(true)
				clip.move = 0
			}
			continue
		}
		if !s.Loaded || !s.HasDuration || !s.Seekable || s.Error != "" || s.ControlError != "" {
			continue
		}
		target := position - clip.Offset
		limit := min(clip.Duration, s.Duration)
		if target >= limit {
			continue
		}
		if clip.move != 0 {
			drift := s.Position - target
			if now.Before(clip.realignAfter) || clip.player.Moving() || s.Seeking || !s.HasPosition || s.EOF || drift >= -audioPreviewTolerance && drift <= audioPreviewTolerance {
				continue
			}
		}
		clip.move = clip.player.PlayRange(target, limit)
		clip.realignAfter = now.Add(audioPreviewSettle)
	}
}
