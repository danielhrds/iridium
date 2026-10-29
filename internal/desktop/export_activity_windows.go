package desktop

import (
	"fmt"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/reencode"
)

func (v *Preview) drawActiveExport(focused bool) bool {
	if v.encoding.worker != nil {
		if state := v.encoding.worker.Snapshot(); state.Busy {
			v.drawEncodeActivity(state, focused)
			return true
		}
	}
	if v.trim.worker != nil {
		if state := v.trim.worker.Snapshot(); state.Busy {
			v.drawCopyActivity(state, focused)
			return true
		}
	}
	if v.encoding.activityVisible {
		imgui.SetScrollYFloat(0)
		v.encoding.activityVisible = false
	}
	return false
}

func (v *Preview) showExportActivity() {
	if !v.encoding.activityVisible {
		imgui.SetScrollYFloat(0)
		v.encoding.activityVisible = true
	}
}

func drawExportActivityHeader(stage string, focused, cancelling bool, cancel func()) {
	if cancelling {
		stage = "Cancelling export..."
	}
	imgui.TextWrapped(stage)
	imgui.BeginDisabledV(!focused || cancelling)
	if imgui.Button("Cancel export") {
		cancel()
	}
	imgui.EndDisabled()
}

func (v *Preview) drawEncodeActivity(state reencode.State, focused bool) {
	v.showExportActivity()
	drawExportActivityHeader(state.Progress.Stage, focused, state.Cancelled, v.encoding.worker.Cancel)
	if !state.Exporting || state.Plan == nil {
		return
	}
	timeline := state.Plan.Timeline()
	duration := timeline.TargetDuration()
	if cadence := timeline.Cadence(); cadence != nil {
		duration = cadence.Duration()
	}
	nanoseconds, err := domain.RescaleTicks(duration.Ticks, duration.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	processed := max(0, state.Progress.OutputTime)
	if err == nil && nanoseconds > 0 {
		fraction := float32(min(1, float64(processed)/float64(nanoseconds)))
		imgui.ProgressBarV(fraction, imgui.Vec2{X: -1}, fmt.Sprintf("%.0f%% of this step", fraction*100))
	}
	imgui.TextUnformatted("Processed: " + boundaryTimecode(processed))
	if state.Progress.Bytes > 0 {
		imgui.TextUnformatted(fmt.Sprintf("Written in this step: %.1f MB", float64(state.Progress.Bytes)/1_000_000))
	}
}

func (v *Preview) drawCopyActivity(state cut.TrimState, focused bool) {
	v.showExportActivity()
	drawExportActivityHeader(state.Status, focused, state.Cancelled, v.trim.worker.Cancel)
}
