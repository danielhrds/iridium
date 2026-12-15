package desktop

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/preferences"
	"video-editor/internal/update"
)

type editorLayout struct {
	initialized, rebuild, compact bool
	showInspector, focusInspector bool
	showExport, focusExport       bool
	exportScopeSingle             bool
	exportAutoSave                bool
	exportGPUOpen                 bool
	prefsOpen, prefsRequested     bool
	prefsTab                      int
	inspectorTab                  int // 0=Inspector, 1=Media, 2=Clips
	requestedTab                  int
	viewerOriginal                bool
	aboutOpen                     bool

	// Export button screen center for native tests.
	exportButtonPos imgui.Vec2

	// Reusable per-frame slice for Win32 WM_NCHITTEST interactive regions (0 allocs/frame).
	titlebarRects []float32

	// Cached strings to avoid per-frame fmt allocations.
	viewerMetaGen   uint64
	viewerMetaW     int
	viewerMetaH     int
	viewerMetaReady bool
	viewerMetaText  string

	titleProjPath string
	titleSrcPath  string
	titleText     string

	tcEditedDur   time.Duration
	tcEditedValid bool
	tcEditedMain  string
	tcEditedFrac  string
	tcOrigDur     time.Duration
	tcOrigValid   bool
	tcOrigText    string

	queueChipDone  int
	queueChipTotal int
	queueChipText  string
}

func (v *Preview) DrawEditor() {
	l := &v.layout
	previousAppearance := v.appearance
	viewport := imgui.MainViewport()
	compact := viewport.WorkSize().X < imgui.FrameHeight()*32
	if !l.initialized || compact != l.compact {
		if !l.initialized {
			l.requestedTab = -1
			if v.importError != "" {
				l.requestedTab, l.focusInspector = 1, true
			} else if v.options.StartupProfile != "" {
				l.showExport, l.focusExport = true, true
			}
		}
		l.initialized, l.rebuild, l.compact = true, true, compact
		l.showInspector = l.focusInspector || v.preferredInspectorVisible()
	}
	v.syncUpdates()
	v.syncTimeline()
	v.drawPreferencesModal()
	v.drawDestinationVerification()
	v.drawDestinationConflict()
	v.drawLocateMediaDialog()
	v.drawImportAudioDialog()
	v.drawAboutDialog()
	v.drawUpdateDialog()
	if !v.shortcutInputBlocked() && imgui.CurrentIO().KeyCtrl() && !imgui.CurrentIO().KeyShift() && !imgui.CurrentIO().KeyAlt() && imgui.IsKeyPressedBoolV(imgui.KeyComma, false) {
		v.openPreferencesTab(l.prefsTab)
	}
	if v.viewer.active {
		// Viewer mode replaces the docked panels; end the gestures they own.
		v.crop.drag = cropGesture{}
		v.importedAudio.gesture = importedAudioGesture{}
		if v.timeline.dragging {
			v.finishTimelineScrub(v.seekTarget, -1)
		}
		v.timeline.cancelEditGesture()
		v.drawViewerMode(viewport)
		if v.appearance != previousAppearance {
			v.rememberAppearance()
		}
		return
	}
	v.drawTopBar(viewport, compact)

	dock := imgui.DockSpaceOverViewport()
	if l.rebuild {
		imgui.InternalDockBuilderRemoveNode(dock)
		imgui.InternalDockBuilderAddNodeV(dock, imgui.DockNodeFlags(imgui.DockNodeFlagsDockSpace))
		imgui.InternalDockBuilderSetNodePos(dock, viewport.WorkPos())
		imgui.InternalDockBuilderSetNodeSize(dock, viewport.WorkSize())

		s := uiScale()
		workW := max(1, viewport.WorkSize().X)
		workH := max(1, viewport.WorkSize().Y)
		// Full-width Timeline at bottom (356 px); Viewer and Inspector (280 px) share the upper region.
		timelineRatio := min(0.45, max(0.28, (356*s)/workH))
		var timelineNode, topArea imgui.ID
		imgui.InternalDockBuilderSplitNode(dock, imgui.DirDown, timelineRatio, &timelineNode, &topArea)
		imgui.InternalDockBuilderDockWindow(winTimelineID, timelineNode)
		hostDockNodeHideTabBar(uint32(timelineNode))

		viewerNode := topArea
		if !compact {
			inspectorRatio := min(0.36, max(0.16, (280*s)/workW))
			var inspectorNode imgui.ID
			imgui.InternalDockBuilderSplitNode(topArea, imgui.DirRight, inspectorRatio, &inspectorNode, &viewerNode)
			imgui.InternalDockBuilderDockWindow(winInspectorID, inspectorNode)
			hostDockNodeHideTabBar(uint32(inspectorNode))
		}
		imgui.InternalDockBuilderDockWindow(winViewerID, viewerNode)
		hostDockNodeHideTabBar(uint32(viewerNode))
		imgui.InternalDockBuilderFinish(dock)
		l.rebuild = false
	}

	previewDrawn := false
	if v.appearance.ShowPreview {
		imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
		open := imgui.BeginV(winViewerID, &v.appearance.ShowPreview, imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoScrollWithMouse|imgui.WindowFlagsNoTitleBar)
		imgui.PopStyleVar()
		if open {
			previewDrawn = v.drawViewerPanel()
		}
		imgui.End()
	}
	if !previewDrawn {
		v.crop.drag = cropGesture{}
	}

	timelineDrawn := false
	if v.appearance.ShowTimeline {
		imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
		open := imgui.BeginV(winTimelineID, &v.appearance.ShowTimeline, imgui.WindowFlagsNoScrollWithMouse|imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoTitleBar)
		imgui.PopStyleVar()
		if open {
			v.DrawTimeline()
			timelineDrawn = true
		}
		imgui.End()
	}
	if !timelineDrawn {
		v.importedAudio.gesture = importedAudioGesture{}
		if v.timeline.dragging {
			v.finishTimelineScrub(v.seekTarget, -1)
		}
		v.thumbnails.hide()
		v.waveforms.hide()
		v.timeline.focused = false
		v.timeline.cancelEditGesture()
	}

	if l.showInspector {
		windowFlags := imgui.WindowFlagsNoScrollbar | imgui.WindowFlagsNoScrollWithMouse
		if compact {
			windowFlags |= imgui.WindowFlagsNoDocking
			imgui.SetNextWindowSizeV(imgui.Vec2{X: min(viewport.WorkSize().X, 320*uiScale()), Y: viewport.WorkSize().Y * .85}, imgui.CondAppearing)
			imgui.SetNextWindowPosV(imgui.Vec2{X: viewport.WorkPos().X + viewport.WorkSize().X/2, Y: viewport.WorkPos().Y + viewport.WorkSize().Y/2}, imgui.CondAppearing, imgui.Vec2{X: .5, Y: .5})
		} else {
			windowFlags |= imgui.WindowFlagsNoTitleBar
		}
		if l.focusInspector {
			imgui.SetNextWindowFocus()
			l.focusInspector = false
		}
		imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
		open := imgui.BeginV(winInspectorID, &l.showInspector, windowFlags)
		imgui.PopStyleVar()
		if open {
			v.drawInspectorPanel()
		}
		imgui.End()
		if !l.showInspector {
			v.appearance.Properties = preferences.PropertiesHidden
		}
	}

	if l.showExport {
		v.drawExportWindow(viewport)
	}
	if v.queue.visible {
		v.drawQueue()
		if !v.queue.visible {
			v.appearance.ShowQueue = false
		}
	}
	if v.appearance != previousAppearance {
		v.rememberAppearance()
	}
	v.HandleTransportShortcuts()
	v.handleTimelineShortcuts()
}

func (v *Preview) drawTopBar(viewport *imgui.Viewport, compact bool) {
	l := &v.layout
	s := uiScale()
	ds := dpiScale()
	topH := float32(math.Round(float64(38 * ds)))
	if topH < 34*s {
		topH = float32(math.Round(float64(34 * s)))
	}
	l.titlebarRects = l.titlebarRects[:0]
	addHitRect := func(minP, maxP imgui.Vec2) {
		l.titlebarRects = append(l.titlebarRects, minP.X, minP.Y, maxP.X, maxP.Y)
	}
	recordLastItem := func() {
		addHitRect(imgui.ItemRectMin(), imgui.ItemRectMax())
	}

	flags := imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoDocking | imgui.WindowFlagsNoSavedSettings | imgui.WindowFlagsNoScrollbar | imgui.WindowFlagsNoScrollWithMouse
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, themeVec4(themeColBg, 1))
	open := imgui.InternalBeginViewportSideBar(winTopBarID, viewport, imgui.DirUp, topH, flags)
	imgui.PopStyleColor()
	imgui.PopStyleVarV(2)

	if open {
		winPos := imgui.WindowPos()
		winW := imgui.WindowWidth()
		dl := imgui.WindowDrawList()
		dl.AddLine(imgui.Vec2{X: winPos.X, Y: winPos.Y + topH - 1}, imgui.Vec2{X: winPos.X + winW, Y: winPos.Y + topH - 1}, themeU32(themeColLine, 1))

		// Left: Logo (20 px) + "Iridium" + menus (File, Edit, View, Help).
		x := winPos.X + 12*ds
		logoSize := 20 * ds
		drawBrandLogo(imgui.Vec2{X: x, Y: winPos.Y + (topH-logoSize)*0.5}, logoSize, false)
		x += logoSize + 8*ds

		pushThemeFont(themeFontUIBold, 14)
		brandSz := imgui.CalcTextSize("Iridium")
		dl.AddTextVec2(imgui.Vec2{X: x, Y: winPos.Y + (topH-brandSz.Y)*0.5}, themeU32(themeColText, 1), "Iridium")
		popThemeFont()
		x += brandSz.X + 12*ds

		btnH := min(topH-6*ds, 26*s)
		btnY := winPos.Y + (topH-btnH)*0.5
		menuNames := [4]struct {
			label, id, popup string
		}{
			{"File", "###menu_file", "##popup_file"},
			{"Edit", "###menu_edit", "##popup_edit"},
			{"View", "###menu_view", "##popup_view"},
			{"Help", "###menu_help", "##popup_help"},
		}
		menus := menuNames[:]
		if v.viewer.active {
			// Viewer mode keeps the bar minimal; its actions live in the More menu.
			menus = nil
		}
		for _, m := range menus {
			w := imgui.CalcTextSize(m.label).X + 14*s
			imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: btnY})
			popupOpen := imgui.IsPopupOpenStr(m.popup)
			if drawTransparentButton(m.id, m.label, imgui.Vec2{X: w, Y: btnH}, themeU32(themeColTextMuted, 1), popupOpen) {
				imgui.OpenPopupStr(m.popup)
			}
			recordLastItem()
			imgui.SetNextWindowPosV(imgui.Vec2{X: x, Y: winPos.Y + topH}, imgui.CondAlways, imgui.Vec2{})
			if imgui.BeginPopup(m.popup) {
				switch m.popup {
				case "##popup_file":
					v.drawFileMenuItems()
				case "##popup_edit":
					v.drawEditMenuItems()
				case "##popup_view":
					v.drawViewMenuItems()
				case "##popup_help":
					v.drawHelpMenuItems()
				}
				imgui.EndPopup()
			}
			x += w + 2*s
		}
		leftEnd := x

		// Right-aligned cluster (laid out right-to-left): Win32 caption buttons, Export (Accent), Queue chip, Undo/Redo.
		capW := 38 * ds
		rightX := winPos.X + winW
		for i := 2; i >= 0; i-- {
			rightX -= capW
			imgui.SetCursorScreenPos(imgui.Vec2{X: rightX, Y: winPos.Y})
			var id string
			switch i {
			case 0:
				id = "###win_minimize"
			case 1:
				id = "###win_maximize"
			case 2:
				id = "###win_close"
			}
			if drawWindowCaptionButton(id, i, capW, topH-1) {
				switch i {
				case 0:
					hostWindowMinimize()
				case 1:
					hostWindowToggleMaximize()
				case 2:
					hostWindowClose()
				}
			}
			recordLastItem()
		}
		// Subtle vertical divider between app actions and window controls.
		rightX -= 6 * ds
		dl.AddLine(imgui.Vec2{X: rightX, Y: winPos.Y + 9*ds}, imgui.Vec2{X: rightX, Y: winPos.Y + topH - 10*ds}, themeU32(themeColLine, 1))
		rightX -= 8 * ds

		if v.viewer.active {
			rightX = v.drawViewerTopActions(rightX, winPos.Y+topH, btnY, btnH, recordLastItem)
		} else {

			// Export (Accent green #34C27A, dark text #06140C).
			pushThemeFont(themeFontUIBold, 13)
			exportW := imgui.CalcTextSize("Export").X + 24*s
			popThemeFont()
			rightX -= exportW
			imgui.SetCursorScreenPos(imgui.Vec2{X: rightX, Y: btnY})
			if accentButton("Export###toolbar_export", imgui.Vec2{X: exportW, Y: btnH}) {
				l.showExport, l.focusExport = true, true
			}
			l.exportButtonPos = imgui.Vec2{X: rightX + exportW*0.5, Y: btnY + btnH*0.5}
			recordLastItem()
			rightX -= 8 * s

			// Queue chip: [Queue  ===---  1/3]
			doneCount, totalCount, frac, _ := v.queueChipProgress()
			if l.queueChipText == "" || l.queueChipDone != doneCount || l.queueChipTotal != totalCount {
				l.queueChipDone, l.queueChipTotal = doneCount, totalCount
				if totalCount > 0 {
					l.queueChipText = fmt.Sprintf("%d/%d", doneCount, totalCount)
				} else {
					l.queueChipText = "0"
				}
			}
			qLabelW := imgui.CalcTextSize("Queue").X
			pushThemeFont(themeFontMono, 11)
			qCountW := imgui.CalcTextSize(l.queueChipText).X
			popThemeFont()
			barW := 64 * s
			if compact {
				barW = 36 * s
			}
			chipW := 10*s + qLabelW + 10*s + barW + 8*s + qCountW + 10*s
			rightX -= chipW
			imgui.SetCursorScreenPos(imgui.Vec2{X: rightX, Y: btnY})
			chipMin := imgui.Vec2{X: rightX, Y: btnY}
			chipMax := imgui.Vec2{X: rightX + chipW, Y: btnY + btnH}
			if imgui.InvisibleButton("###toolbar_queue", imgui.Vec2{X: chipW, Y: btnH}) {
				v.queue.visible = !v.queue.visible
				v.appearance.ShowQueue = v.queue.visible
				if v.queue.visible {
					v.ensureQueue()
				}
			}
			recordLastItem()
			chipBg := themeU32(themeColButton, 1)
			if imgui.IsItemActive() {
				chipBg = themeU32(themeColButtonActive, 1)
			} else if imgui.IsItemHovered() {
				chipBg = themeU32(themeColButtonHover, 1)
			}
			dl.AddRectFilledV(chipMin, chipMax, chipBg, 3*s, 0)
			cx := chipMin.X + 10*s
			qLabelSz := imgui.CalcTextSize("Queue")
			dl.AddTextVec2(imgui.Vec2{X: cx, Y: chipMin.Y + (btnH-qLabelSz.Y)*0.5}, themeU32(themeColText, 1), "Queue")
			cx += qLabelSz.X + 10*s
			barH := 3 * s
			barY := chipMin.Y + (btnH-barH)*0.5
			dl.AddRectFilledV(imgui.Vec2{X: cx, Y: barY}, imgui.Vec2{X: cx + barW, Y: barY + barH}, themeU32(themeColSliderTrack, 1), barH*0.5, 0)
			if frac > 0 {
				dl.AddRectFilledV(imgui.Vec2{X: cx, Y: barY}, imgui.Vec2{X: cx + barW*frac, Y: barY + barH}, themeU32(themeColAccent, 1), barH*0.5, 0)
			}
			cx += barW + 8*s
			pushThemeFont(themeFontMono, 11)
			cSz := imgui.CalcTextSize(l.queueChipText)
			dl.AddTextVec2(imgui.Vec2{X: cx, Y: chipMin.Y + (btnH-cSz.Y)*0.5}, themeU32(themeColTextMuted, 1), l.queueChipText)
			popThemeFont()
			rightX -= 6 * s

			rightX = v.drawUpdateChip(rightX, btnY, btnH, recordLastItem)

			// Redo & Undo icon buttons (28×28 transparent).
			iconBtnW := 28 * s
			rightX -= iconBtnW
			imgui.SetCursorScreenPos(imgui.Vec2{X: rightX, Y: btnY})
			canRedo := v.segments.list.CanRedo() && v.controlsAvailable()
			imgui.BeginDisabledV(!canRedo)
			if drawTransparentButton("###toolbar_redo", iconRedo, imgui.Vec2{X: iconBtnW, Y: btnH}, themeU32(themeColTextMuted, 1), false) {
				v.undoSegments(true)
			}
			if imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
				imgui.SetTooltip("Redo (" + v.shortcuts.bindings.Redo.String() + ")")
			}
			imgui.EndDisabled()
			recordLastItem()
			rightX -= 2 * s

			rightX -= iconBtnW
			imgui.SetCursorScreenPos(imgui.Vec2{X: rightX, Y: btnY})
			canUndo := v.segments.list.CanUndo() && v.controlsAvailable()
			imgui.BeginDisabledV(!canUndo)
			if drawTransparentButton("###toolbar_undo", iconUndo, imgui.Vec2{X: iconBtnW, Y: btnH}, themeU32(themeColTextMuted, 1), false) {
				v.undoSegments(false)
			}
			if imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
				imgui.SetTooltip("Undo (" + v.shortcuts.bindings.Undo.String() + ")")
			}
			imgui.EndDisabled()
			recordLastItem()

			if compact {
				rightX -= 6 * s
				inspW := imgui.CalcTextSize("Inspector").X + 14*s
				rightX -= inspW
				imgui.SetCursorScreenPos(imgui.Vec2{X: rightX, Y: btnY})
				if drawTransparentButton("###toolbar_inspector", "Inspector", imgui.Vec2{X: inspW, Y: btnH}, themeU32(themeColTextMuted, 1), l.showInspector) {
					l.showInspector, l.focusInspector = true, true
				}
				recordLastItem()
			}
		}

		// Center: project name + " — edited" when unsaved.
		projPath := v.project.path
		srcPath := v.Source().Path
		if projPath != l.titleProjPath || srcPath != l.titleSrcPath || l.titleText == "" {
			l.titleProjPath, l.titleSrcPath = projPath, srcPath
			switch {
			case projPath != "":
				l.titleText = filepath.Base(projPath)
			case srcPath != "":
				l.titleText = filepath.Base(srcPath)
			default:
				l.titleText = "Untitled.irid"
			}
		}
		title := l.titleText
		editedSuffix := ""
		if v.viewer.active {
			name, counter := v.viewerTitle()
			title = name
			if counter != "" {
				editedSuffix = "    " + counter
			}
		} else if v.unsavedEdits() {
			editedSuffix = " — edited"
		}
		pushThemeFont(themeFontUI, 12)
		nameSz := imgui.CalcTextSize(title)
		sufSz := imgui.Vec2{}
		if editedSuffix != "" {
			sufSz = imgui.CalcTextSize(editedSuffix)
		}
		totalTitleW := nameSz.X + sufSz.X
		availLeft := leftEnd + 12*s
		availRight := rightX - 12*s
		if availRight-availLeft >= totalTitleW {
			tx := winPos.X + (winW-totalTitleW)*0.5
			if tx < availLeft {
				tx = availLeft
			}
			if tx+totalTitleW > availRight {
				tx = availRight - totalTitleW
			}
			ty := winPos.Y + (topH-nameSz.Y)*0.5
			dl.AddTextVec2(imgui.Vec2{X: tx, Y: ty}, themeU32(themeColTextMuted, 1), title)
			if editedSuffix != "" {
				dl.AddTextVec2(imgui.Vec2{X: tx + nameSz.X, Y: ty}, themeU32(themeColTextFaint, 1), editedSuffix)
			}
		}
		popThemeFont()
	}
	imgui.End()

	if imgui.IsPopupOpenStrV("", imgui.PopupFlagsAnyPopup) {
		hostSetTitlebarLayout(0, nil)
	} else {
		hostSetTitlebarLayout(topH, l.titlebarRects)
	}
}

func (v *Preview) drawFileMenuItems() {
	if imgui.MenuItemBool("Open Video…###menu_open_video") {
		v.RequestOpen()
	}
	imgui.BeginDisabledV(!v.controlsAvailable() || !v.selection.rangeValue.ready() || v.project.task != nil || v.exportBusy() || len(v.importedAudio.tracks) == domain.MaxImportedAudio || len(v.importedAudio.clips) == domain.MaxImportedAudioClips)
	if imgui.MenuItemBool("Import Audio…###menu_import_audio") {
		v.requestProjectPicker(projectImportAudio)
	}
	imgui.EndDisabled()
	imgui.Separator()
	v.drawProjectMenu()
	imgui.Separator()
	if imgui.MenuItemBool("Export…###menu_export") {
		v.layout.showExport, v.layout.focusExport = true, true
	}
	imgui.Separator()
	if imgui.MenuItemBool("Exit###menu_exit") {
		hostWindowClose()
	}
}

func (v *Preview) drawEditMenuItems() {
	avail := v.controlsAvailable()
	if imgui.MenuItemBoolV("Undo###menu_undo", v.shortcuts.bindings.Undo.String(), false, avail && v.segments.list.CanUndo()) {
		v.undoSegments(false)
	}
	if imgui.MenuItemBoolV("Redo###menu_redo", v.shortcuts.bindings.Redo.String(), false, avail && v.segments.list.CanRedo()) {
		v.undoSegments(true)
	}
	imgui.Separator()
	if imgui.MenuItemBoolV("Split at playhead###menu_split", v.shortcuts.bindings.Split.String(), false, avail && !v.exportBusy()) {
		v.splitTimelineAtPlayhead()
	}
	if imgui.MenuItemBoolV("Remove marked range###menu_remove", v.shortcuts.bindings.Delete.String(), false, avail && !v.exportBusy() && v.timeline.mark.active()) {
		v.removeMarkedTimelineRange()
	}
	imgui.Separator()
	if imgui.MenuItemBoolV("Preferences…###menu_preferences", "Ctrl+,", false, true) {
		v.openPreferencesTab(v.layout.prefsTab)
	}
	if imgui.MenuItemBool("Keyboard shortcuts…###menu_shortcuts") {
		v.openPreferencesTab(prefsTabShortcuts)
	}
}

func (v *Preview) drawHelpMenuItems() {
	if imgui.MenuItemBool("Keyboard shortcuts…###help_shortcuts") {
		v.shortcuts.requested = true
	}
	if imgui.MenuItemBoolV("Diagnostics###help_diagnostics", "Ctrl+Shift+D", v.diagnostic.open, true) {
		v.diagnostic.open = !v.diagnostic.open
	}
	imgui.Separator()
	imgui.BeginDisabledV(!update.Available())
	if imgui.MenuItemBool("Check for updates…###help_check_updates") {
		v.requestUpdateCheck()
	}
	imgui.EndDisabled()
	if !update.Available() && imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
		imgui.SetTooltip("Development builds do not update. Release builds check GitHub for new versions.")
	}
	if imgui.MenuItemBool("About Iridium###help_about") {
		v.layout.aboutOpen = true
	}
}

func (v *Preview) drawAboutDialog() {
	const popupID = "About Iridium###about_dialog"
	if v.layout.aboutOpen {
		imgui.OpenPopupStr(popupID)
		v.layout.aboutOpen = false
	}
	if !imgui.IsPopupOpenStr(popupID) {
		return
	}
	s := uiScale()
	prepareModalPopup(400 * s)
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(popupID, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		return
	}
	defer imgui.EndPopup()

	p := imgui.CursorScreenPos()
	drawBrandLogo(p, 24*s, false)
	imgui.SetCursorScreenPos(imgui.Vec2{X: p.X + 34*s, Y: p.Y + 2*s})
	pushThemeFont(themeFontUIBold, 15)
	imgui.TextUnformatted("Iridium")
	popThemeFont()
	if version := update.CurrentVersion(); version == "dev" {
		imgui.TextDisabled("Development build")
	} else {
		imgui.TextDisabled("Version " + version)
	}
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	imgui.TextWrapped("Lightweight, low-latency, non-destructive video editor for Windows 11 x64.")
	imgui.TextDisabled("GPU preview via libmpv on D3D11 · Lossless, precise, and hardware export via FFmpeg.")
	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	if accentButton("Close###about_close", imgui.Vec2{X: 88 * s, Y: 28 * s}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		imgui.CloseCurrentPopup()
	}
}

func (v *Preview) drawViewerPanel() bool {
	s := uiScale()
	l := &v.layout
	headH := 32 * s
	minH, maxH := drawPanelHeaderBar(headH)
	dl := imgui.WindowDrawList()

	// Left header: "VIEWER" (11 px uppercase muted) + "1920×1080 · 60 fps" (11 px dim).
	pushThemeFont(themeFontSmall, 11)
	hx := minH.X + 12*s
	titleSz := imgui.CalcTextSize("VIEWER")
	dl.AddTextVec2(imgui.Vec2{X: hx, Y: minH.Y + (headH-titleSz.Y)*0.5}, themeU32(themeColTextMuted, 1), "VIEWER")
	hx += titleSz.X + 8*s
	meta := v.viewerMetaSummary()
	if meta != "" {
		mSz := imgui.CalcTextSize(meta)
		dl.AddTextVec2(imgui.Vec2{X: hx, Y: minH.Y + (headH-mSz.Y)*0.5}, themeU32(themeColTextDim, 1), meta)
	}
	popThemeFont()

	// Right header: [Edited | Original] segmented control + [Listen  All v] combo button.
	listenText := v.audioMonitorShortLabel()
	pushThemeFont(themeFontSmall, 11)
	lPrefixW := imgui.CalcTextSize("Listen").X
	lValW := imgui.CalcTextSize(listenText).X
	segW := imgui.CalcTextSize("Edited").X + imgui.CalcTextSize("Original").X + 38*s
	popThemeFont()
	lArrowW := 7 * s
	listenW := 8*s + lPrefixW + 6*s + lValW + 6*s + lArrowW + 8*s
	listenH := 24 * s
	rx := maxH.X - 12*s

	rx -= listenW
	lMin := imgui.Vec2{X: rx, Y: minH.Y + (headH-listenH)*0.5}
	imgui.SetCursorScreenPos(lMin)
	if imgui.InvisibleButton("###viewer_listen", imgui.Vec2{X: listenW, Y: listenH}) {
		imgui.OpenPopupStr("##viewer_listen_popup")
	}
	lBg := themeU32(themeColField, 1)
	if imgui.IsItemHovered() {
		lBg = themeU32(themeColButtonHover, 1)
	}
	dl.AddRectFilledV(lMin, imgui.Vec2{X: lMin.X + listenW, Y: lMin.Y + listenH}, lBg, 3*s, 0)
	pushThemeFont(themeFontSmall, 11)
	ly := lMin.Y + (listenH-imgui.TextLineHeight())*0.5
	lx := lMin.X + 8*s
	dl.AddTextVec2(imgui.Vec2{X: lx, Y: ly}, themeU32(themeColTextMuted, 1), "Listen")
	lx += lPrefixW + 6*s
	dl.AddTextVec2(imgui.Vec2{X: lx, Y: ly}, themeU32(themeColText, 1), listenText)
	lx += lValW + 6*s
	popThemeFont()
	cy := lMin.Y + listenH*0.5
	dl.AddTriangleFilled(
		imgui.Vec2{X: lx, Y: cy - 2*s},
		imgui.Vec2{X: lx + lArrowW, Y: cy - 2*s},
		imgui.Vec2{X: lx + lArrowW*0.5, Y: cy + 2.5*s},
		themeU32(themeColTextMuted, 1),
	)

	imgui.SetNextWindowPosV(imgui.Vec2{X: lMin.X, Y: minH.Y + headH}, imgui.CondAlways, imgui.Vec2{})
	if imgui.BeginPopup("##viewer_listen_popup") {
		u := &v.timeline
		if imgui.SelectableBoolV("Default track###listen_default", u.audioMonitor == 0, 0, imgui.Vec2{}) {
			u.audioMonitor = 0
		}
		imgui.BeginDisabledV(!u.audioAligned || len(u.audioTracks) < 2)
		if imgui.SelectableBoolV("All tracks###listen_all", u.audioMonitor == monitorAllAudio, 0, imgui.Vec2{}) {
			u.audioMonitor = monitorAllAudio
		}
		imgui.EndDisabled()
		for _, track := range u.audioTracks {
			if imgui.SelectableBoolV(track.label, u.audioMonitor == track.stream+1, 0, imgui.Vec2{}) {
				u.audioMonitor = track.stream + 1
			}
		}
		imgui.EndPopup()
	}

	rx -= 8*s + segW
	imgui.SetCursorScreenPos(imgui.Vec2{X: rx, Y: minH.Y + (headH-26*s)*0.5})
	if pick := drawSegmentedTwo("###viewer_edited", "Edited", "###viewer_original", "Original", l.viewerOriginal); pick >= 0 {
		l.viewerOriginal = pick == 1
	}

	// Video canvas area (background #090A0A, full width, zero margins).
	imgui.SetCursorScreenPos(imgui.Vec2{X: minH.X, Y: maxH.Y})
	transportH := 48 * s
	videoH := max(1, imgui.ContentRegionAvail().Y-transportH)
	previewDrawn := false
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColViewerBg, 1))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
	openChild := imgui.BeginChildStrV("##video image", imgui.Vec2{X: maxH.X - minH.X, Y: videoH}, 0, imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoScrollWithMouse)
	imgui.PopStyleVar()
	imgui.PopStyleColor()
	if openChild {
		v.Draw()
		previewDrawn = true
	}
	imgui.EndChild()

	// Bottom transport bar (48 px).
	imgui.SetCursorScreenPos(imgui.Vec2{X: minH.X, Y: maxH.Y + videoH})
	v.drawEditorTransport(maxH.X-minH.X, transportH)
	return previewDrawn
}

func (v *Preview) viewerMetaSummary() string {
	l := &v.layout
	src := v.Source()
	w, h := v.width, v.height
	if w == 0 || h == 0 {
		w, h = v.state.Width, v.state.Height
	}
	ready := !src.Loading && len(src.Metadata.Streams) > 0
	if l.viewerMetaGen == src.Generation && l.viewerMetaW == w && l.viewerMetaH == h && l.viewerMetaReady == ready {
		return l.viewerMetaText
	}
	l.viewerMetaGen, l.viewerMetaW, l.viewerMetaH, l.viewerMetaReady = src.Generation, w, h, ready
	if w <= 0 || h <= 0 {
		l.viewerMetaText = ""
		return ""
	}
	var fpsText string
	for _, st := range src.Metadata.Streams {
		if st.Video != nil && !st.Video.AttachedPicture {
			rate := st.Video.AverageFrameRate
			if rate == nil || rate.Denominator <= 0 {
				rate = st.Video.NominalFrameRate
			}
			if rate != nil && rate.Denominator > 0 {
				fps := float64(rate.Numerator) / float64(rate.Denominator)
				if math.Abs(fps-math.Round(fps)) < 0.05 {
					fpsText = fmt.Sprintf(" · %.0f fps", math.Round(fps))
				} else {
					fpsText = fmt.Sprintf(" · %.2f fps", fps)
				}
			}
			break
		}
	}
	l.viewerMetaText = fmt.Sprintf("%d×%d%s", w, h, fpsText)
	return l.viewerMetaText
}

func (v *Preview) audioMonitorShortLabel() string {
	u := &v.timeline
	if u.audioMonitor == monitorAllAudio {
		return "All"
	}
	if u.audioMonitor > 0 {
		for _, track := range u.audioTracks {
			if track.stream+1 == u.audioMonitor {
				return track.shortName
			}
		}
	}
	if len(u.audioTracks) > 1 {
		return "Default"
	}
	return "All"
}

func (v *Preview) drawEditorTransport(width, height float32) {
	s := uiScale()
	l := &v.layout
	available := v.controlsAvailable()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	pos := imgui.CursorScreenPos()
	dl := imgui.WindowDrawList()
	dl.AddRectFilled(pos, imgui.Vec2{X: pos.X + width, Y: pos.Y + height}, themeU32(themeColBg, 1))
	dl.AddLine(imgui.Vec2{X: pos.X, Y: pos.Y}, imgui.Vec2{X: pos.X + width, Y: pos.Y}, themeU32(themeColLine, 1))

	// Left: Edited timecode (DM Mono Medium 17 px: HH:MM:SS white + .mmm dim) + "orig. HH:MM:SS.mmm" (DM Mono 11 px dim).
	editedPos, onTimeline := v.editorTimelinePosition()
	hasPosition := available && (v.state.HasPosition || v.seekFinish != 0 || v.scrubbing)
	if !l.tcEditedValid || l.tcEditedDur != editedPos || (hasPosition && onTimeline) != l.tcEditedValid {
		l.tcEditedDur, l.tcEditedValid = editedPos, hasPosition && onTimeline
		full := timecode(editedPos, l.tcEditedValid)
		if dot := strings.LastIndexByte(full, '.'); dot >= 0 {
			l.tcEditedMain, l.tcEditedFrac = full[:dot], full[dot:]
		} else {
			l.tcEditedMain, l.tcEditedFrac = full, ""
		}
	}
	origPos := v.cursorPosition()
	origValid := hasPosition && !v.inAudioTail()
	if l.tcOrigText == "" || l.tcOrigDur != origPos || l.tcOrigValid != origValid {
		l.tcOrigDur, l.tcOrigValid = origPos, origValid
		l.tcOrigText = "orig. " + timecode(origPos, origValid)
	}

	leftX := pos.X + 12*s
	pushThemeFont(themeFontMonoBig, 17)
	mainSz := imgui.CalcTextSize(l.tcEditedMain)
	tcY := pos.Y + 6*s
	dl.AddTextVec2(imgui.Vec2{X: leftX, Y: tcY}, themeU32(themeColText, 1), l.tcEditedMain)
	if l.tcEditedFrac != "" {
		dl.AddTextVec2(imgui.Vec2{X: leftX + mainSz.X, Y: tcY}, themeU32(themeColTextDim, 1), l.tcEditedFrac)
	}
	popThemeFont()
	pushThemeFont(themeFontMono, 11)
	dl.AddTextVec2(imgui.Vec2{X: leftX, Y: tcY + mainSz.Y + 1*s}, themeU32(themeColTextDim, 1), l.tcOrigText)
	popThemeFont()

	// Center: 5 transport buttons (Start, Prev frame, WHITE Play/Pause 40×32, Next frame, End).
	iconBtn := 28 * s
	playW, playH := 40*s, 32*s
	gap := 2 * s
	playGap := 6 * s
	clusterW := iconBtn*4 + playW + gap*2 + playGap*2
	cx := pos.X + max(155*s, (width-clusterW)*0.5)
	iconY := pos.Y + (height-iconBtn)*0.5
	playY := pos.Y + (height-playH)*0.5

	imgui.BeginDisabledV(!available || !focused)
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###transport_start", 0, themeU32(themeColTextMuted, 1)) {
		v.seekResume = false
		v.seekTimeline(0)
	}
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Jump to start")
	}
	cx += iconBtn + gap

	imgui.PushItemFlag(imgui.ItemFlagsButtonRepeat, true)
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###transport_prev", 1, themeU32(themeColText, 1)) {
		v.stepEditor(-1)
	}
	imgui.PopItemFlag()
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Previous frame (" + v.shortcuts.bindings.PreviousFrame.String() + ")")
	}
	cx += iconBtn + playGap

	playing := available && v.timelinePlaying()
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: playY})
	if drawWhitePlayButton("###playback", playing, v.showPlayStart()) {
		v.playStop()
	}
	if imgui.IsItemHovered() {
		b := &v.shortcuts.bindings
		if v.playback.StopReturnsToStart {
			imgui.SetTooltip("Play / stop (" + b.PlayPause.String() + "): stopping returns to where playback started.\nPause here (" + b.PauseHere.String() + ")")
		} else {
			imgui.SetTooltip("Play / pause (" + b.PlayPause.String() + ")")
		}
	}
	cx += playW + playGap

	imgui.PushItemFlag(imgui.ItemFlagsButtonRepeat, true)
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###transport_next", 2, themeU32(themeColText, 1)) {
		v.stepEditor(1)
	}
	imgui.PopItemFlag()
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Next frame (" + v.shortcuts.bindings.NextFrame.String() + ")")
	}
	cx += iconBtn + gap

	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###transport_end", 3, themeU32(themeColTextMuted, 1)) {
		v.seekResume = false
		v.seekTimeline(v.timelineDuration())
	}
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Jump to end")
	}
	cx += iconBtn

	// Right: "Mark In" and "Mark Out" buttons (26 px height, #1F2120, radius 3).
	pushThemeFont(themeFontUI, 12)
	inW := imgui.CalcTextSize("Mark In").X + 18*s
	outW := imgui.CalcTextSize("Mark Out").X + 18*s
	markH := 26 * s
	markY := pos.Y + (height-markH)*0.5
	markX := pos.X + width - 12*s - outW - 4*s - inW
	if markX > cx+8*s {
		imgui.SetCursorScreenPos(imgui.Vec2{X: markX, Y: markY})
		if imgui.ButtonV("Mark In###mark_in", imgui.Vec2{X: inW, Y: markH}) {
			v.markTimelineEdge(true)
		}
		imgui.SetCursorScreenPos(imgui.Vec2{X: markX + inW + 4*s, Y: markY})
		if imgui.ButtonV("Mark Out###mark_out", imgui.Vec2{X: outW, Y: markH}) {
			v.markTimelineEdge(false)
		}
	}
	popThemeFont()
	imgui.EndDisabled()
}

func (v *Preview) markTimelineEdge(isIn bool) {
	if !v.controlsAvailable() || v.timeline.index.Duration() <= 0 {
		return
	}
	pos, ok := v.editorTimelinePosition()
	if !ok {
		return
	}
	u := &v.timeline
	dur := u.index.Duration()
	pos = min(max(0, pos), dur)
	if isIn {
		end := u.mark.end
		if !u.mark.active() || end <= pos {
			end = dur
		}
		if pos < end {
			u.mark = timelineMark{start: pos, end: end}
		}
	} else {
		start := u.mark.start
		if !u.mark.active() || start >= pos {
			start = 0
		}
		if start < pos {
			u.mark = timelineMark{start: start, end: pos}
		}
	}
	// Also synchronize original-source selection when whole source is active.
	if v.segments.list.WholeSource() && v.selection.rangeValue.ready() {
		if src, _, mapped := u.index.SourceTime(pos); mapped {
			if isIn {
				v.setSelectionEdge(selectionIn, src)
			} else {
				v.setSelectionEdge(selectionOut, src)
			}
		}
	}
}

func (v *Preview) undoSegments(redo bool) {
	revision := v.segments.list.Revision()
	audioRevision := v.segments.list.AudioRevision()
	changed := v.segments.list.Undo
	if redo {
		changed = v.segments.list.Redo
	}
	if changed() {
		v.syncTimeline()
		if audioRevision != v.segments.list.AudioRevision() {
			v.audioEditChanged()
		}
		if revision == v.segments.list.Revision() {
			return
		}
		v.segments.selected = min(max(0, v.segments.selected), v.segments.list.Len()-1)
		v.loadSegment(v.segments.selected)
		if v.segments.selected >= 0 {
			v.followSelectionEdge(selectionIn)
		}
	}
}

func sameLineIfFits(label string) {
	style := imgui.CurrentStyle()
	right := imgui.CursorScreenPos().X + imgui.ContentRegionAvail().X
	if imgui.ItemRectMax().X+style.ItemSpacing().X+imgui.CalcTextSize(label).X+style.FramePadding().X*2 <= right {
		imgui.SameLine()
	}
}
