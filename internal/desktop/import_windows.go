package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/playback"
	"video-editor/internal/probe"
	"video-editor/internal/source"
)

// Open requests a source replacement on the render thread. Only the latest path is retained.
func (v *Preview) Open(path string) {
	if v.closing || path == "" || v.source == nil {
		return
	}
	v.resetCutAnalysis()
	v.resetTrim()
	v.resetEncode()
	v.thumbnails.clear()
	v.source.Load(path)
	v.pendingPath = path
	v.importError = ""
	v.ready = false
	v.scrubbing = false
	v.seekResume = false
	v.seekFinish = 0
	v.clearSequencePlayback()
	v.seekPosition = 0
	v.seekTarget = 0
	v.timeline = timelineControls{}
	v.selection = selectionControls{}
	v.segments = segmentControls{}
	if v.player != nil {
		v.retiring = true
		v.player.Stop()
	}
	C.host_wake()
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
	native   *C.file_picker
	done     chan struct{}
	status   int
	save     bool
	saveMode domain.ExportMode
}

func (v *Preview) beginExportSave(format domain.Container, filename string, mode domain.ExportMode) bool {
	if v.closing || v.picker != nil || v.wantDialog {
		return false
	}
	name := C.CString(filename)
	defer C.free(unsafe.Pointer(name))
	mkv := C.int(0)
	if format == domain.MKV {
		mkv = 1
	}
	picker := &filePicker{native: C.picker_create_save(C.host_window_handle(), mkv, name), done: make(chan struct{}), save: true, saveMode: mode}
	if picker.native == nil {
		return false
	}
	v.picker = picker
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		picker.status = int(C.picker_show(picker.native))
		close(picker.done)
		C.host_wake()
	}()
	return true
}

func (v *Preview) pickFile() {
	if v.picker != nil {
		if v.closing {
			C.picker_cancel(v.picker.native)
		}
		select {
		case <-v.picker.done:
			switch v.picker.status {
			case 1:
				if v.picker.save {
					if v.picker.saveMode == domain.Reencode {
						v.startEncode(C.GoString(C.picker_path(v.picker.native)))
					} else {
						v.startTrim(C.GoString(C.picker_path(v.picker.native)))
					}
				} else {
					v.Open(C.GoString(C.picker_path(v.picker.native)))
				}
			case -1:
				if v.picker.save {
					if v.picker.saveMode == domain.Reencode {
						v.encoding.error = C.GoString(C.picker_error(v.picker.native))
					} else {
						v.trim.error = C.GoString(C.picker_error(v.picker.native))
					}
				} else {
					v.importError = C.GoString(C.picker_error(v.picker.native))
				}
			}
			C.picker_free(v.picker.native)
			v.picker = nil
		default:
		}
	}
	if v.wantDialog && v.picker == nil && !v.closing {
		v.wantDialog = false
		picker := &filePicker{native: C.picker_create(C.host_window_handle()), done: make(chan struct{})}
		if picker.native == nil {
			v.importError = "Cannot allocate file picker."
			C.host_wake()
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
	if v.pendingPath == "" || v.player != nil || v.closing {
		return
	}
	v.player = playback.New(playback.Options{MediaPath: v.pendingPath, SharedLibrary: v.library, Notify: func() { C.host_wake() }})
	v.pendingPath = ""
	v.state = playback.State{}
	v.failure = nil
	v.stopped, v.started, v.playing, v.suspended = false, false, false, false
	v.frames = 0
}

func (v *Preview) retire() {
	s := v.player.Snapshot()
	if v.renderer != nil {
		rendered, err := v.renderer.Render(0, false, true)
		if err != nil {
			v.fail(err)
		}
		if rendered {
			v.renderer.ReportSwap()
		}
	}
	if v.renderer == nil || (s.Idle && !s.Video) {
		v.releaseVideo()
		v.player.Shutdown()
	}
	select {
	case <-v.player.Done():
		v.player = nil
		v.state = playback.State{}
		v.retiring = false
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
		imgui.TextUnformatted("Open a video from File > Open, or drop one onto the window.")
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
