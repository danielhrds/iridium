package desktop

import (
	"os"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/openwith"
)

// openWithControls caches the "Open with" registration state shown in Preferences › Windows.
// The registry is read when the tab opens and after each change, not every frame.
type openWithControls struct {
	checked    bool
	registered bool
	current    bool
	status     string
	err        string
}

func (u *openWithControls) refresh() {
	u.checked = true
	exe, err := os.Executable()
	if err != nil {
		u.err = err.Error()
		return
	}
	u.registered, u.current, err = openwith.Status(exe)
	if err != nil {
		u.err = err.Error()
	}
}

func (u *openWithControls) change(register bool) {
	u.status, u.err = "", ""
	exe, err := os.Executable()
	if err == nil {
		if register {
			err = openwith.Register(exe)
		} else {
			err = openwith.Unregister(exe)
		}
	}
	u.refresh()
	switch {
	case err != nil:
		u.err = err.Error()
	case register:
		u.status = "Iridium is in \"Open with\" for video files. Opening a video this way starts viewer mode."
	default:
		u.status = "Iridium was removed from \"Open with\"."
	}
}

func (v *Preview) drawOpenWithSection() {
	s := uiScale()
	u := &v.openWith
	if !u.checked {
		u.refresh()
	}
	drawSectionLabel(`WINDOWS "OPEN WITH"`)
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	imgui.TextWrapped("Offer Iridium in File Explorer's \"Open with\" menu for video files. Videos opened this way start in viewer mode, with the trim strip and previous/next video.")
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	switch {
	case u.registered && u.current:
		imgui.TextUnformatted("Status: added")
	case u.registered:
		imgui.TextUnformatted("Status: added for another copy of Iridium. Add it again to use this one.")
	default:
		imgui.TextUnformatted("Status: not added")
	}
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	label := "Add to Open with###prefs_openwith_add"
	if u.registered {
		label = "Add again###prefs_openwith_add"
	}
	if accentButton(label, imgui.Vec2{X: 150 * s, Y: 28 * s}) {
		u.change(true)
	}
	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(!u.registered)
	if drawFilledButton("###prefs_openwith_remove", "Remove", imgui.Vec2{X: 90 * s}) {
		u.change(false)
	}
	imgui.EndDisabled()
	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(!u.registered)
	if drawFilledButton("###prefs_openwith_default", "Make default…", imgui.Vec2{X: 120 * s}) {
		if err := openwith.OpenDefaultAppsSettings(); err != nil {
			u.err = err.Error()
		}
	}
	imgui.EndDisabled()
	if imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
		imgui.SetTooltip("Windows only lets you choose the default app yourself. This opens Settings › Default apps on Iridium's page.")
	}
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
