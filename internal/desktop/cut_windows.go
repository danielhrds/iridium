package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
)

type cutControls struct {
	worker           *cut.Worker
	format           domain.Container
	request          cut.Request
	sourceGeneration uint64
	revision         uint64
	submitted        bool
	actionError      string
}

func (v *Preview) resetCutAnalysis() {
	if v.cuts.worker != nil {
		v.cuts.worker.Cancel()
	}
	v.cuts.submitted = false
	v.cuts.actionError = ""
}

func (v *Preview) cutRequest() (cut.Request, bool) {
	s := v.Source()
	var duration time.Duration
	if s.Metadata.Duration != nil {
		duration = *s.Metadata.Duration
	}
	r := cut.Request{Path: s.Path, VideoStream: -1, Ranges: v.segments.list.Ranges(), WholeSource: v.segments.list.WholeSource(), Settings: domain.ExportSettings{Mode: domain.StreamCopy, Container: v.cuts.format}}
	r.Settings.Video = v.videoTransform()
	if r.Settings.Container == "" {
		r.Settings.Container = domain.MP4
	}
	for _, stream := range s.Metadata.Streams {
		if stream.Video != nil && !stream.Video.AttachedPicture && r.VideoStream == -1 {
			r.VideoStream = stream.Index
		}
		if stream.Audio != nil {
			r.AudioStreams = append(r.AudioStreams, stream.Index)
		}
	}
	return r, !s.Loading && s.Error == "" && duration > 0 && r.VideoStream >= 0 && (r.WholeSource || len(r.Ranges) > 0) && v.segments.list.Validate(duration) == nil
}

func (v *Preview) copyBlockedByAudioEdits(all bool) bool {
	if v.encoding.audioOutput.Mix || v.hasImportedAudioInExport(all) {
		return true
	}
	segments := &v.segments.list
	if segments.WholeSource() {
		return segments.HasAudioEditsForClip(-1)
	}
	if !all {
		return segments.HasAudioEditsForClip(v.segments.selected)
	}
	if segments.HasAudioEdits() {
		for index := range segments.Len() {
			if segments.HasAudioEditsForClip(index) {
				return true
			}
		}
	}
	return false
}

func (v *Preview) syncCutAnalysis() {
	if !v.cuts.submitted {
		return
	}
	if v.Source().Generation != v.cuts.sourceGeneration || v.segments.list.Revision() != v.cuts.revision {
		v.resetCutAnalysis()
	}
}

func (v *Preview) analyzeCuts() {
	r, available := v.cutRequest()
	if !available || v.closing || v.copyBlockedByAudioEdits(true) || v.imageEditsActive() {
		return
	}
	if v.cuts.worker == nil {
		v.cuts.worker = cut.NewWorker(mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath}, func() { C.host_wake() })
	}
	v.cuts.request, v.cuts.sourceGeneration, v.cuts.submitted = r, v.Source().Generation, true
	v.cuts.revision = v.segments.list.Revision()
	v.cuts.worker.Analyze(r)
}

func (v *Preview) DrawCutAnalysis() {
	v.syncCutAnalysis()
	imgui.PushTextWrapPos()
	defer imgui.PopTextWrapPos()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	if v.drawActiveExport(focused) {
		return
	}
	v.drawExportProfiles(focused)
	if v.encoding.mode == "" {
		v.encoding.mode = domain.StreamCopy
	}
	imgui.BeginDisabledV(!focused || v.exportBusy())
	if imgui.RadioButtonBool("Lossless / Stream Copy", v.encoding.mode == domain.StreamCopy) {
		v.setExportMode(domain.StreamCopy)
	}
	if imgui.RadioButtonBool("Precise / Re-encode", v.encoding.mode == domain.Reencode) {
		v.setExportMode(domain.Reencode)
	}
	if imgui.RadioButtonBool("Hybrid / Copy video + encode audio", v.encoding.mode == domain.Hybrid) {
		v.setExportMode(domain.Hybrid)
	}
	if v.cuts.format == "" {
		v.cuts.format = domain.MP4
	}
	for _, format := range []domain.Container{domain.MP4, domain.MKV} {
		if imgui.RadioButtonBool(string(format), v.cuts.format == format) && focused {
			v.setCutFormat(format)
		}
		imgui.SameLine()
	}
	imgui.NewLine()
	imgui.EndDisabled()
	v.drawEncoderSupport(focused)
	if v.encoding.mode == domain.Reencode || v.encoding.mode == domain.Hybrid {
		v.DrawEncodeControls()
		return
	}
	imgui.TextDisabled("Size limits and FPS changes require Precise / Re-encode.")
	v.drawStreamCopyAnalysis(focused)
}

func (v *Preview) setCutFormat(format domain.Container) {
	v.cuts.format = format
	v.resetCutAnalysis()
	v.resetTrim()
	v.encodeSettingsChanged()
	v.rememberExportPreferences()
}

func (v *Preview) drawStreamCopyAnalysis(focused bool) {
	source := v.Source()
	available := !source.Loading && source.Error == "" && source.Metadata.Duration != nil && *source.Metadata.Duration > 0 && len(source.Metadata.Streams) > 0 && v.controlsAvailable()
	label := "Analyze kept ranges"
	if v.segments.list.WholeSource() {
		label = "Analyze whole video"
	}
	imgui.BeginDisabledV(!available || v.segments.list.Empty() || v.copyBlockedByAudioEdits(true) || v.imageEditsActive())
	if imgui.Button(label) && focused {
		v.analyzeCuts()
	}
	imgui.EndDisabled()
	v.DrawTrimControls()
	if v.segments.list.Empty() {
		imgui.TextDisabled("The timeline is empty. Keep a range before exporting.")
	}
	if imgui.CollapsingHeaderTreeNodeFlags("Stream-copy limits") {
		imgui.TextUnformatted("Copies video and audio without re-encoding.")
		imgui.TextUnformatted("Cuts require verified keyframes. Whole audio packets may extend cut edges or add brief spacing at joins.")
		imgui.TextUnformatted("Preserves source FPS. Size limits, FPS changes and visual filters require re-encoding.")
	}
	if v.cuts.actionError != "" {
		imgui.TextUnformatted(v.cuts.actionError)
	}
	if !available {
		imgui.TextUnformatted("Load a video with valid media information.")
		return
	}
	if !v.cuts.submitted {
		imgui.TextUnformatted("Checks the first video stream and all audio streams.")
		return
	}
	imgui.TextUnformatted(fmt.Sprintf("Video #%d · %d audio streams", v.cuts.request.VideoStream, len(v.cuts.request.AudioStreams)))
	s := v.cuts.worker.Snapshot()
	if s.Loading {
		imgui.TextUnformatted("Analyzing packet boundaries...")
		if imgui.Button("Cancel analysis") && focused {
			v.resetCutAnalysis()
		}
		return
	}
	if s.Error != "" {
		imgui.TextUnformatted("Analysis inconclusive: " + s.Error)
		return
	}
	imgui.TextUnformatted(string(s.Report.Verdict))
	for _, reason := range s.Report.Reasons {
		imgui.TextUnformatted(reason)
	}
	imgui.PushIDStr("analysis boundaries")
	defer imgui.PopID()
	for n, result := range s.Report.Ranges {
		imgui.Separator()
		imgui.TextUnformatted(fmt.Sprintf("Range %d: %s", n+1, result.Verdict))
		for edge, b := range []cut.Boundary{result.In, result.Out} {
			label := "In"
			if edge == 1 {
				label = "Out"
			}
			imgui.TextUnformatted(label + ": " + boundaryTimecode(b.Requested))
			imgui.TextUnformatted(b.Description)
			if v.drawVideoBoundaryChoices(n, selectionEdge(edge+1), b, available && focused) {
				v.analyzeCuts()
				return
			}
		}
		for _, reason := range result.Reasons {
			imgui.TextUnformatted(reason)
		}
	}
}
