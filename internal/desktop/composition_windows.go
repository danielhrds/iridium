package desktop

import "time"

type previewCompositionFrame struct {
	PresentedNS  uint64
	SetupNS      time.Duration
	UpdateNS     time.Duration
	VideoNS      time.Duration
	VideoFrame   bool
	WidgetsNS    time.Duration
	CropNS       time.Duration
	CropDrawn    bool
	ImGuiNS      time.Duration
	SubmitNS     time.Duration
	PresentNS    time.Duration
	DiagnosticNS time.Duration
}

// The diagnostic test installs the trace before RunVideo. Frame data stays on the render thread.
var previewComposition *previewCompositionTrace

type previewCompositionTrace struct {
	frame      previewCompositionFrame
	checkpoint uint64
	now        func() uint64
	record     func(previewCompositionFrame)
}

func (t *previewCompositionTrace) advance() time.Duration {
	now := t.now()
	elapsed := time.Duration(now - t.checkpoint)
	t.checkpoint = now
	return elapsed
}
