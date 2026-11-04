package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/frame"
	"video-editor/internal/mediatools"
	"video-editor/internal/videofilter"
)

type frameResult struct {
	result frame.Result
	err    error
}
type frameTask struct {
	cancel    context.CancelFunc
	done      chan frameResult
	discarded bool
}
type frameControls struct {
	pending, withEdits bool
	generation         uint64
	request            *frame.Request
	task               *frameTask
	status             string
}

func (v *Preview) frameCaptureAvailable() bool {
	return v.controlsAvailable() && v.state.HasPosition && !v.inAudioTail() && !v.scrubbing && !v.state.Seeking && !v.player.Moving() && v.sequenceStep.move == 0
}

func (v *Preview) requestFrameSave(withEdits bool) {
	if !v.frameCaptureAvailable() || v.exportBusy() || v.picker != nil || v.wantDialog {
		return
	}
	source := v.Source()
	if source.Loading || source.Error != "" {
		return
	}
	v.clearSequencePlayback()
	v.seekResume = false
	v.player.SetPaused(true)
	v.frame.pending, v.frame.withEdits, v.frame.generation, v.frame.status = true, withEdits, source.Generation, ""
	C.host_wake()
}

func (v *Preview) captureFrameRequest() (frame.Request, error) {
	source := v.Source()
	r := frame.Request{Source: source.Metadata, Stream: -1, Position: v.state.Position}
	if source.Generation != v.frame.generation || source.Loading || source.Error != "" {
		return r, errors.New("source changed before PNG extraction")
	}
	for _, stream := range source.Metadata.Streams {
		if stream.Video != nil && !stream.Video.AttachedPicture {
			r.Stream = stream.Index
			break
		}
	}
	if r.Stream < 0 {
		return r, errors.New("source has no video frame to save")
	}
	if v.frame.withEdits {
		if err := v.encoding.profile.Resolution.Validate(); err != nil {
			return r, err
		}
		r.Transform = v.videoTransform()
		p := v.encoding.profile
		r.Output = videofilter.Output{Size: image.Pt(p.Resolution.Width, p.Resolution.Height), Mode: p.ScaleMode}
	}
	return r, nil
}

func (v *Preview) updateFrameExport() {
	u := &v.frame
	if task := u.task; task != nil {
		select {
		case outcome := <-task.done:
			u.task = nil
			if !task.discarded {
				switch {
				case errors.Is(outcome.err, context.Canceled):
					u.status = "PNG export cancelled."
				case outcome.err != nil:
					u.status = "Cannot save PNG: " + outcome.err.Error()
				default:
					u.status = fmt.Sprintf("PNG saved: %s (%d × %d)", filepath.Base(outcome.result.Path), outcome.result.Size.X, outcome.result.Size.Y)
				}
			}
		default:
		}
	}
	if u.pending && v.state.ControlError != "" {
		u.pending, u.status = false, "Cannot select PNG frame: "+v.state.ControlError
	}
	if !u.pending || !v.state.Paused || !v.frameCaptureAvailable() {
		return
	}
	u.pending = false
	r, err := v.captureFrameRequest()
	if err != nil {
		u.status = err.Error()
		return
	}
	name := strings.TrimSuffix(filepath.Base(r.Source.Path), filepath.Ext(r.Source.Path)) + "-frame-" + strings.ReplaceAll(timecode(r.Position, true), ":", "-") + ".png"
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	u.request = &r
	if !v.startPicker(&filePicker{native: C.picker_create_save(C.host_window_handle(), C.PICKER_PNG, cname), save: true, frame: true}) {
		u.request, u.status = nil, "Cannot open PNG file picker."
	}
}

func (v *Preview) finishFramePicker(status int, path, diagnostic string) {
	u := &v.frame
	r := u.request
	u.request = nil
	if status != 1 {
		if status < 0 {
			u.status = diagnostic
		}
		return
	}
	if r == nil || u.generation != v.Source().Generation || v.closing {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &frameTask{cancel: cancel, done: make(chan frameResult, 1)}
	u.task, u.status = task, ""
	tools := mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath}
	go func() {
		defer cancel()
		result, err := frame.Export(ctx, tools, *r, path)
		task.done <- frameResult{result: result, err: err}
		C.host_wake()
	}()
}

func (v *Preview) cancelFrameExport(discard bool) {
	u := &v.frame
	u.pending, u.request = false, nil
	if task := u.task; task != nil {
		task.discarded = task.discarded || discard
		task.cancel()
	}
	if v.picker != nil && v.picker.frame {
		C.picker_cancel(v.picker.native)
	}
	if discard {
		u.status = ""
	}
}

func (v *Preview) drawFrameExportControls() {
	u := &v.frame
	if u.pending || u.task != nil {
		imgui.TextUnformatted("Saving PNG...")
		imgui.SameLine()
		if imgui.Button("Cancel PNG") {
			v.cancelFrameExport(false)
		}
	} else {
		imgui.BeginDisabledV(!v.frameCaptureAvailable() || v.exportBusy() || v.picker != nil || v.wantDialog || !windowFocused())
		if imgui.Button("Save frame as PNG...") {
			imgui.OpenPopupStr("##save frame")
		}
		if imgui.BeginItemTooltip() {
			imgui.TextUnformatted("Pauses playback and saves the selected source frame at full resolution.")
			imgui.EndTooltip()
		}
		if imgui.BeginPopup("##save frame") {
			if imgui.MenuItemBool("Original PNG...") {
				v.requestFrameSave(false)
			}
			if imgui.MenuItemBool("PNG with edits...") {
				v.requestFrameSave(true)
			}
			imgui.EndPopup()
		}
		imgui.EndDisabled()
	}
	if u.status != "" {
		imgui.TextWrapped(u.status)
	}
}
