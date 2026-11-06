//go:build preview_baseline

package desktop

/*
#cgo CXXFLAGS: -DVIDEO_EDITOR_BASELINE
#include "baseline_windows.h"
*/
import "C"

const previewCompositionEnabled = true

type baselineHostCounters struct {
	Presents, LastPresentNS, PresentNS, Inputs, FocusLosses, Resizes uint64
}

func readBaselineHost() baselineHostCounters {
	var s C.host_baseline_state
	C.host_baseline_read(&s)
	return baselineHostCounters{uint64(s.presents), uint64(s.last_present_ns), uint64(s.present_ns), uint64(s.inputs), uint64(s.focus_losses), uint64(s.resizes)}
}

func closeBaselineHost() { C.host_baseline_close() }
