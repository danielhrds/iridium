package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/project"
)

// The prompts share one popup ID so a close request can take over an open prompt.
const (
	exitPromptTitle        = "Close Iridium?###unsaved-changes"
	openVideoPromptTitle   = "Open another video?###unsaved-changes"
	openProjectPromptTitle = "Open another project?###unsaved-changes"
)

// exitControls asks before closing the window or opening other media discards edits or cancels an export.
type exitControls struct {
	baseline      *project.Document
	needsBaseline bool
	requested     bool
	saving        bool
	approved      bool
	dismiss       bool
	open          *pendingOpen
}

// pendingOpen is the latest video or project chosen while the current edit was unsaved.
type pendingOpen struct {
	path    string
	project bool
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
	v.exit.open = nil
	if v.exit.approved || !v.unsavedEdits() && !v.exportRunning() {
		return true
	}
	v.exit.requested = true
	C.host_restore()
	return false
}

// confirmOpen reports whether other media may replace the session now; otherwise it asks first.
// Replacing the video cancels a direct export; opening a project is refused during one.
func (v *Preview) confirmOpen(path string, isProject bool) bool {
	if !v.unsavedEdits() && (isProject || !v.exportBusy()) {
		return true
	}
	v.exit.open = &pendingOpen{path: path, project: isProject}
	v.exit.requested = true
	return false
}

func (v *Preview) openPending() {
	open := v.exit.open
	v.exit.open = nil
	switch {
	case open == nil:
	case open.project:
		v.openProjectFile(open.path)
	default:
		v.openVideo(open.path)
	}
}

func (v *Preview) finishCloseSave(saved bool) {
	if !v.exit.saving {
		return
	}
	v.exit.saving = false
	switch {
	case !saved:
	case v.exit.open != nil:
		v.openPending()
		v.exit.dismiss = true
	default:
		v.exit.approved = true
	}
}

func (v *Preview) drawExitPrompt() {
	u := &v.exit
	title := exitPromptTitle
	if u.open != nil {
		title = openVideoPromptTitle
		if u.open.project {
			title = openProjectPromptTitle
		}
	}
	if u.requested {
		imgui.OpenPopupStr(title)
		u.requested = false
	}
	if !imgui.IsPopupOpenStr(title) {
		u.dismiss = false
		return
	}
	s := uiScale()
	prepareModalPopup(440 * s)
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(title, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		return
	}
	defer imgui.EndPopup()
	if u.dismiss {
		u.dismiss = false
		imgui.CloseCurrentPopup()
		return
	}
	opening := u.open != nil
	unsaved, exporting := v.unsavedEdits(), v.exportRunning()
	if opening {
		exporting = !u.open.project && v.exportBusy()
	}
	if unsaved {
		imgui.TextWrapped("The current edit has unsaved changes.")
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}
	switch {
	case exporting && opening:
		drawNoticeCard("An export is currently running. Opening another video will cancel it.", themeColWarn)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	case exporting:
		drawNoticeCard("An export is currently running. Closing Iridium will cancel it.", themeColWarn)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}
	if u.saving {
		imgui.TextDisabled("Saving project…")
	} else if v.project.status != "" && v.project.status != "Project saved." {
		drawNoticeCard(v.project.status, themeColDanger)
	}
	if unsaved && v.exportBusy() {
		imgui.TextDisabled("Saving is available once the running export finishes.")
	}
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	imgui.BeginDisabledV(u.saving)
	btnH := 28 * s
	if unsaved {
		imgui.BeginDisabledV(!v.canSaveProject())
		if accentButton("Save Project…", imgui.Vec2{X: 0, Y: btnH}) {
			u.saving = true
			v.requestProjectPicker(projectSave)
			u.saving = v.picker != nil
		}
		imgui.EndDisabled()
		imgui.SameLineV(0, 8*s)
	}
	proceed := "Close anyway"
	switch {
	case opening && unsaved:
		proceed = "Discard changes"
	case opening:
		proceed = "Open anyway"
	case unsaved:
		proceed = "Close without saving"
	}
	if imgui.ButtonV(proceed, imgui.Vec2{X: 0, Y: btnH}) {
		if opening {
			v.openPending()
		} else {
			u.approved = true
		}
		imgui.CloseCurrentPopup()
	}
	imgui.SameLineV(0, 8*s)
	if imgui.ButtonV("Cancel", imgui.Vec2{X: 0, Y: btnH}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		u.open = nil
		imgui.CloseCurrentPopup()
	}
	imgui.EndDisabled()
}
