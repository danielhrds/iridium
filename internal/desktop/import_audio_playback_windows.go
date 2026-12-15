package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"math"
	"sort"
	"time"

	"video-editor/internal/domain"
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
	audioPreviewPreroll            = time.Second
	audioPreviewTolerance          = 50 * time.Millisecond
	audioPreviewUnclockedTolerance = 120 * time.Millisecond
	audioPreviewSettle             = 350 * time.Millisecond
	audioPreviewConfirmDrift       = 100 * time.Millisecond
	audioPreviewClockWait          = 100 * time.Millisecond
	// An already-loaded audio-only player reaches the requested position about
	// 16 ms after PlayRange on the measured WASAPI path.
	audioPreviewStartLead = 16 * time.Millisecond
)

var traceImportedAudioRange func(track uint64, timeline, target, actual time.Duration, move uint64, correction bool)

func (v *Preview) updateImportedAudio(now time.Time) {
	a := &v.importedAudio
	v.syncTimeline()
	if v.player != nil {
		v.player.SetAudioClockEnabled(len(a.tracks) != 0)
	}
	if !a.retireDone() || !v.controlsAvailable() {
		return
	}
	end, videoEnd := v.timelineDuration(), v.timeline.index.Duration()
	if a.tail.active {
		position := a.tail.at(now, end)
		if position < videoEnd || end == videoEnd && videoEnd > 0 {
			resume := a.tail.playing()
			a.tail = audioTail{}
			v.seekTimelineAt(min(position, videoEnd-time.Nanosecond), resume)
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
	var clockOffset time.Duration
	clocked := false
	if playing && playingVideo && len(a.tracks) != 0 {
		if sourceAudio, ok := v.player.AudioPositionAt(now); ok {
			clockOffset = sourceAudio - v.cursorPosition()
			// Samples from across a discontinuity cannot map to the current clip.
			clocked = clockOffset >= -audioPreviewConfirmDrift && clockOffset <= audioPreviewConfirmDrift
		}
	}
	for i := range a.tracks {
		track := &a.tracks[i]
		index := sort.Search(len(track.spans), func(i int) bool { return track.spans[i].End() > position })
		var span domain.ImportedAudio
		if index < len(track.spans) {
			span = track.spans[index]
		}
		if track.player == nil && span.ID != 0 && onTimeline && (span.Offset <= 0 || position >= span.Offset-audioPreviewPreroll) {
			track.player = playback.New(playback.Options{MediaPath: span.Path, SharedLibrary: v.library, AudioOnly: true, AudioStream: span.Stream, Notify: func() { C.host_wake() }})
			track.player.SetVolume(v.playback.Volume)
			track.player.Start()
		}
		if track.player == nil {
			continue
		}
		s := track.player.Snapshot()
		if a.previewError == "" && (s.Error != "" || s.ControlError != "" || s.AudioError != "") {
			a.previewError = fmt.Sprintf("%s: %s%s%s", track.name, s.Error, s.ControlError, s.AudioError)
		}
		inside := onTimeline && span.ID != 0 && position >= span.Offset
		muted, monitorGain := span.Muted, float64(0)
		if span.Detached {
			monitor := v.timeline.audioMonitor
			muted = muted || monitor != monitorAllAudio && !(monitor == 0 && v.state.DefaultAudioStream == span.Stream) && monitor != span.Stream+1
			if monitor == monitorAllAudio && len(v.timeline.audioTracks) > 0 {
				monitorGain = -20 * math.Log10(float64(len(v.timeline.audioTracks)))
			}
		}
		if inside && s.Loaded && (!track.hasEdit || track.gain != span.GainDB || track.muted != muted || track.monitorGain != monitorGain) {
			track.audioRequest = track.player.SetAudioEdit(playback.AudioEdit{Monitor: -1, MonitorGainDB: monitorGain, Tracks: []playback.AudioTrackEdit{{Stream: span.Stream, GainDB: span.GainDB, Muted: muted}}})
			track.gain, track.muted, track.monitorGain, track.hasEdit = span.GainDB, muted, monitorGain, true
		}
		if !playing || !inside {
			track.outOfSyncSince = time.Time{}
			track.waitForClock = time.Time{}
			if track.move != 0 {
				track.player.SetPaused(true)
				track.move = 0
			}
			continue
		}
		if !s.Loaded || !s.HasDuration || !s.Seekable || s.Error != "" || s.ControlError != "" || s.AudioEdit < track.audioRequest {
			continue
		}
		target := span.SourceStart + (position - span.Offset)
		limit := min(span.Out(), s.Duration)
		if target >= limit {
			continue
		}
		sameRange := track.scheduled.Offset == span.Offset && track.scheduled.SourceStart == span.SourceStart && track.scheduled.Out() == span.Out()
		correction := track.move != 0 && sameRange
		if !correction && !clocked && playingVideo && v.state.DefaultAudioStream >= 0 {
			if track.waitForClock.IsZero() {
				track.waitForClock = now.Add(audioPreviewClockWait)
			}
			if now.Before(track.waitForClock) {
				continue
			}
		}
		if correction {
			if now.Before(track.realignAfter) || track.player.Moving() || s.Seeking || !s.HasPosition || s.EOF {
				track.outOfSyncSince = time.Time{}
				continue
			}
			if !track.needsRealignment(now, s.Position-target, target+clockOffset, clocked) {
				continue
			}
		}
		if clocked {
			aligned := target + clockOffset + audioPreviewStartLead
			if aligned < span.SourceStart {
				continue
			}
			if aligned < limit {
				target = aligned
			}
		}
		track.move = track.player.PlayRange(target, limit)
		if previewCompositionEnabled && traceImportedAudioRange != nil {
			traceImportedAudioRange(track.id, position, target, s.Position, track.move, correction)
		}
		track.scheduled = span
		track.realignAfter = now.Add(audioPreviewSettle)
		track.outOfSyncSince = time.Time{}
		track.waitForClock = time.Time{}
	}
}

func (track *importedAudioTrack) needsRealignment(now time.Time, timelineError, audioTarget time.Duration, clocked bool) bool {
	position, fresh := track.player.AudioPositionAt(now)
	if !clocked || !fresh {
		track.outOfSyncSince = time.Time{}
		return timelineError < -audioPreviewUnclockedTolerance || timelineError > audioPreviewUnclockedTolerance
	}
	err := position - audioTarget
	if err >= -audioPreviewTolerance && err <= audioPreviewTolerance {
		track.outOfSyncSince = time.Time{}
		return false
	}
	if track.outOfSyncSince.IsZero() {
		track.outOfSyncSince = now
	}
	return now.Sub(track.outOfSyncSince) >= audioPreviewConfirmDrift
}
