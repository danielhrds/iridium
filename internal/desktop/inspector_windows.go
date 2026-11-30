package desktop

import (
	"fmt"
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
)

func (v *Preview) drawInspectorPanel() {
	s := uiScale()
	l := &v.layout
	if l.requestedTab >= 0 && l.requestedTab <= 2 {
		l.inspectorTab = l.requestedTab
		l.requestedTab = -1
	}

	// 32 px tab header bar: Inspector | Media | Clips with 2 px Accent bottom underline.
	headH := 32 * s
	minH, maxH := drawPanelHeaderBar(headH)
	dl := imgui.WindowDrawList()
	tabs := [3]struct {
		label, id string
	}{
		{"Inspector", "###tab_inspector"},
		{"Media", "###tab_media"},
		{"Clips", "###tab_clips"},
	}
	tx := minH.X + 14*s
	for i, tab := range tabs {
		active := l.inspectorTab == i
		if active {
			pushThemeFont(themeFontUIBold, 12)
		} else {
			pushThemeFont(themeFontUI, 12)
		}
		sz := imgui.CalcTextSize(tab.label)
		popThemeFont()
		imgui.SetCursorScreenPos(imgui.Vec2{X: tx, Y: minH.Y})
		if imgui.InvisibleButton(tab.id, imgui.Vec2{X: sz.X, Y: headH}) {
			l.inspectorTab = i
		}
		hov := imgui.IsItemHovered()
		col := themeU32(themeColTextDim, 1)
		if active {
			col = themeU32(themeColText, 1)
		} else if hov {
			col = themeU32(themeColTextMuted, 1)
		}
		if active {
			pushThemeFont(themeFontUIBold, 12)
		} else {
			pushThemeFont(themeFontUI, 12)
		}
		dl.AddTextVec2(imgui.Vec2{X: tx, Y: maxH.Y - 8*s - sz.Y}, col, tab.label)
		popThemeFont()
		if active {
			dl.AddRectFilled(imgui.Vec2{X: tx, Y: maxH.Y - 2*s}, imgui.Vec2{X: tx + sz.X, Y: maxH.Y}, themeU32(themeColAccent, 1))
		}
		tx += sz.X + 16*s
	}

	// Scrollable inspector body with 14 px padding.
	imgui.SetCursorScreenPos(imgui.Vec2{X: minH.X, Y: maxH.Y})
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 14 * s, Y: 14 * s})
	open := imgui.BeginChildStrV("##inspector content", imgui.Vec2{X: maxH.X - minH.X, Y: max(1, imgui.ContentRegionAvail().Y)}, imgui.ChildFlagsAlwaysUseWindowPadding, 0)
	imgui.PopStyleVar()
	if open {
		switch l.inspectorTab {
		case 0:
			v.drawInspectorMainTab()
		case 1:
			v.drawInspectorMediaTab()
		case 2:
			v.drawInspectorClipsTab()
		}
	}
	imgui.EndChild()
}

func (v *Preview) drawInspectorSectionTitle(title string) {
	pushThemeFont(themeFontSmall, 10)
	imgui.TextColored(themeVec4(themeColTextDim, 1), title)
	popThemeFont()
}

func (v *Preview) drawInspectorMainTab() {
	s := uiScale()
	v.syncCrop()
	u := &v.crop
	avail := v.controlsAvailable() && u.sourceKnown && !v.exportBusy() && windowFocused() && v.picker == nil && !v.wantDialog
	contentW := max(1, imgui.ContentRegionAvail().X)
	dl := imgui.WindowDrawList()

	// === IMAGE ===
	rowStart := imgui.CursorScreenPos()
	v.drawInspectorSectionTitle("IMAGE")
	hasImageEdits := u.enabled || u.applied || u.turns != 0 || u.flipH || u.flipV
	pushThemeFont(themeFontSmall, 11)
	resetW := imgui.CalcTextSize("Reset").X + 12*s
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X + contentW - resetW, Y: rowStart.Y - 3*s})
	imgui.BeginDisabledV(!avail || !hasImageEdits)
	if drawTransparentButton("###image_reset", "Reset", imgui.Vec2{X: resetW, Y: 20 * s}, themeU32(themeColTextDim, 1), false) {
		u.area = fullCrop(u.width, u.height)
		u.enabled, u.applied, u.turns, u.flipH, u.flipV = false, false, 0, false, false
		u.drag = cropGesture{}
		v.visualChanged()
	}
	imgui.EndDisabled()
	popThemeFont()

	imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X, Y: rowStart.Y + 20*s})
	// Crop pill toggle (28×16 emerald when on) + "Crop" + "x, y · W×H" mono muted.
	imgui.BeginDisabledV(!avail || v.inAudioTail())
	cropRow := imgui.CursorScreenPos()
	cropActive := u.enabled || u.applied
	if drawSwitchToggle("###crop_toggle", &cropActive) {
		u.enabled = cropActive
		u.applied = cropActive
		u.drag = cropGesture{}
		v.visualChanged()
	}
	pushThemeFont(themeFontUI, 12)
	lblSz := imgui.CalcTextSize("Crop")
	dl.AddTextVec2(imgui.Vec2{X: cropRow.X + 36*s, Y: cropRow.Y + (16*s-lblSz.Y)*0.5}, themeU32(themeColText, 1), "Crop")
	popThemeFont()
	if u.width > 0 && u.height > 0 {
		coordText := fmt.Sprintf("%d, %d · %d×%d", u.area.Left, u.area.Top, u.area.Right-u.area.Left, u.area.Bottom-u.area.Top)
		pushThemeFont(themeFontMono, 11)
		cSz := imgui.CalcTextSize(coordText)
		dl.AddTextVec2(imgui.Vec2{X: cropRow.X + contentW - cSz.X, Y: cropRow.Y + (16*s-cSz.Y)*0.5}, themeU32(themeColTextMuted, 1), coordText)
		popThemeFont()
	}

	imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X, Y: cropRow.Y + 26*s})
	// 4 equal icon-only transform buttons (Rotate CCW, Rotate CW, Flip H, Flip V).
	gap := 4 * s
	cellW := (contentW - gap*3) / 4
	cellH := 28 * s
	xfButtons := [4]struct {
		id, icon, tip string
		action        func()
	}{
		{"###xf_rot_ccw", iconRotateCCW, "Rotate 90° counter-clockwise", func() { u.turns = (u.turns + 3) % 4; v.visualChanged() }},
		{"###xf_rot_cw", iconRotateCW, "Rotate 90° clockwise", func() { u.turns = (u.turns + 1) % 4; v.visualChanged() }},
		{"###xf_flip_h", iconFlipHorizontal, "Flip horizontal", func() { u.flipH = !u.flipH; v.visualChanged() }},
		{"###xf_flip_v", iconFlipVertical, "Flip vertical", func() { u.flipV = !u.flipV; v.visualChanged() }},
	}
	xfStart := imgui.CursorScreenPos()
	for i, b := range xfButtons {
		bx := xfStart.X + float32(i)*(cellW+gap)
		imgui.SetCursorScreenPos(imgui.Vec2{X: bx, Y: xfStart.Y})
		active := (i == 2 && u.flipH) || (i == 3 && u.flipV)
		bg := themeU32(themeColField, 1)
		if active {
			bg = themeU32(themeColButtonActive, 1)
		}
		if imgui.InvisibleButton(b.id, imgui.Vec2{X: cellW, Y: cellH}) {
			b.action()
		}
		if imgui.IsItemHovered() {
			bg = themeU32(themeColButtonHover, 1)
			imgui.SetTooltip(b.tip)
		}
		pMin := imgui.Vec2{X: bx, Y: xfStart.Y}
		pMax := imgui.Vec2{X: bx + cellW, Y: xfStart.Y + cellH}
		dl.AddRectFilledV(pMin, pMax, bg, 3*s, 0)
		if active {
			dl.AddRectV(pMin, pMax, themeU32(themeColAccent, 0.8), 3*s, 1, 0)
		}
		ts := imgui.CalcTextSize(b.icon)
		dl.AddTextVec2(imgui.Vec2{X: bx + (cellW-ts.X)*0.5, Y: xfStart.Y + (cellH-ts.Y)*0.5}, themeU32(themeColText, 1), b.icon)
	}
	imgui.SetCursorScreenPos(imgui.Vec2{X: xfStart.X, Y: xfStart.Y + cellH + 8*s})

	// Outlined "Save frame as PNG" button opening popup (Original / With edits).
	canPNG := v.frameCaptureAvailable() && !v.exportBusy() && v.picker == nil && !v.wantDialog
	imgui.BeginDisabledV(!canPNG)
	if drawOutlinedButton("###save_png", "Save frame as PNG", contentW) {
		imgui.OpenPopupStr("##png_mode_popup")
	}
	imgui.EndDisabled()
	if imgui.BeginPopup("##png_mode_popup") {
		if imgui.MenuItemBool("Original frame###png_original") {
			v.requestFrameSave(false)
		}
		if imgui.MenuItemBool("With current edits###png_edited") {
			v.requestFrameSave(true)
		}
		imgui.EndPopup()
	}
	if v.frame.status != "" {
		pushThemeFont(themeFontSmall, 11)
		imgui.TextColored(themeVec4(themeColTextMuted, 1), v.frame.status)
		popThemeFont()
	}
	imgui.EndDisabled()

	// === AUDIO ===
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X, Y: imgui.CursorScreenPos().Y + 10*s})
	v.drawInspectorSectionTitle("AUDIO")
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X, Y: imgui.CursorScreenPos().Y + 2*s})

	var clipWarnTrack string
	for idx, track := range v.timeline.audioTracks {
		waveCol, _ := trackWaveAndBody(idx, false)
		muted := v.segments.list.TrackMuted(track.stream)
		gainDB := v.segments.list.AudioGainDB(-1, track.stream)
		if !muted && gainDB > 0 && clipWarnTrack == "" {
			clipWarnTrack = track.shortName
		}
		v.drawInspectorAudioRow(
			fmt.Sprintf("###insp_audio_%d", track.stream),
			track.shortName,
			waveCol,
			gainDB,
			muted,
			contentW,
			func(newDB int) { v.setTimelineAudioGain(-1, track.stream, newDB) },
			func() { v.toggleTimelineAudioMute(-1, track.stream) },
		)
	}
	for idx := range v.importedAudio.tracks {
		tr := &v.importedAudio.tracks[idx]
		if len(tr.clips) == 0 {
			continue
		}
		waveCol, _ := trackWaveAndBody(idx, true)
		first := tr.clips[0]
		if !first.Muted && first.GainDB > 0 && clipWarnTrack == "" {
			clipWarnTrack = tr.name
		}
		v.drawInspectorAudioRow(
			fmt.Sprintf("###insp_imp_%d", idx),
			tr.name,
			waveCol,
			first.GainDB,
			first.Muted,
			contentW,
			func(newDB int) {
				for _, c := range tr.clips {
					c.GainDB = newDB
					v.updateImportedClip(c)
				}
			},
			func() {
				nextMute := !first.Muted
				for _, c := range tr.clips {
					c.Muted = nextMute
					v.updateImportedClip(c)
				}
			},
		)
	}
	if len(v.timeline.audioTracks) == 0 && len(v.importedAudio.tracks) == 0 {
		pushThemeFont(themeFontSmall, 11)
		imgui.TextColored(themeVec4(themeColTextDim, 1), "No audio tracks")
		popThemeFont()
	}
	if clipWarnTrack != "" {
		wPos := imgui.CursorScreenPos()
		dl.AddTextVec2(wPos, themeU32(themeColWarn, 1), iconTriangleAlert)
		pushThemeFont(themeFontSmall, 11)
		dl.AddTextVec2(imgui.Vec2{X: wPos.X + 18*s, Y: wPos.Y + 1*s}, themeU32(themeColTextMuted, 1), clipWarnTrack+" above 0 dB may clip")
		popThemeFont()
		imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X, Y: wPos.Y + 18*s})
	}

	// === CLIPS ===
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X, Y: imgui.CursorScreenPos().Y + 8*s})
	clipsHeader := imgui.CursorScreenPos()
	v.drawInspectorSectionTitle("CLIPS")
	durText := shortTimelineDuration(v.timelineDuration())
	pushThemeFont(themeFontMono, 11)
	dSz := imgui.CalcTextSize(durText)
	dl.AddTextVec2(imgui.Vec2{X: clipsHeader.X + contentW - dSz.X, Y: clipsHeader.Y}, themeU32(themeColTextMuted, 1), durText)
	popThemeFont()
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowStart.X, Y: clipsHeader.Y + 18*s})
	v.drawInspectorClipsList(contentW)
}

func (v *Preview) drawInspectorAudioRow(id, name string, chipColor uint32, gainDB int, muted bool, width float32, setGain func(int), toggleMute func()) {
	s := uiScale()
	dl := imgui.WindowDrawList()
	rowPos := imgui.CursorScreenPos()
	rowH := 16 * s

	// 3×12 track color chip + track name (neutral) + mono dB + mute speaker icon.
	chipY := rowPos.Y + (rowH-12*s)*0.5
	dl.AddRectFilledV(imgui.Vec2{X: rowPos.X, Y: chipY}, imgui.Vec2{X: rowPos.X + 3*s, Y: chipY + 12*s}, themeU32(chipColor, 1), 1.5*s, 0)
	pushThemeFont(themeFontUI, 12)
	nameY := rowPos.Y + (rowH-imgui.TextLineHeight())*0.5
	dl.PushClipRectV(imgui.Vec2{X: rowPos.X + 10*s, Y: rowPos.Y}, imgui.Vec2{X: rowPos.X + width - 72*s, Y: rowPos.Y + rowH}, true)
	dl.AddTextVec2(imgui.Vec2{X: rowPos.X + 10*s, Y: nameY}, themeU32(themeColText, 1), name)
	dl.PopClipRect()
	popThemeFont()

	iconW := 18 * s
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowPos.X + width - iconW, Y: rowPos.Y})
	spIcon := iconVolume
	spCol := themeU32(themeColTextDim, 1)
	if muted {
		spIcon = iconVolumeMute
		spCol = themeU32(themeColText, 1)
	}
	if drawTransparentButton(id+"_mute", spIcon, imgui.Vec2{X: iconW, Y: rowH}, spCol, false) {
		toggleMute()
	}

	dbText := fmt.Sprintf("%+d.0 dB", gainDB)
	if gainDB == 0 {
		dbText = "0.0 dB"
	}
	pushThemeFont(themeFontMono, 11)
	dbSz := imgui.CalcTextSize(dbText)
	dl.AddTextVec2(imgui.Vec2{X: rowPos.X + width - iconW - 6*s - dbSz.X, Y: rowPos.Y + (rowH-dbSz.Y)*0.5}, themeU32(themeColText, 1), dbText)
	popThemeFont()

	// Neutral slider (-60..+12 dB, 0 dB mark at 60/72 = 0.8333, 12 px white knob).
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowPos.X, Y: rowPos.Y + rowH + 1*s})
	val := float32(gainDB)
	if drawNeutralSlider(id+"_slider", &val, float32(domain.MinAudioGainDB), float32(domain.MaxAudioGainDB), width, 12*s, 60.0/72.0) {
		next := int(math.Round(float64(val)))
		if next != gainDB {
			setGain(next)
		}
	}
	imgui.SetCursorScreenPos(imgui.Vec2{X: rowPos.X, Y: rowPos.Y + rowH + 22*s})
}

func (v *Preview) drawInspectorClipsList(width float32) {
	s := uiScale()
	dl := imgui.WindowDrawList()
	u := &v.timeline
	count := u.index.Len()
	if count == 0 {
		pushThemeFont(themeFontSmall, 11)
		imgui.TextColored(themeVec4(themeColTextDim, 1), "No clips")
		popThemeFont()
		return
	}
	rowH := 30 * s
	thumbW, thumbH := 36*s, 20*s
	for i := range count {
		clip := u.index.At(i)
		selected := (v.segments.list.WholeSource() && u.wholeSelected) || (!v.segments.list.WholeSource() && i == v.segments.selected)
		pos := imgui.CursorScreenPos()
		if imgui.InvisibleButton(fmt.Sprintf("###insp_clip_%d", i), imgui.Vec2{X: width, Y: rowH}) {
			if v.segments.list.WholeSource() {
				u.wholeSelected = true
			} else {
				v.loadSegment(i)
				v.followSelectionEdge(selectionIn)
			}
		}
		hov := imgui.IsItemHovered()
		pMax := imgui.Vec2{X: pos.X + width, Y: pos.Y + rowH}
		if selected {
			dl.AddRectFilledV(pos, pMax, themeU32(themeColField, 1), 3*s, 0)
			dl.AddRectFilled(pos, imgui.Vec2{X: pos.X + 2*s, Y: pMax.Y}, themeU32(themeColAccent, 1))
		} else if hov {
			dl.AddRectFilledV(pos, pMax, themeU32(themeColField, 0.5), 3*s, 0)
		}

		// Mini thumbnail (36×20) from the thumbnail atlas if cached, otherwise subtle dark frame.
		tMin := imgui.Vec2{X: pos.X + 8*s, Y: pos.Y + (rowH-thumbH)*0.5}
		tMax := imgui.Vec2{X: tMin.X + thumbW, Y: tMin.Y + thumbH}
		dl.AddRectFilledV(tMin, tMax, themeU32(0x0B0C0C, 1), 2*s, 0)
		v.thumbnails.drawNearest(dl, clip.SourceStart, tMin, tMax)

		startText := shortTimelineDuration(clip.SourceStart)
		endText := shortTimelineDuration(clip.SourceEnd)
		durText := shortClipLen(clip.End - clip.Start)
		pushThemeFont(themeFontMono, 11)
		dSz := imgui.CalcTextSize(durText)
		sSz := imgui.CalcTextSize(startText)
		textY := pos.Y + (rowH-sSz.Y)*0.5
		rx := tMax.X + 8*s
		dl.AddTextVec2(imgui.Vec2{X: rx, Y: textY}, themeU32(themeColText, 1), startText)
		rx += sSz.X + 4*s
		// Crisp vector arrow (->) so DM Mono never renders '?'.
		ay := pos.Y + rowH*0.5
		arrowCol := themeU32(themeColTextDim, 1)
		dl.AddLine(imgui.Vec2{X: rx, Y: ay}, imgui.Vec2{X: rx + 7*s, Y: ay}, arrowCol)
		dl.AddLine(imgui.Vec2{X: rx + 4.5*s, Y: ay - 2.5*s}, imgui.Vec2{X: rx + 7*s, Y: ay}, arrowCol)
		dl.AddLine(imgui.Vec2{X: rx + 4.5*s, Y: ay + 2.5*s}, imgui.Vec2{X: rx + 7*s, Y: ay}, arrowCol)
		rx += 11 * s
		dl.AddTextVec2(imgui.Vec2{X: rx, Y: textY}, themeU32(themeColText, 1), endText)
		dl.AddTextVec2(imgui.Vec2{X: pMax.X - 8*s - dSz.X, Y: textY}, themeU32(themeColTextMuted, 1), durText)
		popThemeFont()

		if !v.segments.list.WholeSource() && imgui.BeginPopupContextItem() {
			if imgui.MenuItemBool("Go to clip") {
				v.loadSegment(i)
				v.followSelectionEdge(selectionIn)
			}
			if i > 0 && imgui.MenuItemBool("Move up") {
				if v.segments.list.Move(i, i-1) {
					v.segments.selected = i - 1
					v.selectChangedSegment()
				}
			}
			if i < count-1 && imgui.MenuItemBool("Move down") {
				if v.segments.list.Move(i, i+1) {
					v.segments.selected = i + 1
					v.selectChangedSegment()
				}
			}
			if imgui.MenuItemBool("Remove clip") {
				v.segments.selected = i
				v.removeSelectedSegment()
			}
			imgui.EndPopup()
		}
	}
}

func (v *Preview) drawInspectorMediaTab() {
	s := uiScale()
	v.drawInspectorSectionTitle("SOURCE")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	v.DrawSource()
	imgui.Dummy(imgui.Vec2{Y: 12 * s})
	v.drawInspectorSectionTitle("IMPORTED AUDIO")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	imgui.TextColored(themeVec4(themeColTextMuted, 1), fmt.Sprintf("Tracks: %d / %d · Clips: %d / %d", len(v.importedAudio.tracks), domain.MaxImportedAudio, len(v.importedAudio.clips), domain.MaxImportedAudioClips))
	imgui.BeginDisabledV(!v.controlsAvailable() || !v.selection.rangeValue.ready() || v.project.task != nil || v.exportBusy() || len(v.importedAudio.tracks) == domain.MaxImportedAudio || len(v.importedAudio.clips) == domain.MaxImportedAudioClips)
	if drawOutlinedButton("###media_import_audio", "Import audio…", 0) {
		v.requestProjectPicker(projectImportAudio)
	}
	imgui.EndDisabled()
}

func (v *Preview) drawInspectorClipsTab() {
	s := uiScale()
	v.drawInspectorSectionTitle("RANGE SELECTION")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	v.drawSelection(true)
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	v.drawInspectorSectionTitle("KEPT CLIPS")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	v.DrawSegments()
}

func shortTimelineDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	ms := int(d / time.Millisecond)
	h := ms / 3600000
	m := (ms % 3600000) / 60000
	sec := (ms % 60000) / 1000
	rem := ms % 1000
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, sec, rem)
	}
	return fmt.Sprintf("%02d:%02d.%03d", m, sec, rem)
}

func shortClipLen(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	tenths := int(d / (100 * time.Millisecond))
	m := tenths / 600
	sec := (tenths % 600) / 10
	t := tenths % 10
	return fmt.Sprintf("%d:%02d.%d", m, sec, t)
}
