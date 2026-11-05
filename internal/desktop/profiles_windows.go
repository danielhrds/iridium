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
	imported                 *preferences.ExportProfile
}

func (v *Preview) saveExportProfile(name string) error {
	export := v.exportPreferences()
	if export.Mode == domain.StreamCopy {
		// These controls are inactive in Stream Copy.
		export.FPS, export.LimitSize = 0, false
	}
	return v.addExportProfile(preferences.ExportProfile{
		Name: strings.TrimSpace(name), Export: export, Collision: v.destination.settings.Collision,
	})
}

func (v *Preview) addExportProfile(profile preferences.ExportProfile) error {
	config := v.preferences.Snapshot().Config
	config.Profiles = append(config.Profiles, profile)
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
	imgui.BeginDisabledV(!focused || v.exportBusy() || v.project.task != nil || v.destination.conflict != nil)
	if profile, ok := v.chooseExportProfile("Apply profile"); ok {
		v.applyExportProfile(profile)
		u.status = "Applied profile " + profile.Name
	}
	if imgui.Button("Save as profile...") {
		u.name, u.validation = "", ""
		imgui.OpenPopupStr("Save export profile")
	}
	sameLineIfFits("Import profile...")
	if imgui.Button("Import profile...") {
		v.requestProfileTransfer(nil)
	}
	if profile, ok := v.chooseExportProfile("Export profile"); ok {
		v.requestProfileTransfer(&profile)
	}
	imgui.EndDisabled()
	if u.status != "" {
		imgui.TextWrapped(u.status)
		if _, saveError := v.preferences.Messages(); saveError != "" {
			imgui.TextWrapped("Preferences could not be saved: " + saveError)
		}
	}
	v.drawProfileNameDialog()
}

func (v *Preview) chooseExportProfile(label string) (preferences.ExportProfile, bool) {
	imgui.SetNextItemWidth(-1)
	if !imgui.BeginCombo("##"+label, label) {
		return preferences.ExportProfile{}, false
	}
	defer imgui.EndCombo()
	profiles := v.preferences.Snapshot().Config.Profiles
	if len(profiles) == 0 {
		imgui.TextDisabled("No saved profiles.")
	}
	for index, profile := range profiles {
		imgui.PushIDInt(int32(index))
		pos := imgui.CursorScreenPos()
		size := imgui.CalcTextSizeV(profile.Name, false, 0)
		selected := imgui.SelectableBoolV("##profile", false, 0, size)
		// Draw the name as text so ImGui keeps any "##" in it.
		imgui.WindowDrawList().AddTextVec2(pos, imgui.ColorU32Col(imgui.ColText), profile.Name)
		imgui.PopID()
		if selected {
			return profile, true
		}
	}
	return preferences.ExportProfile{}, false
}

func (v *Preview) drawProfileNameDialog() {
	u := &v.profiles
	title := "Save export profile"
	if u.imported != nil {
		title = "Name for imported profile"
		if !imgui.IsPopupOpenStr(title) {
			imgui.OpenPopupStr(title)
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
	if u.imported == nil {
		imgui.TextWrapped("Save the export settings and filename conflict policy.")
	} else {
		imgui.TextWrapped("A profile named " + u.imported.Name + " already exists. Enter a new name for the imported profile.")
	}
	if imgui.IsWindowAppearing() {
		imgui.SetKeyboardFocusHere()
	}
	imgui.SetNextItemWidth(-1)
	enter := imgui.InputTextWithHint("##profile name", "Profile name", &u.name, imgui.InputTextFlagsEnterReturnsTrue|imgui.InputTextFlagsAutoSelectAll, nil)
	action := "Save profile"
	if u.imported != nil {
		action = "Import profile"
	}
	if imgui.Button(action) || enter {
		if err := v.confirmProfileName(); err != nil {
			u.validation = err.Error()
		} else {
			imgui.CloseCurrentPopup()
		}
	}
	imgui.SameLine()
	if imgui.Button("Cancel") || imgui.IsKeyPressedBool(imgui.KeyEscape) {
		u.imported = nil
		imgui.CloseCurrentPopup()
	}
	if u.validation != "" {
		imgui.TextWrapped(u.validation)
	}
}

func (v *Preview) confirmProfileName() error {
	u := &v.profiles
	name := strings.TrimSpace(u.name)
	if u.imported == nil {
		if err := v.saveExportProfile(name); err != nil {
			return err
		}
		u.status = "Added profile " + name
		return nil
	}
	profile := *u.imported
	profile.Name = name
	if err := v.addExportProfile(profile); err != nil {
		return err
	}
	u.imported, u.status = nil, "Imported profile "+name
	return nil
}
