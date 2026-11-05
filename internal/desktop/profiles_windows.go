package desktop

import (
	"errors"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/preferences"
)

type profileControls struct {
	name, validation, status string
}

func (v *Preview) saveExportProfile(name string) error {
	export := v.exportPreferences()
	if export.Mode == domain.StreamCopy {
		// These controls are inactive in Stream Copy.
		export.FPS, export.LimitSize = 0, false
	}
	config := v.preferences.Snapshot().Config
	config.Profiles = append(config.Profiles, preferences.ExportProfile{
		Name: strings.TrimSpace(name), Export: export, Collision: v.destination.settings.Collision,
	})
	if err := config.Validate(); err != nil {
		return err
	}
	if !v.preferences.Submit(config) {
		return errors.New("could not add the export profile")
	}
	return nil
}

func (v *Preview) applyExportProfile(profile preferences.ExportProfile) {
	v.applyExportPreferences(profile.Export)
	v.destination.settings.Collision = profile.Collision
	config := v.preferences.Snapshot().Config
	config.Export = profile.Export
	config.Destination = v.destination.settings
	v.preferences.Submit(config)
	v.visualChanged()
}

func (v *Preview) drawExportProfiles(focused bool) {
	if v.preferences == nil {
		return
	}
	u := &v.profiles
	const title = "Save export profile"
	imgui.BeginDisabledV(!focused || v.exportBusy() || v.project.task != nil || v.destination.conflict != nil)
	imgui.SetNextItemWidth(-1)
	if imgui.BeginCombo("##apply export profile", "Apply profile") {
		profiles := v.preferences.Snapshot().Config.Profiles
		if len(profiles) == 0 {
			imgui.TextDisabled("No saved profiles.")
		}
		for index, profile := range profiles {
			imgui.PushIDInt(int32(index))
			pos := imgui.CursorScreenPos()
			size := imgui.CalcTextSizeV(profile.Name, false, 0)
			if imgui.SelectableBoolV("##profile", false, 0, size) {
				v.applyExportProfile(profile)
				u.status = "Applied profile " + profile.Name
			}
			// Draw the name as text so ImGui keeps any "##" in it.
			imgui.WindowDrawList().AddTextVec2(pos, imgui.ColorU32Col(imgui.ColText), profile.Name)
			imgui.PopID()
		}
		imgui.EndCombo()
	}
	if imgui.Button("Save as profile...") {
		u.name, u.validation = "", ""
		imgui.OpenPopupStr(title)
	}
	imgui.EndDisabled()
	if u.status != "" {
		imgui.TextWrapped(u.status)
		if _, saveError := v.preferences.Messages(); saveError != "" {
			imgui.TextWrapped("Preferences could not be saved: " + saveError)
		}
	}
	if !imgui.IsPopupOpenStr(title) {
		return
	}
	imgui.SetNextWindowSizeV(imgui.Vec2{X: min(imgui.MainViewport().WorkSize().X*.95, imgui.FontSize()*28)}, imgui.CondAppearing)
	if !imgui.BeginPopupModalV(title, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings) {
		return
	}
	defer imgui.EndPopup()
	imgui.TextWrapped("Save the export settings and filename conflict policy.")
	if imgui.IsWindowAppearing() {
		imgui.SetKeyboardFocusHere()
	}
	imgui.SetNextItemWidth(-1)
	enter := imgui.InputTextWithHint("##profile name", "Profile name", &u.name, imgui.InputTextFlagsEnterReturnsTrue, nil)
	if imgui.Button("Save profile") || enter {
		if err := v.saveExportProfile(u.name); err != nil {
			u.validation = err.Error()
		} else {
			u.status = "Added profile " + strings.TrimSpace(u.name)
			imgui.CloseCurrentPopup()
		}
	}
	imgui.SameLine()
	if imgui.Button("Cancel") || imgui.IsKeyPressedBool(imgui.KeyEscape) {
		imgui.CloseCurrentPopup()
	}
	if u.validation != "" {
		imgui.TextWrapped(u.validation)
	}
}
