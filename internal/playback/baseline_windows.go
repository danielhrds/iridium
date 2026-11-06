//go:build preview_baseline

package playback

/*
#cgo CXXFLAGS: -DVIDEO_EDITOR_BASELINE
#include "baseline_windows.h"
*/
import "C"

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
