//go:build preview_baseline

package playback

/*
#cgo CPPFLAGS: -DVIDEO_EDITOR_BASELINE
#include "baseline_windows.h"
*/
import "C"

import (
	"math"
	"sync/atomic"
	"time"
)

const previewAudioClocks = true

type audioClockState struct{ current atomic.Value }

// AudioClock contains property delivery timestamps on the BaselineNowNS clock.
type AudioClock struct {
	PlaybackTime, AudioPTS          time.Duration
	PlaybackReceived, AudioReceived uint64
	WASAPI                          bool
	OutputRate                      int
}

func (p *Player) AudioClock() AudioClock {
	clock, _ := p.clock.current.Load().(AudioClock)
	return clock
}

func (p *Player) publishAudioClock(s *nativeVideoState) {
	if s.clock_enabled == 0 {
		return
	}
	clock := AudioClock{
		PlaybackTime:     time.Duration(math.Round(float64(s.clock_playback) * float64(time.Second))),
		AudioPTS:         time.Duration(math.Round(float64(s.audio_pts) * float64(time.Second))),
		PlaybackReceived: uint64(s.clock_playback_at), AudioReceived: uint64(s.audio_received),
		WASAPI: s.clock_wasapi != 0, OutputRate: int(s.clock_rate),
	}
	if p.AudioClock() != clock {
		p.clock.current.Store(clock)
	}
}

// BaselineCounters is available only in the opt-in diagnostic build.
type BaselineCounters struct {
	Renders, Skipped, Restarts, VideoDrops, DecoderDrops, VideoResets, DecoderResets uint64
	SeekID, SeekSentNS, SeekStartedNS, SeekRestartNS                                 uint64
	AudioActive                                                                      bool
}

func ReadBaselineCounters() BaselineCounters {
	var s C.video_baseline_state
	C.video_baseline_read(&s)
	return BaselineCounters{uint64(s.renders), uint64(s.skipped), uint64(s.restarts), uint64(s.video_drops), uint64(s.decoder_drops), uint64(s.video_resets), uint64(s.decoder_resets), uint64(s.seek_id), uint64(s.seek_sent_ns), uint64(s.seek_started_ns), uint64(s.seek_restart_ns), s.audio_active != 0}
}

func BaselineNowNS() uint64 { return uint64(C.video_baseline_now()) }

func BaselineCounterRegression() bool { return C.video_baseline_test_counters() != 0 }
