package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
)

type trimControls struct {
	worker           *cut.Trimmer
	source, revision uint64
	selected         int
	format           domain.Container
	accept           bool
	error            string
}

func (v *Preview) resetTrim() {
	if v.trim.worker != nil {
		v.trim.worker.Cancel()
	}
	v.trim.accept = false
	v.trim.error = ""
	if v.picker != nil && v.picker.save {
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
	if (s.Preparing || s.Plan != nil || s.Guidance != nil) && (v.trim.source != v.Source().Generation || v.trim.revision != v.segments.list.Revision() || v.trim.selected != v.segments.selected || v.trim.format != v.cuts.format) {
		v.resetTrim()
	}
}

func (v *Preview) prepareTrim() {
	r, available := v.cutRequest()
	if !available || v.segments.selected < 0 || v.segments.selected >= len(r.Ranges) {
		source := v.Source()
		switch {
		case source.Loading:
			v.trim.error = "Wait for the media information to finish loading."
		case source.Error != "":
			v.trim.error = "Cannot prepare export: " + source.Error
		default:
			v.trim.error = "Select a valid kept range after loading the media information."
		}
		return
	}
	r.Ranges = r.Ranges[v.segments.selected : v.segments.selected+1]
	if v.trim.worker == nil {
		v.trim.worker = cut.NewTrimmer(mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath}, func() { C.host_wake() })
	}
	if v.trim.worker.Prepare(r) {
		v.trim.error = ""
		v.trim.source, v.trim.revision = v.Source().Generation, v.segments.list.Revision()
		v.trim.selected, v.trim.format, v.trim.accept = v.segments.selected, v.cuts.format, false
	}
}

func (v *Preview) requestTrimSave() {
	if v.trim.worker == nil || v.picker != nil || v.wantDialog || v.closing {
		return
	}
	s := v.trim.worker.Snapshot()
	if s.Busy || s.Plan == nil || (s.Plan.Adjusted && !v.trim.accept) {
		return
	}
	base := filepath.Base(v.Source().Path)
	name := C.CString(strings.TrimSuffix(base, filepath.Ext(base)) + "-cut." + string(v.trim.format))
	defer C.free(unsafe.Pointer(name))
	mkv := C.int(0)
	if v.trim.format == domain.MKV {
		mkv = 1
	}
	picker := &filePicker{native: C.picker_create_save(C.host_window_handle(), mkv, name), done: make(chan struct{}), save: true}
	if picker.native == nil {
		v.trim.error = "Cannot allocate export file picker."
		return
	}
	v.picker = picker
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		picker.status = int(C.picker_show(picker.native))
		close(picker.done)
		C.host_wake()
	}()
}

func (v *Preview) startTrim(destination string) {
	v.syncTrim()
	if v.trim.worker != nil && !v.closing {
		v.trim.worker.Export(destination, v.trim.accept)
	}
}

func (v *Preview) DrawTrimControls() {
	v.syncTrim()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	s := cut.TrimState{}
	if v.trim.worker != nil {
		s = v.trim.worker.Snapshot()
	}
	source := v.Source()
	metadataReady := !source.Loading && source.Error == "" && len(source.Metadata.Streams) > 0
	selected := v.segments.selected >= 0 && v.segments.selected < v.segments.list.Len()
	available := v.controlsAvailable() && selected && metadataReady && !s.Busy && focused
	imgui.BeginDisabledV(!available)
	if imgui.Button("Prepare selected range") && focused {
		v.prepareTrim()
	}
	imgui.EndDisabled()
	if v.trim.error != "" {
		imgui.TextUnformatted(v.trim.error)
	}
	if v.segments.list.Len() > 0 && !selected {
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
		imgui.TextUnformatted(s.Status)
		if imgui.Button("Cancel export") && focused {
			v.trim.worker.Cancel()
		}
		return
	}
	if s.Error != "" {
		imgui.TextUnformatted(s.Error)
	}
	if s.Guidance != nil {
		imgui.PushIDStr("prepared boundaries")
		imgui.TextUnformatted(fmt.Sprintf("Range #%d: %s to %s", v.trim.selected+1, boundaryTimecode(s.Guidance.In.Requested), boundaryTimecode(s.Guidance.Out.Requested)))
		for edge, b := range []cut.Boundary{s.Guidance.In, s.Guidance.Out} {
			if v.drawVideoBoundaryChoices(v.trim.selected, selectionEdge(edge+1), b, focused && v.controlsAvailable()) {
				imgui.PopID()
				v.prepareTrim()
				return
			}
		}
		imgui.PopID()
		return
	}
	if s.Cancelled {
		imgui.TextUnformatted("Export cancelled.")
	}
	if s.Result.Path != "" {
		imgui.TextUnformatted("Exported: " + s.Result.Path)
		for _, b := range s.Result.Streams {
			imgui.TextUnformatted(fmt.Sprintf("%s #%d: %s to %s", b.Kind, b.Index, boundaryTimecode(b.Start), boundaryTimecode(b.End)))
		}
		return
	}
	if s.Plan == nil {
		return
	}
	start, end := s.Plan.Requested()
	imgui.TextUnformatted(fmt.Sprintf("Range #%d: %s to %s", v.trim.selected+1, boundaryTimecode(start), boundaryTimecode(end)))
	expandedAudio := false
	for _, b := range s.Plan.Bounds() {
		imgui.TextUnformatted(fmt.Sprintf("Copy %s #%d: %s to %s", b.Kind, b.Index, boundaryTimecode(b.Start), boundaryTimecode(b.End)))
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
	if imgui.Button("Export selected range...") && focused {
		v.requestTrimSave()
	}
	imgui.EndDisabled()
}
