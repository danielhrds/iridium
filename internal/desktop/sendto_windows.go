package desktop

import (
	"errors"
	"os"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/preferences"
	"video-editor/internal/sendto"
)

type sendToControls struct {
	requested       bool
	profile, status string
	result          chan string
}

func (v *Preview) loadStartupProfile(profiles []preferences.ExportProfile, name string) bool {
	for _, profile := range profiles {
		if strings.EqualFold(profile.Name, name) {
			v.applyExportPreferences(profile.Export)
			v.destination.settings.Collision = profile.Collision
			v.profiles.status = "Loaded profile " + profile.Name
			return true
		}
	}
	return false
}

func (v *Preview) changeSendTo(install bool) {
	u := &v.sendTo
	if v.closing || u.result != nil {
		return
	}
	profile := u.profile
	result := make(chan string, 1)
	u.result = result
	u.status = "Updating Send To..."
	go func() {
		err := sendto.Change(profile, install)
		switch {
		case !install && errors.Is(err, os.ErrNotExist):
			result <- "This shortcut is already absent."
		case install && errors.Is(err, os.ErrExist):
			result <- "A file already uses this shortcut name. Remove a matching editor shortcut before reinstalling."
		case err != nil:
			result <- err.Error()
		case install:
			result <- "Installed the shortcut in File Explorer."
		default:
			result <- "Removed the shortcut from File Explorer."
		}
		requestRedraw()
	}()
}

func (v *Preview) updateSendTo() {
	u := &v.sendTo
	select {
	case u.status = <-u.result:
		u.result = nil
	default:
	}
}

func (v *Preview) drawSendToDialog() {
	u := &v.sendTo
	const title = "Windows Send To"
	if u.requested {
		imgui.OpenPopupStr(title)
		u.requested = false
	}
	if !imgui.IsPopupOpenStr(title) {
		return
	}
	imgui.SetNextWindowSizeV(imgui.Vec2{X: min(imgui.MainViewport().WorkSize().X*.95, imgui.FontSize()*32)}, imgui.CondAppearing)
	if !imgui.BeginPopupModalV(title, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings) {
		return
	}
	defer imgui.EndPopup()
	imgui.TextWrapped("In File Explorer, right-click one video and choose Send to. Review the settings in the editor before exporting.")
	imgui.BeginDisabledV(u.result != nil)
	if u.profile == "" {
		imgui.TextUnformatted("Shortcut uses current preferences.")
	} else {
		imgui.TextWrapped("Shortcut uses profile " + u.profile)
		if imgui.Button("Use current preferences") {
			u.profile, u.status = "", ""
		}
	}
	if v.preferences != nil {
		if profile, ok := v.chooseExportProfile("Choose saved profile"); ok {
			u.profile, u.status = profile.Name, ""
		}
	}
	if imgui.Button("Install shortcut") {
		v.changeSendTo(true)
	}
	sameLineIfFits("Remove shortcut")
	if imgui.Button("Remove shortcut") {
		v.changeSendTo(false)
	}
	imgui.EndDisabled()
	if u.status != "" {
		imgui.TextWrapped(u.status)
	}
	if imgui.Button("Close") || imgui.IsKeyPressedBool(imgui.KeyEscape) {
		imgui.CloseCurrentPopup()
	}
}
