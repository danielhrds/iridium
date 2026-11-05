package desktop

import (
	"strconv"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/shortcuts"
)

type shortcutControls struct {
	bindings, draft             shortcuts.Bindings
	requested, open, capturing  bool
	waitRelease, blocked, reset bool
	action                      shortcuts.Action
	slot                        int
	releaseFrame                int32
	errorText                   string
}

var shortcutKeys = func() map[string]imgui.Key {
	keys := map[string]imgui.Key{
		"Space": imgui.KeySpace, "Backspace": imgui.KeyBackspace, "Delete": imgui.KeyDelete,
		"Insert": imgui.KeyInsert, "Home": imgui.KeyHome, "End": imgui.KeyEnd,
		"PageUp": imgui.KeyPageUp, "PageDown": imgui.KeyPageDown,
		"Left": imgui.KeyLeftArrow, "Right": imgui.KeyRightArrow, "Up": imgui.KeyUpArrow, "Down": imgui.KeyDownArrow,
		",": imgui.KeyComma, ".": imgui.KeyPeriod, "/": imgui.KeySlash, ";": imgui.KeySemicolon,
		"'": imgui.KeyApostrophe, "[": imgui.KeyLeftBracket, "]": imgui.KeyRightBracket,
		"\\": imgui.KeyBackslash, "-": imgui.KeyMinus, "=": imgui.KeyEqual, "`": imgui.KeyGraveAccent,
	}
	for i := range 26 {
		keys[string(rune('A'+i))] = imgui.KeyA + imgui.Key(i)
	}
	for i := range 10 {
		keys[strconv.Itoa(i)] = imgui.Key0 + imgui.Key(i)
	}
	for i := range 12 {
		keys["F"+strconv.Itoa(i+1)] = imgui.KeyF1 + imgui.Key(i)
	}
	return keys
}()

var shortcutCaptureKeys = shortcuts.Keys()

func shortcutModifiersMatch(chord shortcuts.Chord) bool {
	io := imgui.CurrentIO()
	return !io.KeySuper() && chord.Ctrl == io.KeyCtrl() && chord.Shift == io.KeyShift() && chord.Alt == io.KeyAlt()
}

func (v *Preview) shortcutPressed(action shortcuts.Action, repeat bool) bool {
	binding := v.shortcuts.bindings.For(action)
	for _, chord := range [...]shortcuts.Chord{binding.Primary, binding.Alternate} {
		if chord.Key != "" && imgui.IsKeyPressedBoolV(shortcutKeys[chord.Key], repeat) && shortcutModifiersMatch(chord) {
			return true
		}
	}
	return false
}

func (v *Preview) shortcutHeld(action shortcuts.Action) bool {
	binding := v.shortcuts.bindings.For(action)
	for _, chord := range [...]shortcuts.Chord{binding.Primary, binding.Alternate} {
		if chord.Key != "" && imgui.IsKeyDown(shortcutKeys[chord.Key]) && shortcutModifiersMatch(chord) {
			return true
		}
	}
	return false
}

func shortcutKeysDown() bool {
	io := imgui.CurrentIO()
	if io.KeyCtrl() || io.KeyShift() || io.KeyAlt() || io.KeySuper() {
		return true
	}
	for key := imgui.KeyTab; key <= imgui.KeyKeypadEqual; key++ {
		if imgui.IsKeyDown(key) {
			return true
		}
	}
	return false
}

func (v *Preview) shortcutInputBlocked() bool {
	u := &v.shortcuts
	if u.open || u.requested {
		return true
	}
	if u.blocked {
		if shortcutKeysDown() {
			return true
		}
		u.blocked, u.releaseFrame = false, imgui.FrameCount()
	}
	return u.releaseFrame == imgui.FrameCount()
}

func (v *Preview) setShortcuts(bindings shortcuts.Bindings, reset bool) error {
	if err := bindings.Validate(); err != nil {
		return err
	}
	v.shortcuts.bindings = bindings
	if v.preferences != nil {
		if reset && bindings == shortcuts.Defaults() {
			v.preferences.ResetShortcuts()
		} else {
			config := v.preferences.Snapshot().Config
			config.Shortcuts = bindings
			v.preferences.Submit(config)
		}
	}
	return nil
}

func (u *shortcutControls) validateDraft() {
	u.errorText = ""
	if err := u.draft.Validate(); err != nil {
		u.errorText = err.Error()
	}
}

func (u *shortcutControls) captureKey() {
	if !u.capturing || !windowFocused() {
		return
	}
	// Keep Escape in capture instead of also cancelling ImGui navigation.
	imgui.InternalSetKeyOwner(imgui.KeyEscape, imgui.IDStr("##shortcut capture"))
	if u.waitRelease {
		u.waitRelease = shortcutKeysDown() || imgui.IsMouseDown(imgui.MouseButtonLeft)
		return
	}
	if imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		u.capturing = false
		return
	}
	io := imgui.CurrentIO()
	if io.KeySuper() {
		return
	}
	for _, name := range shortcutCaptureKeys {
		if imgui.IsKeyPressedBoolV(shortcutKeys[name], false) {
			*u.draft.For(u.action).Slot(u.slot) = shortcuts.Chord{Key: name, Ctrl: io.KeyCtrl(), Shift: io.KeyShift(), Alt: io.KeyAlt()}
			u.capturing = false
			u.validateDraft()
			return
		}
	}
}

func (v *Preview) drawShortcutDialog() {
	u := &v.shortcuts
	const title = "Keyboard shortcuts"
	if u.requested {
		u.draft, u.errorText = u.bindings, ""
		u.requested, u.open, u.capturing, u.reset = false, true, false, false
		imgui.OpenPopupStr(title)
	}
	if !u.open {
		return
	}
	u.blocked = true
	imgui.SetNextWindowSize(imgui.Vec2{X: min(imgui.MainViewport().WorkSize().X*.95, imgui.FontSize()*43)})
	if !imgui.BeginPopupModalV(title, &u.open, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings) {
		return
	}
	defer imgui.EndPopup()
	imgui.TextWrapped("Click a binding, then press a key with optional Ctrl, Shift or Alt. Escape cancels capture. Enter and Tab remain reserved for navigation.")
	imgui.BeginDisabledV(u.capturing)
	if imgui.BeginTableV("##bindings", 3, imgui.TableFlagsSizingStretchProp, imgui.Vec2{}, 0) {
		imgui.TableSetupColumn("Action")
		imgui.TableSetupColumn("Primary")
		imgui.TableSetupColumn("Alternate")
		imgui.TableHeadersRow()
		for action := shortcuts.Action(0); action < shortcuts.ActionCount; action++ {
			imgui.TableNextRow()
			imgui.TableNextColumn()
			imgui.TextUnformatted(action.String())
			for slot := range 2 {
				imgui.TableNextColumn()
				imgui.PushIDInt(int32(action)*2 + int32(slot))
				chord := u.draft.For(action).Slot(slot)
				width := max(1, imgui.ContentRegionAvail().X-imgui.FrameHeight()-imgui.CurrentStyle().ItemSpacing().X)
				if imgui.ButtonV(chord.String()+"###binding", imgui.Vec2{X: width}) {
					u.action, u.slot, u.capturing, u.waitRelease = action, slot, true, true
				}
				if action == shortcuts.Split && slot == 0 {
					imgui.SetItemDefaultFocus()
				}
				imgui.SameLine()
				if imgui.ButtonV("x###clear", imgui.Vec2{X: imgui.FrameHeight()}) {
					*chord = shortcuts.Chord{}
					u.validateDraft()
				}
				if imgui.IsItemHovered() {
					imgui.SetTooltip("Unassign this binding")
				}
				imgui.PopID()
			}
		}
		imgui.EndTable()
	}
	if imgui.Button("Restore default shortcuts") {
		u.draft, u.reset = shortcuts.Defaults(), true
		u.validateDraft()
	}
	imgui.EndDisabled()
	if u.capturing {
		imgui.TextUnformatted("Press a shortcut for " + u.action.String())
		if imgui.Button("Cancel capture") {
			u.capturing = false
		}
	}
	if u.errorText != "" {
		imgui.TextWrapped(u.errorText)
	}
	imgui.BeginDisabledV(u.capturing || u.errorText != "")
	if imgui.Button("Apply") {
		if err := v.setShortcuts(u.draft, u.reset); err == nil {
			u.open = false
			imgui.CloseCurrentPopup()
		} else {
			u.errorText = err.Error()
		}
	}
	imgui.EndDisabled()
	imgui.SameLine()
	if imgui.Button("Cancel") {
		u.open, u.capturing = false, false
		imgui.CloseCurrentPopup()
	}
	u.captureKey()
}
