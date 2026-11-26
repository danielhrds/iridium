package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/project"
)

const exitPromptTitle = "Close Video Editor?"

// exitControls asks before a window close discards edits or cancels an export.
type exitControls struct {
	baseline      *project.Document
	needsBaseline bool
	requested     bool
	saving        bool
	approved      bool
}

func (v *Preview) resetEditBaseline() {
	v.exit.baseline, v.exit.needsBaseline = nil, true
}

// captureEditBaseline records the edits of a newly opened video or project once it is usable.
func (v *Preview) captureEditBaseline() {
	if v.exit.needsBaseline && v.controlsAvailable() {
		edits := v.projectEdits()
		v.exit.baseline, v.exit.needsBaseline = &edits, false
	}
}

func (v *Preview) unsavedEdits() bool {
	return v.exit.baseline != nil && !project.SameEdits(*v.exit.baseline, v.projectEdits())
}

func (v *Preview) exportRunning() bool {
	return v.exportBusy() || v.queue.manager != nil && v.queue.manager.Snapshot().RunningID != 0
}

func (v *Preview) canSaveProject() bool {
	return v.picker == nil && !v.wantDialog && v.project.task == nil && !v.exportBusy() &&
		v.controlsAvailable() && v.selection.rangeValue.ready()
}

// requestClose reports whether the window may close now; otherwise it opens the confirmation.
func (v *Preview) requestClose() bool {
	if v.exit.approved || !v.unsavedEdits() && !v.exportRunning() {
		return true
	}
	v.exit.requested = true
	C.host_restore()
	return false
}

func (v *Preview) finishCloseSave(saved bool) {
	if v.exit.saving {
		v.exit.saving = false
		v.exit.approved = saved
	}
}

func (v *Preview) drawExitPrompt() {
	u := &v.exit
	if u.requested {
		imgui.OpenPopupStr(exitPromptTitle)
		u.requested = false
	}
	if !imgui.IsPopupOpenStr(exitPromptTitle) {
		return
	}
	imgui.SetNextWindowSizeV(imgui.Vec2{X: min(imgui.MainViewport().WorkSize().X*.95, imgui.FontSize()*28)}, imgui.CondAppearing)
	if !imgui.BeginPopupModalV(exitPromptTitle, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings) {
		return
	}
	defer imgui.EndPopup()
	unsaved, exporting := v.unsavedEdits(), v.exportRunning()
	if unsaved {
		imgui.TextWrapped("The current edit has unsaved changes.")
	}
	if exporting {
		imgui.TextWrapped("An export is running. Closing the editor cancels it.")
	}
	if u.saving {
		imgui.TextUnformatted("Saving project…")
	} else if v.project.status != "" && v.project.status != "Project saved." {
		imgui.TextWrapped(v.project.status)
	}
	imgui.BeginDisabledV(u.saving)
	if unsaved {
		imgui.BeginDisabledV(!v.canSaveProject())
		if imgui.Button("Save Project…") {
			u.saving = true
			v.requestProjectPicker(projectSave)
			u.saving = v.picker != nil
		}
		imgui.EndDisabled()
		imgui.SameLine()
	}
	closeLabel := "Close anyway"
	if unsaved {
		closeLabel = "Close without saving"
	}
	if imgui.Button(closeLabel) {
		u.approved = true
		imgui.CloseCurrentPopup()
	}
	imgui.SameLine()
	if imgui.Button("Cancel") || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		imgui.CloseCurrentPopup()
	}
	imgui.EndDisabled()
	if unsaved && v.exportBusy() {
		imgui.TextWrapped("Saving is available after the export finishes.")
	}
}
