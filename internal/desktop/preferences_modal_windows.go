package desktop

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/preferences"
	"video-editor/internal/shortcuts"
)

const (
	prefsTabGeneral    = 0
	prefsTabExport     = 1
	prefsTabProfiles   = 2
	prefsTabShortcuts  = 3
	prefsTabAppearance = 4
	prefsTabWindows    = 5

	prefsModalID = "Preferences###preferences_modal"
)

func (v *Preview) openPreferencesTab(tab int) {
	v.layout.prefsTab = tab
	v.layout.prefsRequested = true
	v.openWith.checked = false
	v.startMenu.checked = false
	if tab == prefsTabShortcuts {
		v.initShortcutsDraft()
	}
}

func (v *Preview) initShortcutsDraft() {
	u := &v.shortcuts
	u.draft, u.errorText = u.bindings, ""
	u.open, u.capturing, u.reset = true, false, false
}

func (v *Preview) drawPreferencesModal() {
	l := &v.layout
	if v.shortcuts.requested {
		v.shortcuts.requested = false
		v.initShortcutsDraft()
		l.prefsTab = prefsTabShortcuts
		l.prefsRequested = true
	}
	if v.sendTo.requested {
		v.sendTo.requested = false
		l.prefsTab = prefsTabWindows
		l.prefsRequested = true
	}
	if l.prefsRequested {
		l.prefsRequested = false
		l.prefsOpen = true
		imgui.OpenPopupStr(prefsModalID)
	}
	if !l.prefsOpen && !imgui.IsPopupOpenStr(prefsModalID) {
		v.shortcuts.open = false
		v.shortcuts.capturing = false
		return
	}
	// Block global editor shortcuts immediately whenever Preferences is requested or open.
	v.shortcuts.blocked = true

	s := uiScale()
	vp := imgui.MainViewport()
	work := vp.WorkSize()
	origin := vp.WorkPos()
	winW := min(work.X*0.92, 820*s)
	winH := min(work.Y*0.90, 580*s)
	imgui.SetNextWindowSizeV(imgui.Vec2{X: winW, Y: winH}, imgui.CondAlways)
	imgui.SetNextWindowPosV(imgui.Vec2{X: origin.X + work.X*0.5, Y: origin.Y + work.Y*0.5}, imgui.CondAppearing, imgui.Vec2{X: 0.5, Y: 0.5})

	flags := imgui.WindowFlagsNoTitleBar | imgui.WindowFlagsNoResize | imgui.WindowFlagsNoSavedSettings |
		imgui.WindowFlagsNoScrollbar | imgui.WindowFlagsNoScrollWithMouse
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, 0)
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 1)
	imgui.PushStyleColorVec4(imgui.ColPopupBg, themeVec4(themeColBg, 1))
	imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColOutline, 1))
	open := imgui.BeginPopupModalV(prefsModalID, nil, flags)
	imgui.PopStyleColorV(2)
	imgui.PopStyleVarV(3)
	if !open {
		l.prefsOpen = false
		v.shortcuts.open = false
		v.shortcuts.capturing = false
		return
	}
	defer imgui.EndPopup()

	if !l.prefsOpen {
		v.shortcuts.open = false
		v.shortcuts.capturing = false
		imgui.CloseCurrentPopup()
		return
	}

	shouldClose := false
	drawModalHeaderBar("Preferences", "", "###prefs_close", func() {
		shouldClose = true
	})

	// Escape closes Preferences unless shortcut capture is active or a child modal (e.g. Save profile) is open.
	if !v.shortcuts.capturing && !imgui.CurrentIO().WantTextInput() &&
		!imgui.IsPopupOpenStr("Save export profile") && !imgui.IsPopupOpenStr("Name for imported profile") &&
		imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		shouldClose = true
	}

	avail := imgui.ContentRegionAvail()
	sideW := min(174*s, avail.X*0.28)
	bodyW := max(120*s, avail.X-sideW)
	h := max(1, avail.Y)
	startPos := imgui.CursorScreenPos()
	dl := imgui.WindowDrawList()

	// Left navigation sidebar (darker #0E0F0F surface).
	imgui.SetCursorScreenPos(startPos)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 0, Y: 10 * s})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColSurfaceDark, 1))
	if imgui.BeginChildStrV("##prefs_sidebar", imgui.Vec2{X: sideW, Y: h}, imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		tabs := [6]struct {
			id    int
			label string
		}{
			{prefsTabGeneral, "General"},
			{prefsTabExport, "Export"},
			{prefsTabProfiles, "Profiles"},
			{prefsTabShortcuts, "Shortcuts"},
			{prefsTabAppearance, "Appearance"},
			{prefsTabWindows, "Windows"},
		}
		itemH := 32 * s
		sdl := imgui.WindowDrawList()
		for _, t := range tabs {
			active := l.prefsTab == t.id
			pos := imgui.CursorScreenPos()
			pMax := imgui.Vec2{X: pos.X + sideW, Y: pos.Y + itemH}
			if imgui.InvisibleButton("###prefs_nav_"+t.label, imgui.Vec2{X: sideW, Y: itemH}) {
				if l.prefsTab != t.id {
					v.shortcuts.capturing = false
					l.prefsTab = t.id
					if t.id == prefsTabShortcuts && !v.shortcuts.open {
						v.initShortcutsDraft()
					}
				}
			}
			hov := imgui.IsItemHovered()
			if active {
				sdl.AddRectFilled(pos, pMax, themeU32(themeColCardBg, 1))
				sdl.AddRectFilled(pos, imgui.Vec2{X: pos.X + 2.5*s, Y: pMax.Y}, themeU32(themeColAccent, 1))
			} else if hov {
				sdl.AddRectFilled(pos, pMax, themeU32(themeColField, 0.7))
			}
			fg := themeU32(themeColTextMuted, 1)
			if active || hov {
				fg = themeU32(themeColText, 1)
			}
			if active {
				pushThemeFont(themeFontUIBold, 13)
			} else {
				pushThemeFont(themeFontUI, 13)
			}
			ts := imgui.CalcTextSize(t.label)
			sdl.AddTextVec2(imgui.Vec2{X: pos.X + 16*s, Y: pos.Y + (itemH-ts.Y)*0.5}, fg, t.label)
			popThemeFont()
		}
	}
	imgui.EndChild()
	imgui.PopStyleColor()
	imgui.PopStyleVar()

	// Right content pane.
	imgui.SetCursorScreenPos(imgui.Vec2{X: startPos.X + sideW, Y: startPos.Y})
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 20 * s, Y: 16 * s})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColBg, 1))
	if imgui.BeginChildStrV("##prefs_content", imgui.Vec2{X: bodyW, Y: h}, imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		switch l.prefsTab {
		case prefsTabGeneral:
			v.drawPreferencesGeneralTab()
		case prefsTabExport:
			v.drawPreferencesExportTab()
		case prefsTabProfiles:
			v.drawPreferencesProfilesTab()
		case prefsTabShortcuts:
			if v.drawPreferencesShortcutsTab() {
				shouldClose = true
			}
		case prefsTabAppearance:
			v.drawPreferencesAppearanceTab()
		case prefsTabWindows:
			v.drawPreferencesWindowsTab()
		}
	}
	imgui.EndChild()
	imgui.PopStyleColor()
	imgui.PopStyleVar()

	// Vertical divider between sidebar and content.
	dl.AddLine(imgui.Vec2{X: startPos.X + sideW, Y: startPos.Y}, imgui.Vec2{X: startPos.X + sideW, Y: startPos.Y + h}, themeU32(themeColLine, 1))

	// Profile name sub-modal when launched from Profiles tab.
	v.drawProfileNameDialog()

	if shouldClose {
		l.prefsOpen = false
		v.shortcuts.open = false
		v.shortcuts.capturing = false
		imgui.CloseCurrentPopup()
	}
}

func (v *Preview) drawPreferencesGeneralTab() {
	s := uiScale()
	drawSectionLabel("EXPORT DEFAULTS")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	imgui.TextWrapped("Export options are remembered automatically between sessions. Saved projects (.irid) store their own export settings.")
	if v.preferences != nil {
		notice, saveErr := v.preferences.Messages()
		if saveErr != "" {
			imgui.Dummy(imgui.Vec2{Y: 6 * s})
			drawNoticeCard("Preferences could not be saved: "+saveErr, themeColDanger)
		} else if notice != "" {
			imgui.Dummy(imgui.Vec2{Y: 6 * s})
			drawNoticeCard(notice, themeColWarn)
		}
	}
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	imgui.BeginDisabledV(v.exportBusy() || v.picker != nil || v.wantDialog || v.project.task != nil)
	if drawOutlinedButton("###prefs_reset_export", "Restore default export settings", 230*s) {
		v.restoreDefaultPreferences()
	}
	imgui.EndDisabled()

	imgui.Dummy(imgui.Vec2{Y: 16 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 12 * s})

	drawSectionLabel("PLAYBACK")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	returns := v.playback.StopReturnsToStart
	if imgui.Checkbox("Stopping returns to where playback started###prefs_stop_returns", &returns) {
		settings := v.playback
		settings.StopReturnsToStart = returns
		v.setPlayback(settings)
	}
	drawMutedWrapped(v.shortcuts.bindings.PlayPause.String() + " plays and stops. " + v.shortcuts.bindings.PauseHere.String() + " pauses where playback is.")

	imgui.Dummy(imgui.Vec2{Y: 16 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 12 * s})

	drawSectionLabel("PREVIEW PROXIES")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	drawMutedWrapped("Proxies speed up scrubbing and backward stepping on long-GOP media. Export always reads the original file.")
	imgui.Dummy(imgui.Vec2{Y: 8 * s})

	p := &v.proxy
	proxyDisabled := p.restore != nil || v.deviceRecovery != nil || (p.using && !v.controlsAvailable())
	imgui.BeginDisabledV(proxyDisabled)

	imgui.TextUnformatted("Default proxy profile")
	profIdx := 0
	if p.settings.Profile == preferences.ProxyResponsive {
		profIdx = 1
	}
	if pick := drawPillRow("###prefs_proxy_profile", []string{"Balanced (GOP 15)", "Responsive (GOP 8)"}, profIdx); pick >= 0 && pick != profIdx {
		settings := p.settings
		if pick == 0 {
			settings.Profile = preferences.ProxyBalanced
		} else {
			settings.Profile = preferences.ProxyResponsive
		}
		v.changeProxySettings(settings)
	}

	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	if p.cacheDraft == 0 {
		p.cacheDraft = p.settings.CacheGiB
	}
	imgui.TextUnformatted("Proxy cache limit (GiB)")
	imgui.SetNextItemWidth(130 * s)
	imgui.InputIntV("###prefs_proxy_cache", &p.cacheDraft, 1, 4, 0)
	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(p.cacheDraft <= 0 || p.cacheDraft == p.settings.CacheGiB || p.task != nil)
	if imgui.Button("Apply limit###prefs_proxy_apply") {
		settings := p.settings
		settings.CacheGiB = p.cacheDraft
		v.changeProxySettings(settings)
	}
	imgui.EndDisabled()
	imgui.EndDisabled()

	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	imgui.BeginDisabledV(p.task != nil || p.restore != nil)
	if drawOutlinedButton("###prefs_proxy_clear", "Clear proxy cache", 180*s) {
		v.clearProxyCache()
	}
	imgui.EndDisabled()
	if p.status != "" {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		imgui.TextDisabled(p.status)
	}
}

func (v *Preview) drawPreferencesExportTab() {
	s := uiScale()
	settings := v.destination.settings

	drawSectionLabel("DEFAULT EXPORT FOLDER")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})

	folderText := "Windows save dialog folder (last used)"
	if settings.Directory != "" {
		folderText = settings.Directory
	}
	// Mono path readout box.
	boxW := max(100*s, imgui.ContentRegionAvail().X)
	boxH := 30 * s
	pMin := imgui.CursorScreenPos()
	pMax := imgui.Vec2{X: pMin.X + boxW, Y: pMin.Y + boxH}
	dl := imgui.WindowDrawList()
	dl.AddRectFilledV(pMin, pMax, themeU32(themeColField, 1), 3*s, 0)
	dl.AddRectV(pMin, pMax, themeU32(themeColLine, 1), 3*s, 1, 0)
	pushThemeFont(themeFontMono, 11)
	col := themeU32(themeColText, 1)
	if settings.Directory == "" {
		col = themeU32(themeColTextDim, 1)
	}
	dl.PushClipRectV(imgui.Vec2{X: pMin.X + 8*s, Y: pMin.Y}, imgui.Vec2{X: pMax.X - 8*s, Y: pMax.Y}, true)
	dl.AddTextVec2(imgui.Vec2{X: pMin.X + 10*s, Y: pMin.Y + (boxH-imgui.TextLineHeight())*0.5}, col, folderText)
	dl.PopClipRect()
	popThemeFont()
	imgui.Dummy(imgui.Vec2{X: boxW, Y: boxH})

	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	imgui.BeginDisabledV(v.picker != nil || v.wantDialog || v.destination.conflict != nil)
	if imgui.Button("Choose default folder…###prefs_dest_choose") {
		v.requestDefaultDestinationFolder()
	}
	imgui.EndDisabled()
	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(settings.Directory == "")
	if imgui.Button("Use Windows dialog folder###prefs_dest_clear") {
		settings.Directory = ""
		v.saveDestinationSettings(settings)
	}
	imgui.EndDisabled()
	if v.destination.error != "" {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard(v.destination.error, themeColDanger)
	}

	imgui.Dummy(imgui.Vec2{Y: 16 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 12 * s})

	drawSectionLabel("WHEN FILENAME ALREADY EXISTS")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})

	policies := [...]struct {
		policy exportfile.CollisionPolicy
		title  string
		sub    string
	}{
		{exportfile.Rename, "Rename", "Automatically append a number to keep both files"},
		{exportfile.Ask, "Ask", "Prompt to rename, overwrite, or skip each conflict"},
		{exportfile.Overwrite, "Overwrite", "Replace the existing file only after verifying the new export"},
		{exportfile.Skip, "Skip", "Skip exporting when the target file already exists"},
	}
	for _, p := range policies {
		if drawRadioCard("###prefs_col_"+string(p.policy), p.title, p.sub, settings.Collision == p.policy, false, "") {
			settings.Collision = p.policy
			v.saveDestinationSettings(settings)
		}
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
	}
}

func (v *Preview) drawPreferencesProfilesTab() {
	s := uiScale()
	if v.preferences == nil {
		imgui.TextDisabled("Preferences storage is not enabled in this session.")
		return
	}
	u := &v.profiles
	disabled := v.exportBusy() || v.project.task != nil || v.destination.conflict != nil

	drawSectionLabel("EXPORT PROFILES")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	drawMutedWrapped("Save reusable combinations of export mode, codec, audio, and conflict policy.")
	imgui.Dummy(imgui.Vec2{Y: 8 * s})

	imgui.BeginDisabledV(disabled)
	if accentButton("Save current as profile…###prefs_prof_save", imgui.Vec2{X: 0, Y: 28 * s}) {
		u.name, u.validation = "", ""
		imgui.OpenPopupStr("Save export profile")
	}
	imgui.SameLineV(0, 8*s)
	if imgui.ButtonV("Import profile…###prefs_prof_import", imgui.Vec2{X: 0, Y: 28 * s}) {
		v.requestProfileTransfer(nil)
	}
	imgui.EndDisabled()

	if u.status != "" {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard(u.status, themeColAccent)
	}

	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	profiles := v.preferences.Snapshot().Config.Profiles
	if len(profiles) == 0 {
		imgui.TextDisabled("No saved profiles yet.")
		return
	}

	imgui.PushStyleVarVec2(imgui.StyleVarCellPadding, imgui.Vec2{X: 8 * s, Y: 6 * s})
	if imgui.BeginTableV("##prefs_profiles_table", 3, imgui.TableFlagsBordersInnerH|imgui.TableFlagsRowBg|imgui.TableFlagsSizingStretchProp, imgui.Vec2{}, 0) {
		imgui.TableSetupColumnV("Profile", imgui.TableColumnFlagsWidthStretch, 1.9, 0)
		imgui.TableSetupColumnV("Settings", imgui.TableColumnFlagsWidthStretch, 1.5, 0)
		imgui.TableSetupColumnV("Actions", imgui.TableColumnFlagsWidthFixed, 200*s, 0)
		imgui.TableHeadersRow()

		for i, prof := range profiles {
			imgui.TableNextRow()
			imgui.PushIDInt(int32(i))

			imgui.TableNextColumn()
			imgui.TextUnformatted(prof.Name)

			imgui.TableNextColumn()
			summary := profileShortSummary(prof)
			pushThemeFont(themeFontSmall, 11)
			imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
			imgui.TextUnformatted(summary)
			imgui.PopStyleColor()
			popThemeFont()

			imgui.TableNextColumn()
			imgui.BeginDisabledV(disabled)
			if imgui.SmallButton("Apply###apply") {
				v.applyExportProfile(prof)
				u.status = "Applied profile " + prof.Name
			}
			imgui.SameLineV(0, 4*s)
			if imgui.SmallButton("Export…###exp") {
				cp := prof
				v.requestProfileTransfer(&cp)
			}
			imgui.SameLineV(0, 4*s)
			if imgui.SmallButton("Delete###del") {
				v.deleteExportProfile(i)
			}
			imgui.EndDisabled()

			imgui.PopID()
		}
		imgui.EndTable()
	}
	imgui.PopStyleVar()
}

func profileShortSummary(p preferences.ExportProfile) string {
	fmtName := strings.ToUpper(string(p.Export.Container))
	if fmtName == "" {
		fmtName = "MP4"
	}
	switch p.Export.Mode {
	case domain.StreamCopy:
		return "Lossless · " + fmtName
	case domain.Hybrid:
		return "Hybrid · " + fmtName
	default:
		enc := p.Export.Profile.VideoName()
		if enc == "" {
			enc = "H.264"
		}
		return "Precise · " + fmtName + " · " + enc
	}
}

func (v *Preview) drawPreferencesShortcutsTab() (saved bool) {
	s := uiScale()
	u := &v.shortcuts
	if !u.open {
		v.initShortcutsDraft()
	}

	drawSectionLabel("KEYBOARD SHORTCUTS")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	drawMutedWrapped("Click any slot and press a key combination. Press Escape to cancel capture. Enter and Tab stay reserved.")
	imgui.Dummy(imgui.Vec2{Y: 8 * s})

	// Detect duplicate chords so conflicting slots receive a Warn border.
	chordCounts := make(map[shortcuts.Chord]int, int(shortcuts.ActionCount)*2)
	for action := shortcuts.Action(0); action < shortcuts.ActionCount; action++ {
		for slot := range 2 {
			ch := *u.draft.For(action).Slot(slot)
			if ch != (shortcuts.Chord{}) {
				chordCounts[ch]++
			}
		}
	}

	footerH := 78 * s
	if u.errorText != "" || u.capturing {
		footerH = 110 * s
	}
	tableH := max(140*s, imgui.ContentRegionAvail().Y-footerH)

	imgui.BeginDisabledV(u.capturing)
	imgui.PushStyleVarVec2(imgui.StyleVarCellPadding, imgui.Vec2{X: 6 * s, Y: 5 * s})
	if imgui.BeginTableV("##prefs_shortcuts_table", 3, imgui.TableFlagsBordersInnerH|imgui.TableFlagsRowBg|imgui.TableFlagsScrollY|imgui.TableFlagsSizingStretchProp, imgui.Vec2{X: 0, Y: tableH}, 0) {
		imgui.TableSetupScrollFreeze(0, 1)
		imgui.TableSetupColumnV("Action", imgui.TableColumnFlagsWidthStretch, 1.5, 0)
		imgui.TableSetupColumnV("Shortcut 1", imgui.TableColumnFlagsWidthStretch, 1.0, 0)
		imgui.TableSetupColumnV("Shortcut 2", imgui.TableColumnFlagsWidthStretch, 1.0, 0)
		imgui.TableHeadersRow()

		dl := imgui.WindowDrawList()
		for action := shortcuts.Action(0); action < shortcuts.ActionCount; action++ {
			imgui.TableNextRow()
			imgui.TableNextColumn()
			imgui.AlignTextToFramePadding()
			imgui.TextUnformatted(action.String())

			for slot := range 2 {
				imgui.TableNextColumn()
				imgui.PushIDInt(int32(action)*2 + int32(slot))
				chord := u.draft.For(action).Slot(slot)
				isCapturing := u.capturing && u.action == action && u.slot == slot
				isConflict := *chord != (shortcuts.Chord{}) && chordCounts[*chord] > 1

				clearW := 24 * s
				btnW := max(44*s, imgui.ContentRegionAvail().X-clearW-4*s)
				label := chord.String()
				if *chord == (shortcuts.Chord{}) {
					label = "—"
				}
				if isCapturing {
					label = "Press key…"
				}

				if isCapturing {
					imgui.PushStyleColorVec4(imgui.ColButton, themeVec4(themeColCardSelected, 1))
					imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColAccent, 1))
				} else if isConflict {
					imgui.PushStyleColorVec4(imgui.ColButton, themeVec4(themeColField, 1))
					imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColWarn, 1))
				}
				if isCapturing {
					pushThemeFont(themeFontSmall, 11)
				} else if *chord == (shortcuts.Chord{}) {
					pushThemeFont(themeFontSmall, 11)
				} else {
					pushThemeFont(themeFontMono, 11)
				}
				pressed := imgui.ButtonV(label+"###slot", imgui.Vec2{X: btnW, Y: 0})
				popThemeFont()
				bMin, bMax := imgui.ItemRectMin(), imgui.ItemRectMax()
				if isCapturing || isConflict {
					imgui.PopStyleColorV(2)
					borderCol := themeU32(themeColWarn, 1)
					if isCapturing {
						borderCol = themeU32(themeColAccent, 1)
					}
					dl.AddRectV(bMin, bMax, borderCol, 3*s, 1.5, 0)
				}
				if pressed {
					u.action, u.slot, u.capturing, u.waitRelease = action, slot, true, true
				}

				imgui.SameLineV(0, 4*s)
				if imgui.ButtonV("×###clr", imgui.Vec2{X: clearW, Y: 0}) {
					*chord = shortcuts.Chord{}
					u.validateDraft()
				}
				if imgui.IsItemHovered() {
					imgui.SetTooltip("Unassign shortcut")
				}
				imgui.PopID()
			}
		}
		imgui.EndTable()
	}
	imgui.PopStyleVar()
	imgui.EndDisabled()

	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	if u.capturing {
		drawNoticeCard("Press a key combination for "+u.action.String()+" (Escape to cancel).", themeColAccent)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	} else if u.errorText != "" {
		drawNoticeCard(u.errorText, themeColWarn)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}

	imgui.BeginDisabledV(u.capturing)
	if imgui.Button("Restore defaults###prefs_sc_reset") {
		u.draft, u.reset = shortcuts.Defaults(), true
		u.validateDraft()
	}
	imgui.EndDisabled()

	saveW := 96 * s
	revertW := 76 * s
	rightStart := max(imgui.ItemRectMax().X+10*s, imgui.WindowPos().X+imgui.WindowWidth()-20*s-saveW-revertW-8*s)
	imgui.SameLine()
	imgui.SetCursorScreenPos(imgui.Vec2{X: rightStart, Y: imgui.ItemRectMin().Y})
	if imgui.ButtonV("Revert###prefs_sc_revert", imgui.Vec2{X: revertW, Y: 0}) {
		u.draft, u.errorText, u.capturing, u.reset = u.bindings, "", false, false
	}
	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(u.capturing || u.errorText != "")
	if accentButton("Save###prefs_sc_save", imgui.Vec2{X: saveW, Y: imgui.FrameHeight()}) {
		if err := v.setShortcuts(u.draft, u.reset); err == nil {
			saved = true
		} else {
			u.errorText = err.Error()
		}
	}
	imgui.EndDisabled()

	u.captureKey()
	return saved
}

func (v *Preview) drawPreferencesAppearanceTab() {
	s := uiScale()

	drawSectionLabel("TEXT SIZE")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	sizes := preferences.TextSizes()
	labels := make([]string, len(sizes))
	activeIdx := 0
	for i, pct := range sizes {
		labels[i] = strconv.Itoa(pct) + "%"
		if v.appearance.TextSize == pct {
			activeIdx = i
		}
	}
	if pick := drawPillRow("###prefs_text_size", labels, activeIdx); pick >= 0 && pick != activeIdx {
		v.setTextSize(sizes[pick])
	}
	imgui.Dummy(imgui.Vec2{Y: 2 * s})
	drawMutedWrapped("Scales UI typography dynamically using DirectWrite without restarting.")

	imgui.Dummy(imgui.Vec2{Y: 16 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 12 * s})

	drawSectionLabel("PANELS")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})

	drawToggleRow := func(id, label string, val *bool) bool {
		imgui.AlignTextToFramePadding()
		imgui.TextUnformatted(label)
		rowY := imgui.ItemRectMin().Y + (imgui.ItemRectSize().Y-16*s)*0.5
		toggleX := imgui.WindowPos().X + imgui.WindowWidth() - 20*s - 28*s
		imgui.SetCursorScreenPos(imgui.Vec2{X: toggleX, Y: rowY})
		changed := drawSwitchToggle(id, val)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		return changed
	}

	drawToggleRow("###prefs_panel_viewer", "Viewer", &v.appearance.ShowPreview)
	drawToggleRow("###prefs_panel_timeline", "Timeline", &v.appearance.ShowTimeline)
	if drawToggleRow("###prefs_panel_inspector", "Inspector", &v.layout.showInspector) {
		if v.layout.showInspector {
			v.appearance.Properties = preferences.PropertiesShown
		} else {
			v.appearance.Properties = preferences.PropertiesHidden
		}
	}
	if drawToggleRow("###prefs_panel_queue", "Export queue", &v.queue.visible) {
		v.appearance.ShowQueue = v.queue.visible
	}

	imgui.Dummy(imgui.Vec2{Y: 14 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 12 * s})

	drawSectionLabel("LAYOUT")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	if drawOutlinedButton("###prefs_restore_layout", "Restore default layout", 200*s) {
		v.restoreDefaultAppearance()
	}
}

func (v *Preview) drawPreferencesWindowsTab() {
	s := uiScale()
	u := &v.sendTo

	v.drawStartMenuSection()
	v.drawOpenWithSection()
	drawSectionLabel(`WINDOWS FILE EXPLORER "SEND TO"`)
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	imgui.TextWrapped("Add an Iridium shortcut to Windows Send To so you can right-click any video in File Explorer and open it directly in the editor.")
	imgui.Dummy(imgui.Vec2{Y: 10 * s})

	imgui.BeginDisabledV(u.result != nil)
	if u.profile == "" {
		imgui.TextUnformatted("Startup profile: Current preferences")
	} else {
		imgui.TextUnformatted("Startup profile: " + u.profile)
		imgui.SameLineV(0, 10*s)
		if imgui.SmallButton("Use current preferences###sendto_clear_prof") {
			u.profile, u.status = "", ""
		}
	}
	if v.preferences != nil {
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		if profile, ok := v.chooseExportProfileWidth("Choose saved profile", 240*s); ok {
			u.profile, u.status = profile.Name, ""
		}
	}

	imgui.Dummy(imgui.Vec2{Y: 12 * s})
	if accentButton("Install shortcut###prefs_sendto_install", imgui.Vec2{X: 150 * s, Y: 28 * s}) {
		v.changeSendTo(true)
	}
	imgui.SameLineV(0, 8*s)
	if drawOutlinedButton("###prefs_sendto_remove", "Remove shortcut", 150*s) {
		v.changeSendTo(false)
	}
	imgui.EndDisabled()

	if u.status != "" {
		imgui.Dummy(imgui.Vec2{Y: 10 * s})
		accent := themeColTextMuted
		if strings.HasPrefix(u.status, "Installed") || strings.HasPrefix(u.status, "Removed") {
			accent = themeColAccent
		} else if strings.Contains(u.status, "already") {
			accent = themeColWarn
		}
		drawNoticeCard(u.status, accent)
	}
}

// Keep fmt imported even if future refactors simplify strings.
var _ = fmt.Sprintf
