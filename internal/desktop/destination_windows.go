package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/preferences"
)

var errPreparedExportUnavailable = errors.New("Prepared export is no longer available. Prepare it again.")

type destinationControls struct {
	settings preferences.Destination
	conflict *filePicker
	error    string
}

type videoSave struct {
	target         exportfile.Target
	extension      string
	sources        []string
	verifying      atomic.Bool
	conflict       bool
	err            error
	replacementErr error
}

func (s *videoSave) inspect(ctx context.Context, path string) {
	s.target.Path = path
	check := s.target
	switch check.Policy {
	case exportfile.Skip:
		// Skip is decided by the worker, including when a queued job starts later.
		check.Policy = exportfile.Rename
	case exportfile.Overwrite:
		check.Policy = exportfile.Ask
	}
	checked, err := check.Check(s.extension)
	s.target.Path = checked.Path
	if !errors.Is(err, os.ErrExist) {
		s.err = err
		return
	}
	s.verifying.Store(true)
	requestRedraw()
	s.target.Replacement, s.replacementErr = exportfile.CaptureReplacement(ctx, checked.Path, s.sources...)
	if s.target.Policy == exportfile.Overwrite {
		s.err = s.replacementErr
	} else {
		s.conflict = true
	}
}

func (v *Preview) beginExportSave(format domain.Container, filename string, mode domain.ExportMode, sources ...string) bool {
	if v.closing || v.picker != nil || v.wantDialog || v.destination.conflict != nil {
		return false
	}
	settings := v.destination.settings
	notice := "If this name is taken, a free name will be chosen."
	switch settings.Collision {
	case exportfile.Ask:
		notice = "If this name is taken, you will be asked what to do."
	case exportfile.Overwrite:
		notice = "An existing file at this path will be replaced after the export is verified."
	case exportfile.Skip:
		notice = "If this name is taken, the export will be skipped."
	}
	name, directory, message := C.CString(filename), C.CString(settings.Directory), C.CString(notice)
	defer C.free(unsafe.Pointer(name))
	defer C.free(unsafe.Pointer(directory))
	defer C.free(unsafe.Pointer(message))
	formatID := C.PICKER_MP4
	if format == domain.MKV {
		formatID = C.PICKER_MKV
	}
	save := &videoSave{target: exportfile.Target{Policy: settings.Collision}, extension: "." + string(format)}
	if settings.Collision == exportfile.Ask || settings.Collision == exportfile.Overwrite {
		save.sources = append(save.sources, v.Source().Path)
		for _, clip := range v.importedAudio.clips {
			save.sources = append(save.sources, clip.Path)
		}
		save.sources = append(save.sources, sources...)
	}
	native := C.picker_create_export(C.host_window_handle(), C.picker_format(formatID), name, directory, message)
	return v.startPicker(&filePicker{native: native, save: true, saveMode: mode, video: save})
}

func (v *Preview) saveDestinationSettings(settings preferences.Destination) {
	if err := settings.Validate(); err != nil {
		v.destination.error = err.Error()
		return
	}
	v.destination.settings, v.destination.error = settings, ""
	if v.preferences != nil {
		config := v.preferences.Snapshot().Config
		config.Destination = settings
		v.preferences.Submit(config)
	}
}

func (v *Preview) finishDestinationFolder(status int, path, diagnostic string) {
	if status == 1 {
		settings := v.destination.settings
		settings.Directory = path
		v.saveDestinationSettings(settings)
	} else if status < 0 {
		v.destination.error = diagnostic
	}
}

func (v *Preview) requestDefaultDestinationFolder() {
	if v.picker != nil || v.wantDialog || v.destination.conflict != nil {
		return
	}
	dir := C.CString(v.destination.settings.Directory)
	started := v.startPicker(&filePicker{native: C.picker_create_folder(C.host_window_handle(), dir), folder: true})
	C.free(unsafe.Pointer(dir))
	if !started {
		v.destination.error = "Cannot open the folder picker."
	}
}

func (v *Preview) drawDestinationMenu() {
	if !imgui.BeginMenu("Export destination") {
		return
	}
	defer imgui.EndMenu()
	settings := v.destination.settings
	imgui.PushTextWrapPosV(imgui.CursorPosX() + imgui.FontSize()*34)
	if settings.Directory != "" {
		imgui.TextWrapped("Default folder: " + settings.Directory)
	} else {
		imgui.TextUnformatted("Default folder: Windows dialog folder")
	}
	if v.destination.error != "" {
		imgui.TextWrapped(v.destination.error)
	}
	imgui.PopTextWrapPos()
	if imgui.MenuItemBoolV("Choose default folder...", "", false, v.picker == nil && !v.wantDialog && v.destination.conflict == nil) {
		dir := C.CString(settings.Directory)
		started := v.startPicker(&filePicker{native: C.picker_create_folder(C.host_window_handle(), dir), folder: true})
		C.free(unsafe.Pointer(dir))
		if !started {
			v.destination.error = "Cannot open the folder picker."
		}
	}
	if imgui.MenuItemBoolV("Use Windows dialog folder", "", false, settings.Directory != "") {
		settings.Directory = ""
		v.saveDestinationSettings(settings)
	}
	imgui.Separator()
	imgui.TextUnformatted("When the filename already exists")
	for _, choice := range [...]struct {
		name   string
		policy exportfile.CollisionPolicy
	}{{"Rename", exportfile.Rename}, {"Ask", exportfile.Ask}, {"Overwrite", exportfile.Overwrite}, {"Skip", exportfile.Skip}} {
		if imgui.MenuItemBoolV(choice.name, "", settings.Collision == choice.policy, true) {
			settings.Collision = choice.policy
			v.saveDestinationSettings(settings)
		}
	}
}

func (v *Preview) finishVideoSave(picker *filePicker, diagnostic string) {
	if picker.status < 0 {
		v.videoSaveMessage(picker, diagnostic)
		return
	}
	if picker.status == 0 {
		return
	}
	if err := picker.video.err; err != nil {
		v.videoSaveMessage(picker, err.Error())
		return
	}
	if picker.video.conflict {
		v.destination.conflict = picker
		return
	}
	v.submitVideoSave(picker, picker.video.target)
}

func (v *Preview) submitVideoSave(picker *filePicker, target exportfile.Target) {
	if picker.queue != nil {
		picker.queue.input.Collision = target.Policy
		picker.queue.input.Replacement = target.Replacement
		v.finishQueuePicker(picker.queue, 1, target.Path, "")
		return
	}
	if picker.saveMode == domain.StreamCopy {
		if !v.startTrimTo(target) {
			v.videoSaveMessage(picker, errPreparedExportUnavailable.Error())
		}
		return
	}
	if err := v.startEncodeTo(target); err != nil {
		v.videoSaveMessage(picker, err.Error())
	}
}

func (v *Preview) videoSaveMessage(picker *filePicker, diagnostic string) {
	switch {
	case picker.queue != nil:
		v.queue.error = diagnostic
	case picker.saveMode == domain.StreamCopy:
		v.trim.error = diagnostic
	default:
		v.encoding.error = diagnostic
	}
}

func (v *Preview) drawDestinationVerification() {
	const title = "Checking export destination"
	picker := v.picker
	verifying := picker != nil && picker.video != nil && picker.video.verifying.Load()
	if verifying && !imgui.IsPopupOpenStr(title) {
		imgui.OpenPopupStr(title)
	}
	if !imgui.IsPopupOpenStr(title) {
		return
	}
	s := uiScale()
	prepareModalPopup(380 * s)
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(title, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		return
	}
	defer imgui.EndPopup()
	if !verifying {
		imgui.CloseCurrentPopup()
		return
	}
	v.shortcuts.blocked = true
	if picker.cancelled {
		imgui.TextDisabled("Cancelling destination check…")
		return
	}
	imgui.TextWrapped("Inspecting the existing file before approving replacement.")
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	if imgui.ButtonV("Cancel###dest_verify_cancel", imgui.Vec2{X: 0, Y: 28 * s}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		v.cancelPicker()
	}
}

func (v *Preview) drawDestinationConflict() {
	picker := v.destination.conflict
	if picker == nil {
		return
	}
	v.shortcuts.blocked = true
	const title = "Export name already exists"
	if picker.video.conflict {
		imgui.OpenPopupStr(title)
		picker.video.conflict = false
	}
	s := uiScale()
	prepareModalPopup(480 * s)
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(title, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		return
	}
	defer imgui.EndPopup()
	target := picker.video.target
	imgui.TextDisabled("A file already exists at this destination:")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	pushThemeFont(themeFontMono, 11)
	imgui.TextWrapped(target.Path)
	popThemeFont()
	if err := picker.video.replacementErr; err != nil {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard(err.Error(), themeColWarn)
	}
	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	btnH := 28 * s
	if accentButton("Rename export###conflict_rename", imgui.Vec2{X: 0, Y: btnH}) {
		target.Policy, target.Replacement = exportfile.Rename, nil
		v.submitVideoSave(picker, target)
		v.destination.conflict = nil
	}
	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(target.Replacement == nil)
	if imgui.ButtonV("Overwrite file###conflict_overwrite", imgui.Vec2{X: 0, Y: btnH}) {
		target.Policy = exportfile.Overwrite
		v.submitVideoSave(picker, target)
		v.destination.conflict = nil
	}
	imgui.EndDisabled()
	imgui.SameLineV(0, 8*s)
	if imgui.ButtonV("Skip###conflict_skip", imgui.Vec2{X: 0, Y: btnH}) {
		v.videoSaveMessage(picker, exportfile.ErrSkipped.Error())
		v.destination.conflict = nil
	}
	imgui.SameLineV(0, 8*s)
	if imgui.ButtonV("Cancel###conflict_cancel", imgui.Vec2{X: 0, Y: btnH}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		v.destination.conflict = nil
	}
	if v.destination.conflict == nil {
		imgui.CloseCurrentPopup()
	}
}
