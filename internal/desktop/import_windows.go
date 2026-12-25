package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/playback"
	"video-editor/internal/probe"
	"video-editor/internal/source"
)

// Open requests a source replacement on the render thread. Only the latest path is retained.
// Unsaved edits or a running direct export are confirmed first.
func (v *Preview) Open(path string) {
	if v.confirmOpen(path, false) {
		v.openVideo(path)
	}
}

func (v *Preview) openVideo(path string) {
	v.cancelProject()
	v.replaceSource(path, nil, "")
}

func (v *Preview) replaceSource(path string, metadata *probe.Metadata, identity string) {
	if v.closing || path == "" || v.source == nil {
		return
	}
	if v.diagnostic.trace != nil {
		v.diagnostic.mediaAt = time.Now()
		v.diagnostic.seekID = 0
	}
	v.deviceRecovery = nil
	v.playStart = playStart{}
	v.resetProxySource()
	v.resetCutAnalysis()
	v.resetTrim()
	v.resetEncode()
	v.cancelFrameExport(true)
	v.thumbnails.reset()
	v.waveforms.hide()
	v.importedAudio.clear()
	v.resetEditBaseline()
	v.openTimes.noteOpen(path)
	if metadata == nil {
		// ffprobe waits until mpv has loaded the video (see releaseHeldProbe): on a cold start both
		// would read large executables from the same disk and delay the first frame.
		v.source.Hold(path)
		v.probeHeld, v.probeHeldAt = true, time.Now()
	} else {
		v.probeHeld = false
		v.source.Use(path, *metadata, identity)
	}
	v.pendingPath = path
	v.importError = ""
	v.ready = false
	v.scrubbing = false
	v.timeline.dragging = false
	v.clearScrubRefine()
	v.seekResume = false
	v.seekFinish = 0
	v.clearSequencePlayback()
	v.seekPosition = 0
	v.seekTarget = 0
	v.timeline = timelineControls{}
	v.crop = cropControls{}
	v.selection = selectionControls{}
	v.segments = segmentControls{}
	if v.player != nil {
		v.retiring = true
		v.player.Stop()
	}
	C.host_wake()
}

// probeHoldLimit bounds how long the source probe waits for mpv.
const probeHoldLimit = 15 * time.Second

// releaseHeldProbe starts the held source probe once mpv has loaded the video, playback failed
// or is not coming, or after probeHoldLimit.
func (v *Preview) releaseHeldProbe() {
	if !v.probeHeld {
		return
	}
	waiting := v.retiring || v.pendingPath != ""
	if v.player != nil {
		s := v.player.Snapshot()
		waiting = !s.Loaded && !s.Closing && s.Error == "" && v.failure == nil
	}
	if waiting && time.Since(v.probeHeldAt) < probeHoldLimit {
		return
	}
	v.probeHeld = false
	v.source.Release()
	v.openTimes.noteProbeStart()
}

func (v *Preview) RequestOpen() {
	if !v.closing && v.picker == nil {
		v.wantDialog = true
		C.host_wake()
	}
}

func (v *Preview) Source() source.State {
	if v.source == nil {
		return source.State{}
	}
	return v.source.Snapshot()
}

type filePicker struct {
	native     *C.file_picker
	done       chan struct{}
	cancel     context.CancelFunc
	cancelled  bool
	status     int
	save       bool
	saveMode   domain.ExportMode
	project    projectAction
	frame      bool
	queue      *queuedExport
	folder     bool
	video      *videoSave
	profile    *profileTransfer
	diagnostic *diagnosticSave
}

func (v *Preview) startPicker(picker *filePicker) bool {
	if picker.native == nil {
		return false
	}
	picker.done = make(chan struct{})
	v.picker = picker
	var ctx context.Context
	if picker.video != nil || picker.profile != nil || picker.diagnostic != nil {
		ctx, picker.cancel = context.WithCancel(context.Background())
	}
	go func() {
		if picker.cancel != nil {
			defer picker.cancel()
		}
		runtime.LockOSThread()
		picker.status = int(C.picker_show(picker.native))
		runtime.UnlockOSThread()
		if picker.status == 1 && picker.video != nil {
			picker.video.inspect(ctx, C.GoString(C.picker_path(picker.native)))
		}
		if picker.status == 1 && picker.profile != nil {
			picker.profile.transfer(ctx, C.GoString(C.picker_path(picker.native)))
		}
		if picker.status == 1 && picker.diagnostic != nil {
			picker.diagnostic.err = picker.diagnostic.write(ctx, C.GoString(C.picker_path(picker.native)))
		}
		close(picker.done)
		C.host_wake()
	}()
	return true
}

func (v *Preview) pickFile() {
	if v.picker != nil {
		if v.closing {
			v.cancelPicker()
		}
		select {
		case <-v.picker.done:
			picker := v.picker
			v.picker = nil
			if picker.cancelled {
				picker.status = 0
			}
			switch {
			case v.closing:
			case picker.video != nil:
				v.finishVideoSave(picker, C.GoString(C.picker_error(picker.native)))
			case picker.profile != nil:
				v.finishProfileTransfer(picker.status, picker.profile, C.GoString(C.picker_error(picker.native)))
			case picker.diagnostic != nil:
				switch {
				case picker.status == -1:
					v.diagnostic.status = C.GoString(C.picker_error(picker.native))
				case picker.status == 1 && picker.diagnostic.err != nil:
					v.diagnostic.status = picker.diagnostic.err.Error()
				case picker.status == 1:
					v.diagnostic.status = "Diagnostics saved."
				}
			case picker.folder:
				v.finishDestinationFolder(picker.status, C.GoString(C.picker_path(picker.native)), C.GoString(C.picker_error(picker.native)))
			case picker.frame:
				v.finishFramePicker(picker.status, C.GoString(C.picker_path(picker.native)), C.GoString(C.picker_error(picker.native)))
			case picker.project != 0:
				v.finishProjectPicker(picker.project, picker.status, C.GoString(C.picker_path(picker.native)), C.GoString(C.picker_error(picker.native)))
			case picker.status == 1:
				v.Open(C.GoString(C.picker_path(picker.native)))
			case picker.status == -1:
				v.importError = C.GoString(C.picker_error(picker.native))
			}
			C.picker_free(picker.native)
			picker.native = nil
		default:
		}
	}
	if v.wantDialog && v.picker == nil && !v.closing {
		v.wantDialog = false
		if !v.startPicker(&filePicker{native: C.picker_create(C.host_window_handle())}) {
			v.importError = "Cannot allocate file picker."
			C.host_wake()
			return
		}
	}
}

func (v *Preview) cancelPicker() {
	if picker := v.picker; picker != nil && !picker.cancelled {
		picker.cancelled = true
		if picker.cancel != nil {
			picker.cancel()
		}
		C.picker_cancel(picker.native)
	}
}

func (v *Preview) takeDrop() {
	var path *C.char
	switch C.host_take_drop(&path) {
	case 1:
		v.Open(C.GoString(path))
	case -1:
		v.importError = nativeError().Error()
	}
	C.free(unsafe.Pointer(path))
}

func (v *Preview) startPending() {
	if v.player == nil {
		v.releaseRetiredProxies()
	}
	if v.pendingPath == "" || v.player != nil || v.closing {
		return
	}
	v.player = playback.New(playback.Options{
		MediaPath:      v.pendingPath,
		ShaderCacheDir: v.options.ShaderCacheDir,
		SharedLibrary:  v.library,
		Notify:         func() { C.host_wake() },
	})
	v.player.SetVolume(v.playback.Volume)
	v.pendingPath = ""
	v.state = playback.State{}
	v.failure = nil
	v.stopped, v.started, v.playing, v.suspended = false, false, false, false
	v.frames = 0
}

func (v *Preview) retire() {
	s := v.player.Snapshot()
	if v.renderer != nil && !s.Closing {
		rendered, err := v.renderer.Render(0, false, true)
		if err != nil {
			v.failVideo(err, false)
		}
		if rendered {
			v.renderer.ReportSwap()
		}
	}
	if s.Closing || v.renderer == nil || (s.Idle && !s.Video) {
		if v.proxy.restore != nil {
			v.releaseRenderer()
		} else {
			v.releaseVideo()
		}
		v.player.Shutdown()
	}
	select {
	case <-v.player.Done():
		v.player = nil
		v.state = playback.State{}
		v.retiring = false
		// Trim after the old decoder and renderer release their resources.
		C.host_trim_graphics()
		v.startPending()
	default:
	}
}

func (v *Preview) DrawSource() {
	imgui.PushTextWrapPos()
	defer imgui.PopTextWrapPos()
	if v.importError != "" {
		imgui.TextUnformatted(v.importError)
		imgui.Separator()
	}
	s := v.Source()
	if s.Path == "" {
		imgui.TextUnformatted("Open a video from File > Open Video, or drop one onto the window.")
		return
	}
	imgui.TextUnformatted(s.Path)
	if s.Loading {
		imgui.TextUnformatted("Reading media information...")
		return
	}
	if s.Error != "" {
		imgui.TextUnformatted("Cannot read media information.")
		if imgui.CollapsingHeaderTreeNodeFlags("Details") {
			imgui.TextUnformatted(s.Error)
		}
		return
	}
	v.drawProxy()
	m := s.Metadata
	imgui.Separator()
	imgui.TextUnformatted("Format: " + m.Format)
	if m.Duration != nil {
		imgui.TextUnformatted(fmt.Sprintf("Duration: %s", *m.Duration))
	}
	for _, stream := range m.Streams {
		imgui.TextUnformatted(streamDescription(stream))
	}
}

func streamDescription(s probe.Stream) string {
	text := fmt.Sprintf("#%d %s: %s", s.Index, s.Type, s.Codec)
	if s.Video != nil {
		text += fmt.Sprintf(" · %d × %d", s.Video.Width, s.Video.Height)
		fps := s.Video.AverageFrameRate
		if fps != nil && fps.Denominator > 0 {
			rate := fmt.Sprintf("%.3f", float64(fps.Numerator)/float64(fps.Denominator))
			text += " · " + strings.TrimRight(strings.TrimRight(rate, "0"), ".") + " FPS"
		}
	}
	if s.Audio != nil {
		text += fmt.Sprintf(" · %d ch", s.Audio.Channels)
		if s.Audio.SampleRate != nil {
			text += fmt.Sprintf(" · %d Hz", *s.Audio.SampleRate)
		}
	}
	if s.Title != "" {
		text += " · " + s.Title
	}
	if s.Language != "" {
		text += " (" + s.Language + ")"
	}
	return text
}
