package desktop

import (
	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/preferences"
	"video-editor/internal/reencode"
)

func (v *Preview) applyExportPreferences(p preferences.Export) {
	e := &v.encoding
	e.mode, e.profile, e.fps = p.Mode, p.Profile, p.FPS
	e.limitSize, e.sizePresetMB = p.LimitSize, p.SizePresetMB
	e.customSizeLimit, e.customMaxMB = p.CustomSizeLimit, p.CustomMaxMB
	e.customResolution, e.customSize = p.CustomResolution, p.CustomSize
	e.audioOutput = p.AudioOutput
	v.cuts.format = p.Container
	e.preset = -1
	for i, preset := range reencode.BuiltinProfiles() {
		if e.profile.Name == preset.Name && e.profile.VideoEncoder == preset.VideoEncoder && e.profile.CRF == preset.CRF && e.profile.Speed == preset.Speed && e.profile.AudioKbps == preset.AudioKbps && (e.profile.RateControl == "" || e.profile.RateControl == reencode.Quality) {
			e.preset = i
			break
		}
	}
}

func (v *Preview) exportPreferences() preferences.Export {
	e := &v.encoding
	e.initialize()
	return preferences.Export{
		Mode: e.mode, Container: v.cuts.format, Profile: e.profile, FPS: e.fps,
		LimitSize: e.limitSize, SizePresetMB: e.sizePresetMB, CustomSizeLimit: e.customSizeLimit, CustomMaxMB: e.customMaxMB,
		CustomResolution: e.customResolution, CustomSize: e.customSize, AudioOutput: e.audioOutput,
	}
}

func (v *Preview) rememberExportPreferences() {
	if v.preferences != nil {
		config := v.preferences.Snapshot().Config
		config.Export = v.exportPreferences()
		v.preferences.Submit(config)
	}
}

func (v *Preview) restoreDefaultPreferences() {
	if v.exportBusy() || v.picker != nil || v.wantDialog || v.project.task != nil {
		return
	}
	v.applyExportPreferences(preferences.Defaults().Export)
	v.visualChanged()
	if v.preferences != nil {
		v.preferences.ResetExport()
	}
}

func (v *Preview) drawPreferencesMenu() {
	var notice, saveError string
	label := "Settings"
	if v.preferences != nil {
		notice, saveError = v.preferences.Messages()
		if saveError != "" || notice != "" {
			label = "Settings (!)"
		}
	}
	if !imgui.BeginMenu(label + "###preferences") {
		return
	}
	defer imgui.EndMenu()
	if imgui.MenuItemBool("Keyboard shortcuts…") {
		v.shortcuts.requested = true
	}
	v.drawDestinationMenu()
	v.drawProxySettings()
	if imgui.MenuItemBool("Windows Send To...") {
		v.sendTo.requested = true
	}
	imgui.PushTextWrapPosV(imgui.CursorPosX() + imgui.FontSize()*36)
	imgui.TextWrapped("Export options are remembered between sessions. Projects keep their own settings.")
	if saveError != "" {
		imgui.TextWrapped("Preferences could not be saved: " + saveError)
	} else if notice != "" {
		imgui.TextWrapped(notice)
	}
	imgui.PopTextWrapPos()
	imgui.BeginDisabledV(v.exportBusy() || v.picker != nil || v.wantDialog || v.project.task != nil)
	if imgui.MenuItemBool("Restore default export settings") {
		v.restoreDefaultPreferences()
	}
	imgui.EndDisabled()
}
