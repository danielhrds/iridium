package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/mediatools"
)

type trimControls struct {
	worker           *cut.Trimmer
	source, revision uint64
	selected         int
	format           domain.Container
	accept           bool
	all              bool
	error            string
	lastError        string
}

func (v *Preview) resetTrim() {
	if v.trim.worker != nil {
		v.trim.worker.Cancel()
	}
	v.trim.accept = false
	v.trim.error = ""
	if v.picker != nil && v.picker.save && v.picker.queue == nil && v.picker.saveMode == domain.StreamCopy {
		C.picker_cancel(v.picker.native)
	}
}

func (v *Preview) syncTrim() {
	if v.trim.worker == nil {
		return
	}
	s := v.trim.worker.Snapshot()
	if s.Exporting || s.Result.Path != "" {
		return
	}
	if (s.Preparing || s.Ready() || s.Guidance != nil) && (v.trim.source != v.Source().Generation || v.trim.revision != v.segments.list.Revision() || !v.trim.all && v.trim.selected != v.segments.selected || v.trim.format != v.cuts.format) {
		v.resetTrim()
	}
}

func (v *Preview) prepareTrim() {
	v.prepareCopy(false)
}

func (v *Preview) prepareAllRanges() {
	v.prepareCopy(true)
}

func (v *Preview) prepareCopy(all bool) {
	if v.queueActive() {
		return
	}
	if v.imageEditsActive() {
		v.trim.error = "Image edits require Precise / Re-encode."
		return
	}
	if v.copyBlockedByAudioEdits(all) {
		v.trim.error = "Audio edits and mixing require Hybrid or Precise / Re-encode."
		return
	}
	if v.encoding.worker != nil && v.encoding.worker.Snapshot().Busy {
		return
	}
	r, available := v.cutRequest()
	wholeVideo := v.segments.list.WholeSource()
	if wholeVideo {
		all = false
	}
	selected := wholeVideo || v.segments.selected >= 0 && v.segments.selected < len(r.Ranges)
	if !available || !all && !selected || all && len(r.Ranges) < 2 {
		source := v.Source()
		switch {
		case source.Loading:
			v.trim.error = "Wait for the media information to finish loading."
		case source.Error != "":
			v.trim.error = "Cannot prepare export: " + source.Error
		default:
			if all {
				v.trim.error = "Keep at least two valid ranges to join."
			} else {
				v.trim.error = "Select a valid kept range after loading the media information."
			}
		}
		return
	}
	if !all && !wholeVideo {
		r.Ranges = r.Ranges[v.segments.selected : v.segments.selected+1]
	}
	if v.trim.worker == nil {
		v.trim.worker = cut.NewTrimmer(mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath}, func() { C.host_wake() })
	}
	started := false
	if all {
		started = v.trim.worker.PrepareAll(r)
	} else {
		started = v.trim.worker.Prepare(r)
	}
	if started {
		v.trim.error = ""
		v.trim.lastError = ""
		v.trim.source, v.trim.revision = v.Source().Generation, v.segments.list.Revision()
		v.trim.selected, v.trim.format, v.trim.accept = v.segments.selected, v.cuts.format, false
		v.trim.all = all
	}
}

func (v *Preview) requestTrimSave() {
	if v.trim.worker == nil || v.picker != nil || v.wantDialog || v.closing || v.queueActive() {
		return
	}
	s := v.trim.worker.Snapshot()
	if s.Busy || !s.Ready() || (s.Adjusted() && !v.trim.accept) {
		return
	}
	base := filepath.Base(v.Source().Path)
	suffix := "-cut."
	if s.Join != nil {
		suffix = "-joined."
	}
	name := strings.TrimSuffix(base, filepath.Ext(base)) + suffix + string(v.trim.format)
	if !v.beginExportSave(v.trim.format, name, domain.StreamCopy) {
		v.trim.error = "Cannot allocate export file picker."
	}
}

func (v *Preview) startTrim(destination string) {
	v.startTrimTo(exportfile.Target{Path: destination})
}

func (v *Preview) startTrimTo(target exportfile.Target) bool {
	v.syncTrim()
	return v.trim.worker != nil && !v.closing && !v.queueActive() &&
		(v.encoding.worker == nil || !v.encoding.worker.Snapshot().Busy) && v.trim.worker.ExportTo(target, v.trim.accept)
}

func (v *Preview) DrawTrimControls() {
	v.syncTrim()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	s := cut.TrimState{}
	if v.trim.worker != nil {
		s = v.trim.worker.Snapshot()
	}
	if s.Busy {
		v.drawCopyActivity(s, focused)
		return
	}
	newError := s.Error != "" && s.Error != v.trim.lastError
	v.trim.lastError = s.Error
	if s.Error != "" {
		if newError {
			imgui.SetScrollYFloat(0)
		}
		if s.Guidance == nil {
			imgui.TextUnformatted("Stream copy failed:")
		}
		imgui.TextWrapped(s.Error)
	}
	source := v.Source()
	metadataReady := !source.Loading && source.Error == "" && len(source.Metadata.Streams) > 0
	wholeVideo := v.segments.list.WholeSource()
	selected := v.segments.selected >= 0 && v.segments.selected < v.segments.list.Len()
	available := v.controlsAvailable() && (selected || wholeVideo) && metadataReady && !s.Busy && focused && !v.queueActive()
	label := "Prepare selected range"
	if wholeVideo {
		label = "Prepare whole video"
	}
	imgui.BeginDisabledV(!available || v.copyBlockedByAudioEdits(false) || v.imageEditsActive())
	if imgui.Button(label) && focused {
		v.prepareTrim()
	}
	imgui.EndDisabled()
	if !wholeVideo {
		imgui.BeginDisabledV(!v.controlsAvailable() || v.segments.list.Len() < 2 || !metadataReady || s.Busy || !focused || v.queueActive() || v.copyBlockedByAudioEdits(true) || v.imageEditsActive())
		if imgui.Button("Prepare all kept ranges") && focused {
			v.prepareAllRanges()
		}
		imgui.EndDisabled()
	}
	if v.copyBlockedByAudioEdits(true) {
		imgui.TextWrapped("Audio edits and mixing require Hybrid or Precise / Re-encode.")
	}
	if v.imageEditsActive() {
		imgui.TextWrapped("Image edits require Precise / Re-encode.")
	}
	if v.trim.worker != nil {
		s = v.trim.worker.Snapshot()
	}
	if v.trim.error != "" {
		imgui.TextUnformatted(v.trim.error)
	}
	if v.segments.list.Len() > 0 && !selected && !v.trim.all {
		imgui.TextUnformatted("Select a kept range to prepare its export.")
	}
	if v.segments.list.Len() > 0 && !metadataReady {
		if source.Loading {
			imgui.TextUnformatted("Waiting for media information...")
		} else {
			imgui.TextUnformatted("Media information is unavailable. Check Source and the ffprobe path.")
		}
	}
	if s.Busy {
		v.drawCopyActivity(s, focused)
		return
	}
	if s.Guidance != nil {
		index := max(0, v.trim.selected)
		if v.trim.all {
			index = s.GuidanceIndex
		}
		imgui.PushIDStr("prepared boundaries")
		imgui.TextUnformatted(fmt.Sprintf("Range #%d: %s to %s", index+1, boundaryTimecode(s.Guidance.In.Requested), boundaryTimecode(s.Guidance.Out.Requested)))
		for edge, b := range []cut.Boundary{s.Guidance.In, s.Guidance.Out} {
			if v.drawVideoBoundaryChoices(index, selectionEdge(edge+1), b, focused && v.controlsAvailable()) {
				imgui.PopID()
				v.prepareCopy(v.trim.all)
				return
			}
		}
		imgui.PopID()
		return
	}
	if s.Cancelled {
		imgui.TextUnformatted("Export cancelled.")
	}
	if s.Skipped {
		imgui.TextWrapped("Export skipped because the destination already exists.")
	}
	if s.Result.Path != "" {
		imgui.TextUnformatted("Exported: " + s.Result.Path)
		if len(s.Result.Ranges) > 0 {
			imgui.TextUnformatted("Joined output duration: " + boundaryTimecode(s.Result.Duration))
			for n, r := range s.Result.Ranges {
				imgui.TextUnformatted(fmt.Sprintf("Source span %d: %s to %s -> output %s to %s", n+1, boundaryTimecode(r.SourceStart), boundaryTimecode(r.SourceEnd), boundaryTimecode(r.OutputStart), boundaryTimecode(r.OutputEnd)))
				for _, b := range r.Streams {
					imgui.TextUnformatted(fmt.Sprintf("Copied source %s #%d: %s to %s", b.Kind, b.Index, boundaryTimecode(b.Start), boundaryTimecode(b.End)))
				}
			}
			imgui.TextUnformatted("Output stream bounds:")
		}
		for _, b := range s.Result.Streams {
			imgui.TextUnformatted(fmt.Sprintf("%s #%d: %s to %s", b.Kind, b.Index, boundaryTimecode(b.Start), boundaryTimecode(b.End)))
		}
		return
	}
	if s.Join != nil {
		v.drawPreparedJoin(s.Join, focused)
		return
	}
	if s.Plan == nil {
		return
	}
	start, end := s.Plan.Requested()
	bounds := s.Plan.Bounds()
	expandedAudio := false
	for _, b := range bounds {
		if b.Kind == "audio" && (b.Start < start || b.End > end) {
			expandedAudio = true
		}
	}
	if s.Plan.Adjusted {
		if expandedAudio {
			imgui.TextUnformatted("Whole audio packets include content outside the selected video range.")
		}
		imgui.Checkbox("Accept shown packet bounds", &v.trim.accept)
	}
	imgui.BeginDisabledV(s.Plan.Adjusted && !v.trim.accept)
	label = "Export selected range..."
	if wholeVideo {
		label = "Export whole video..."
	}
	imgui.BeginDisabledV(v.queueActive())
	if imgui.Button(label) && focused {
		v.requestTrimSave()
	}
	imgui.EndDisabled()
	if imgui.Button("Add prepared export to queue...") && focused {
		v.requestQueueCopy()
	}
	imgui.EndDisabled()
	if wholeVideo {
		imgui.TextUnformatted("Whole video: " + boundaryTimecode(start) + " to " + boundaryTimecode(end))
	} else {
		imgui.TextUnformatted(fmt.Sprintf("Range #%d: %s to %s", v.trim.selected+1, boundaryTimecode(start), boundaryTimecode(end)))
	}
	for _, b := range bounds {
		imgui.TextUnformatted(fmt.Sprintf("Copy %s #%d: %s to %s", b.Kind, b.Index, boundaryTimecode(b.Start), boundaryTimecode(b.End)))
	}
}

func (v *Preview) drawPreparedJoin(plan *cut.JoinPlan, focused bool) {
	imgui.TextUnformatted(fmt.Sprintf("%d kept ranges; planned packet span: %s", plan.Count(), boundaryTimecode(plan.Duration())))
	if plan.Adjusted {
		imgui.TextUnformatted("Packet timing adjustments can extend cut edges or add brief gaps at joins.")
		imgui.Checkbox("Accept packet bounds and spacing", &v.trim.accept)
	}
	imgui.BeginDisabledV(plan.Adjusted && !v.trim.accept)
	imgui.BeginDisabledV(v.queueActive())
	if imgui.Button("Export kept ranges...") && focused {
		v.requestTrimSave()
	}
	imgui.EndDisabled()
	if imgui.Button("Add prepared export to queue...") && focused {
		v.requestQueueCopy()
	}
	imgui.EndDisabled()
	for n, r := range plan.Ranges() {
		imgui.TextUnformatted(fmt.Sprintf("Source span %d: %s to %s", n+1, boundaryTimecode(r.SourceStart), boundaryTimecode(r.SourceEnd)))
		imgui.TextUnformatted(fmt.Sprintf("Output: %s to %s", boundaryTimecode(r.OutputStart), boundaryTimecode(r.OutputEnd)))
		for _, b := range r.Streams {
			imgui.TextUnformatted(fmt.Sprintf("Copy %s #%d: %s to %s", b.Kind, b.Index, boundaryTimecode(b.Start), boundaryTimecode(b.End)))
		}
	}
}
