package desktop

import (
	"errors"
	"os"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/startmenu"
)

// startMenuControls caches the Start menu shortcut state shown in Preferences › Windows.
// The shortcut is read when the tab opens and after each change, not every frame.
type startMenuControls struct {
	checked   bool
	installed bool
	current   bool
	status    string
	err       string
}

func (u *startMenuControls) refresh() {
	u.checked = true
	exe, err := os.Executable()
	if err != nil {
		u.err = err.Error()
		return
	}
	u.installed, u.current, err = startmenu.Status(exe)
	if err != nil {
		u.err = err.Error()
	}
}

func (u *startMenuControls) change(add bool) {
	u.status, u.err = "", ""
	var err error
	if add {
		var exe string
		if exe, err = os.Executable(); err == nil {
			err = startmenu.Add(exe)
		}
	} else {
		err = startmenu.Remove()
	}
	u.refresh()
	switch {
	case !add && errors.Is(err, os.ErrNotExist):
		u.status = "Iridium was not in the Start menu."
	case err != nil:
		u.err = err.Error()
	case add:
		u.status = "Iridium is in the Start menu. Windows Search finds it too; it can take a few seconds to show up."
	default:
		u.status = "Iridium was removed from the Start menu."
	}
}

func (v *Preview) drawStartMenuSection() {
	s := uiScale()
	u := &v.startMenu
	if !u.checked {
		u.refresh()
	}
	drawSectionLabel("START MENU AND SEARCH")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	imgui.TextWrapped("Add an Iridium shortcut to your Start menu, so you can open it from All apps or by typing its name in Windows Search.")
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	switch {
	case u.installed && u.current:
		imgui.TextUnformatted("Status: added")
	case u.installed:
		imgui.TextUnformatted("Status: added for another copy of Iridium. Add it again to use this one.")
	default:
		imgui.TextUnformatted("Status: not added")
	}
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	label := "Add to Start menu###prefs_startmenu_add"
	if u.installed {
		label = "Add again###prefs_startmenu_add"
	}
	imgui.BeginDisabledV(u.installed && u.current)
	if accentButton(label, imgui.Vec2{X: 150 * s, Y: 28 * s}) {
		u.change(true)
	}
	imgui.EndDisabled()
	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(!u.installed)
	if drawFilledButton("###prefs_startmenu_remove", "Remove", imgui.Vec2{X: 90 * s}) {
		u.change(false)
	}
	imgui.EndDisabled()
	if u.status != "" {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard(u.status, themeColAccent)
	}
	if u.err != "" {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard(u.err, themeColDanger)
	}
	imgui.Dummy(imgui.Vec2{Y: 16 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 12 * s})
}
