package desktop

import (
	"math"
	"os/exec"
	"path/filepath"

	"github.com/AllenDang/cimgui-go/imgui"
)

// Fixed window IDs decoupled from visible labels so tests and dock layout never
// break when display text changes.
const (
	winTopBarID    = "##iridium_topbar"
	winViewerID    = "Viewer###viewer_window"
	winInspectorID = "Inspector###inspector_window"
	winTimelineID  = "Timeline###timeline_window"
	winExportID    = "Export###export_window"
	winQueueID     = "Export queue###queue_window"
	// winViewerModeID is the full-window surface of viewer mode.
	winViewerModeID = "##iridium_viewer_mode"
)

// drawFilledButton renders a secondary button: #1F2120 fill, 3 px corners, text centered.
func drawFilledButton(id, label string, size imgui.Vec2) bool {
	s := uiScale()
	if size.X <= 0 {
		size.X = imgui.CalcTextSize(label).X + 20*s
	}
	if size.Y <= 0 {
		size.Y = 28 * s
	}
	pos := imgui.CursorScreenPos()
	pressed := imgui.InvisibleButton(id, size)
	bg := themeU32(themeColButton, 1)
	if imgui.IsItemActive() {
		bg = themeU32(themeColButtonActive, 1)
	} else if imgui.IsItemHovered() {
		bg = themeU32(themeColButtonHover, 1)
	}
	dl := imgui.WindowDrawList()
	dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + size.X, Y: pos.Y + size.Y}, bg, 3*s, 0)
	ts := imgui.CalcTextSize(label)
	dl.AddTextVec2(imgui.Vec2{X: pos.X + (size.X-ts.X)*0.5, Y: pos.Y + (size.Y-ts.Y)*0.5}, themeU32(themeColText, 1), label)
	return pressed
}

func drawSwitchToggle(id string, value *bool) bool {
	s := uiScale()
	w, h := 28*s, 16*s
	pos := imgui.CursorScreenPos()
	pressed := imgui.InvisibleButton(id, imgui.Vec2{X: w, Y: h})
	if pressed {
		*value = !*value
	}
	hovered := imgui.IsItemHovered()
	dl := imgui.WindowDrawList()
	radius := h * 0.5
	bg := themeU32(themeColSliderTrack, 1)
	if *value {
		bg = themeU32(themeColAccent, 1)
		if hovered {
			bg = themeU32(themeColAccentHover, 1)
		}
	} else if hovered {
		bg = themeU32(0x3E4240, 1)
	}
	dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + w, Y: pos.Y + h}, bg, radius, 0)
	knobR := (h - 4*s) * 0.5
	knobX := pos.X + 2*s + knobR
	knobCol := themeU32(themeColTextMuted, 1)
	if *value {
		knobX = pos.X + w - 2*s - knobR
		knobCol = themeU32(themeColAccentText, 1)
	}
	dl.AddCircleFilledV(imgui.Vec2{X: knobX, Y: pos.Y + radius}, knobR, knobCol, 16)
	return pressed
}

func drawNeutralSlider(id string, value *float32, minVal, maxVal, width, knobDia, markFraction float32) bool {
	s := uiScale()
	hitH := max(16*s, knobDia+4*s)
	pos := imgui.CursorScreenPos()
	imgui.InvisibleButton(id, imgui.Vec2{X: width, Y: hitH})
	active := imgui.IsItemActive()
	hovered := imgui.IsItemHovered()
	changed := false
	if active && maxVal > minVal {
		mx := imgui.MousePos().X
		t := (mx - pos.X) / max(1, width)
		t = max(0, min(1, t))
		next := minVal + t*(maxVal-minVal)
		if next != *value {
			*value = next
			changed = true
		}
	}
	t := float32(0)
	if maxVal > minVal {
		t = max(0, min(1, (*value-minVal)/(maxVal-minVal)))
	}
	dl := imgui.WindowDrawList()
	trackH := 3 * s
	midY := pos.Y + hitH*0.5
	trackMin := imgui.Vec2{X: pos.X, Y: midY - trackH*0.5}
	trackMax := imgui.Vec2{X: pos.X + width, Y: midY + trackH*0.5}
	dl.AddRectFilledV(trackMin, trackMax, themeU32(themeColSliderTrack, 1), trackH*0.5, 0)
	fillX := pos.X + width*t
	if fillX > pos.X {
		dl.AddRectFilledV(trackMin, imgui.Vec2{X: fillX, Y: trackMax.Y}, themeU32(themeColTextMuted, 1), trackH*0.5, 0)
	}
	if markFraction > 0 && markFraction < 1 {
		mx := float32(math.Round(float64(pos.X + width*markFraction)))
		dl.AddRectFilled(imgui.Vec2{X: mx, Y: midY - 4.5*s}, imgui.Vec2{X: mx + 1, Y: midY + 4.5*s}, themeU32(themeColTextFaint, 1))
	}
	knobCol := themeU32(themeColText, 1)
	if hovered || active {
		knobCol = 0xffffffff
	}
	dl.AddCircleFilledV(imgui.Vec2{X: fillX, Y: midY}, knobDia*0.5, knobCol, 18)
	return changed
}

// drawSegmentedTwo renders a two-option segmented control (e.g. Edited | Original).
func drawSegmentedTwo(idA, labelA, idB, labelB string, secondActive bool) (clicked int) {
	s := uiScale()
	pushThemeFont(themeFontSmall, 11)
	defer popThemeFont()
	padX := 8 * s
	h := 22 * s
	padOuter := 2 * s
	gap := 2 * s
	wA := imgui.CalcTextSize(labelA).X + padX*2
	wB := imgui.CalcTextSize(labelB).X + padX*2
	totalW := wA + wB + padOuter*2 + gap
	totalH := h + padOuter*2
	pos := imgui.CursorScreenPos()
	dl := imgui.WindowDrawList()
	dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + totalW, Y: pos.Y + totalH}, themeU32(themeColField, 1), 3*s, 0)

	clicked = -1
	drawOption := func(x, w float32, id, label string, active bool, idx int) {
		optMin := imgui.Vec2{X: x, Y: pos.Y + padOuter}
		optMax := imgui.Vec2{X: x + w, Y: pos.Y + padOuter + h}
		imgui.SetCursorScreenPos(optMin)
		if imgui.InvisibleButton(id, imgui.Vec2{X: w, Y: h}) {
			clicked = idx
		}
		hov := imgui.IsItemHovered()
		if active {
			dl.AddRectFilledV(optMin, optMax, themeU32(themeColButton, 1), 2*s, 0)
		} else if hov {
			dl.AddRectFilledV(optMin, optMax, themeU32(themeColButtonHover, 0.55), 2*s, 0)
		}
		col := themeU32(themeColTextMuted, 1)
		if active || hov {
			col = themeU32(themeColText, 1)
		}
		ts := imgui.CalcTextSize(label)
		dl.AddTextVec2(imgui.Vec2{X: optMin.X + (w-ts.X)*0.5, Y: optMin.Y + (h-ts.Y)*0.5}, col, label)
	}
	drawOption(pos.X+padOuter, wA, idA, labelA, !secondActive, 0)
	drawOption(pos.X+padOuter+wA+gap, wB, idB, labelB, secondActive, 1)
	imgui.SetCursorScreenPos(imgui.Vec2{X: pos.X, Y: pos.Y})
	imgui.Dummy(imgui.Vec2{X: totalW, Y: totalH})
	return clicked
}

// drawTransparentButton renders a borderless flat button (used in top bar, transport, timeline).
func drawTransparentButton(id, label string, size imgui.Vec2, textCol uint32, activeBg bool) bool {
	s := uiScale()
	pos := imgui.CursorScreenPos()
	if size.X <= 0 {
		size.X = imgui.CalcTextSize(label).X + 16*s
	}
	if size.Y <= 0 {
		size.Y = 26 * s
	}
	pressed := imgui.InvisibleButton(id, size)
	hov := imgui.IsItemHovered()
	held := imgui.IsItemActive()
	dl := imgui.WindowDrawList()
	if held {
		dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + size.X, Y: pos.Y + size.Y}, themeU32(themeColButtonActive, 1), 3*s, 0)
	} else if hov || activeBg {
		dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + size.X, Y: pos.Y + size.Y}, themeU32(themeColField, 1), 3*s, 0)
	}
	col := textCol
	if hov && textCol == themeU32(themeColTextMuted, 1) {
		col = themeU32(themeColText, 1)
	}
	ts := imgui.CalcTextSize(label)
	dl.AddTextVec2(imgui.Vec2{X: pos.X + (size.X-ts.X)*0.5, Y: pos.Y + (size.Y-ts.Y)*0.5}, col, label)
	return pressed
}

// drawOutlinedButton renders a full-width outlined button (transparent fill, 1 px #2E3130 border).
func drawOutlinedButton(id, label string, width float32) bool {
	s := uiScale()
	if width <= 0 {
		width = max(1, imgui.ContentRegionAvail().X)
	}
	h := 28 * s
	pos := imgui.CursorScreenPos()
	pressed := imgui.InvisibleButton(id, imgui.Vec2{X: width, Y: h})
	hov := imgui.IsItemHovered()
	held := imgui.IsItemActive()
	dl := imgui.WindowDrawList()
	pMax := imgui.Vec2{X: pos.X + width, Y: pos.Y + h}
	if held {
		dl.AddRectFilledV(pos, pMax, themeU32(themeColButtonActive, 1), 3*s, 0)
	} else if hov {
		dl.AddRectFilledV(pos, pMax, themeU32(themeColField, 1), 3*s, 0)
	}
	dl.AddRectV(pos, pMax, themeU32(themeColOutline, 1), 3*s, 1, 0)
	ts := imgui.CalcTextSize(label)
	dl.AddTextVec2(imgui.Vec2{X: pos.X + (width-ts.X)*0.5, Y: pos.Y + (h-ts.Y)*0.5}, themeU32(themeColText, 1), label)
	return pressed
}

// drawWhitePlayButton shows play when stopped; while playing it shows stop when stopping
// returns to the start point, otherwise pause.
func drawWhitePlayButton(id string, playing, stop bool) bool {
	s := uiScale()
	w, h := 40*s, 32*s
	pos := imgui.CursorScreenPos()
	pressed := imgui.InvisibleButton(id, imgui.Vec2{X: w, Y: h})
	hov := imgui.IsItemHovered()
	held := imgui.IsItemActive()
	dl := imgui.WindowDrawList()
	bg := themeU32(themeColPlayBg, 1)
	if held {
		bg = themeU32(0xD4D8D6, 1)
	} else if hov {
		bg = 0xffffffff
	}
	dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + w, Y: pos.Y + h}, bg, 3*s, 0)
	fg := themeU32(themeColPlayFg, 1)
	cx, cy := pos.X+w*0.5, pos.Y+h*0.5
	if playing && stop {
		half := 5 * s
		dl.AddRectFilledV(imgui.Vec2{X: cx - half, Y: cy - half}, imgui.Vec2{X: cx + half, Y: cy + half}, fg, 1*s, 0)
	} else if playing {
		bw, bh, gap := 3*s, 11*s, 3*s
		dl.AddRectFilled(imgui.Vec2{X: cx - gap*0.5 - bw, Y: cy - bh*0.5}, imgui.Vec2{X: cx - gap*0.5, Y: cy + bh*0.5}, fg)
		dl.AddRectFilled(imgui.Vec2{X: cx + gap*0.5, Y: cy - bh*0.5}, imgui.Vec2{X: cx + gap*0.5 + bw, Y: cy + bh*0.5}, fg)
	} else {
		dl.AddTriangleFilled(
			imgui.Vec2{X: cx - 4.5*s, Y: cy - 6*s},
			imgui.Vec2{X: cx + 6.5*s, Y: cy},
			imgui.Vec2{X: cx - 4.5*s, Y: cy + 6*s},
			fg,
		)
	}
	return pressed
}

func drawTransportIconButton(id string, kind int, col uint32) bool {
	s := uiScale()
	w, h := 28*s, 28*s
	pos := imgui.CursorScreenPos()
	pressed := imgui.InvisibleButton(id, imgui.Vec2{X: w, Y: h})
	hov := imgui.IsItemHovered()
	held := imgui.IsItemActive()
	dl := imgui.WindowDrawList()
	if held {
		dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + w, Y: pos.Y + h}, themeU32(themeColButtonActive, 1), 3*s, 0)
	} else if hov {
		dl.AddRectFilledV(pos, imgui.Vec2{X: pos.X + w, Y: pos.Y + h}, themeU32(themeColField, 1), 3*s, 0)
		col = themeU32(themeColText, 1)
	}
	cx, cy := pos.X+w*0.5, pos.Y+h*0.5
	switch kind {
	case 0: // Start |<
		dl.AddRectFilled(imgui.Vec2{X: cx - 5.5*s, Y: cy - 5*s}, imgui.Vec2{X: cx - 4*s, Y: cy + 5*s}, col)
		dl.AddTriangleFilled(imgui.Vec2{X: cx + 5.5*s, Y: cy - 5*s}, imgui.Vec2{X: cx + 5.5*s, Y: cy + 5*s}, imgui.Vec2{X: cx - 3*s, Y: cy}, col)
	case 1: // Prev frame <|
		dl.AddRectFilled(imgui.Vec2{X: cx - 5*s, Y: cy - 5*s}, imgui.Vec2{X: cx - 3.5*s, Y: cy + 5*s}, col)
		dl.AddTriangleFilled(imgui.Vec2{X: cx + 4.5*s, Y: cy - 4.5*s}, imgui.Vec2{X: cx + 4.5*s, Y: cy + 4.5*s}, imgui.Vec2{X: cx - 2.5*s, Y: cy}, col)
	case 2: // Next frame |>
		dl.AddTriangleFilled(imgui.Vec2{X: cx - 4.5*s, Y: cy - 4.5*s}, imgui.Vec2{X: cx - 4.5*s, Y: cy + 4.5*s}, imgui.Vec2{X: cx + 2.5*s, Y: cy}, col)
		dl.AddRectFilled(imgui.Vec2{X: cx + 3.5*s, Y: cy - 5*s}, imgui.Vec2{X: cx + 5*s, Y: cy + 5*s}, col)
	case 3: // End >|
		dl.AddTriangleFilled(imgui.Vec2{X: cx - 5.5*s, Y: cy - 5*s}, imgui.Vec2{X: cx - 5.5*s, Y: cy + 5*s}, imgui.Vec2{X: cx + 3*s, Y: cy}, col)
		dl.AddRectFilled(imgui.Vec2{X: cx + 4*s, Y: cy - 5*s}, imgui.Vec2{X: cx + 5.5*s, Y: cy + 5*s}, col)
	}
	return pressed
}

// drawWindowCaptionButton draws native-style Windows 11 Minimize/Maximize/Close glyphs in the 38 px top bar.
func drawWindowCaptionButton(id string, kind int, w, h float32) bool {
	s := dpiScale()
	pos := imgui.CursorScreenPos()
	pressed := imgui.InvisibleButton(id, imgui.Vec2{X: w, Y: h})
	hov := imgui.IsItemHovered()
	held := imgui.IsItemActive()
	dl := imgui.WindowDrawList()
	fg := themeU32(themeColTextMuted, 1)
	if hov || held {
		bg := themeU32(themeColButtonHover, 1)
		if held {
			bg = themeU32(themeColButtonActive, 1)
		}
		if kind == 2 {
			bg = themeU32(0xC42B1C, 1)
			if held {
				bg = themeU32(0xA62317, 1)
			}
		}
		dl.AddRectFilled(pos, imgui.Vec2{X: pos.X + w, Y: pos.Y + h}, bg)
		fg = themeU32(themeColText, 1)
	}
	cx, cy := float32(math.Round(float64(pos.X+w*0.5))), float32(math.Round(float64(pos.Y+h*0.5)))
	r := 4.5 * s
	switch kind {
	case 0: // Minimize —
		dl.AddLineArgs(imgui.Vec2{X: cx - r, Y: cy}, imgui.Vec2{X: cx + r, Y: cy}, fg, 1)
	case 1: // Maximize / Restore □
		if hostWindowIsMaximized() {
			dl.AddRectV(imgui.Vec2{X: cx - r + 1.5*s, Y: cy - r}, imgui.Vec2{X: cx + r, Y: cy + r - 1.5*s}, fg, 0, 1, 0)
			dl.AddRectFilled(imgui.Vec2{X: cx - r, Y: cy - r + 1.5*s}, imgui.Vec2{X: cx + r - 1.5*s, Y: cy + r}, themeU32(themeColBg, 1))
			dl.AddRectV(imgui.Vec2{X: cx - r, Y: cy - r + 1.5*s}, imgui.Vec2{X: cx + r - 1.5*s, Y: cy + r}, fg, 0, 1, 0)
		} else {
			dl.AddRectV(imgui.Vec2{X: cx - r, Y: cy - r}, imgui.Vec2{X: cx + r, Y: cy + r}, fg, 0, 1, 0)
		}
	case 2: // Close ×
		dl.AddLineArgs(imgui.Vec2{X: cx - r, Y: cy - r}, imgui.Vec2{X: cx + r, Y: cy + r}, fg, 1.1)
		dl.AddLineArgs(imgui.Vec2{X: cx + r, Y: cy - r}, imgui.Vec2{X: cx - r, Y: cy + r}, fg, 1.1)
	}
	return pressed
}

// drawPanelHeaderBar renders a 32 px top header bar with a 1 px #232625 bottom border.
func drawPanelHeaderBar(height float32) (minPos, maxPos imgui.Vec2) {
	pos := imgui.CursorScreenPos()
	w := max(1, imgui.ContentRegionAvail().X)
	minPos = pos
	maxPos = imgui.Vec2{X: pos.X + w, Y: pos.Y + height}
	dl := imgui.WindowDrawList()
	dl.AddRectFilled(minPos, maxPos, themeU32(themeColBg, 1))
	dl.AddLine(imgui.Vec2{X: minPos.X, Y: maxPos.Y - 1}, imgui.Vec2{X: maxPos.X, Y: maxPos.Y - 1}, themeU32(themeColLine, 1))
	return minPos, maxPos
}

// drawModalHeaderBar renders a 40 px modal header bar with a bold title, optional muted subtitle,
// bottom 1 px border, and right-aligned close button.
func drawModalHeaderBar(title, subtitle string, closeID string, onClose func()) (minPos, maxPos imgui.Vec2) {
	s := uiScale()
	h := 40 * s
	minPos, maxPos = drawPanelHeaderBar(h)
	dl := imgui.WindowDrawList()

	x := minPos.X + 16*s
	pushThemeFont(themeFontUIBold, 14)
	titleSz := imgui.CalcTextSize(title)
	dl.AddTextVec2(imgui.Vec2{X: x, Y: minPos.Y + (h-titleSz.Y)*0.5}, themeU32(themeColText, 1), title)
	popThemeFont()
	x += titleSz.X + 10*s

	closeW := 28 * s
	closeBtnMin := imgui.Vec2{X: maxPos.X - 10*s - closeW, Y: minPos.Y + (h-closeW)*0.5}

	if subtitle != "" && closeBtnMin.X-10*s > x+12*s {
		pushThemeFont(themeFontUI, 12)
		subSz := imgui.CalcTextSize(subtitle)
		dl.PushClipRectV(imgui.Vec2{X: x, Y: minPos.Y}, imgui.Vec2{X: closeBtnMin.X - 10*s, Y: maxPos.Y}, true)
		dl.AddTextVec2(imgui.Vec2{X: x, Y: minPos.Y + (h-subSz.Y)*0.5}, themeU32(themeColTextDim, 1), subtitle)
		dl.PopClipRect()
		popThemeFont()
	}

	if onClose != nil {
		imgui.SetCursorScreenPos(closeBtnMin)
		if imgui.InvisibleButton(closeID, imgui.Vec2{X: closeW, Y: closeW}) {
			onClose()
		}
		hov := imgui.IsItemHovered()
		held := imgui.IsItemActive()
		fg := themeU32(themeColTextMuted, 1)
		if held {
			dl.AddRectFilledV(closeBtnMin, imgui.Vec2{X: closeBtnMin.X + closeW, Y: closeBtnMin.Y + closeW}, themeU32(themeColButtonActive, 1), 3*s, 0)
			fg = themeU32(themeColText, 1)
		} else if hov {
			dl.AddRectFilledV(closeBtnMin, imgui.Vec2{X: closeBtnMin.X + closeW, Y: closeBtnMin.Y + closeW}, themeU32(themeColField, 1), 3*s, 0)
			fg = themeU32(themeColText, 1)
		}
		cx := float32(math.Round(float64(closeBtnMin.X + closeW*0.5)))
		cy := float32(math.Round(float64(closeBtnMin.Y + closeW*0.5)))
		r := 4.5 * s
		dl.AddLineArgs(imgui.Vec2{X: cx - r, Y: cy - r}, imgui.Vec2{X: cx + r, Y: cy + r}, fg, 1.2)
		dl.AddLineArgs(imgui.Vec2{X: cx + r, Y: cy - r}, imgui.Vec2{X: cx - r, Y: cy + r}, fg, 1.2)
	}
	imgui.SetCursorScreenPos(imgui.Vec2{X: minPos.X, Y: maxPos.Y})
	return minPos, maxPos
}

// drawSectionLabel renders an uppercase 11 px muted section title matching the Inspector style.
func drawSectionLabel(label string) {
	pushThemeFont(themeFontSmall, 11)
	imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
	imgui.TextUnformatted(label)
	imgui.PopStyleColor()
	popThemeFont()
}

// drawMutedWrapped renders wrapped secondary helper text in muted neutral color without horizontal clipping.
func drawMutedWrapped(text string) {
	pushThemeFont(themeFontSmall, 11)
	imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
	imgui.TextWrapped(text)
	imgui.PopStyleColor()
	popThemeFont()
}

// drawRadioCard renders a clickable option card with a circular radio indicator.
// When blocked is true, it renders at 55% opacity with the one-line reason below without forcing a mode switch.
func drawRadioCard(id, title, subtitle string, selected, blocked bool, blockReason string) bool {
	s := uiScale()
	w := max(1, imgui.ContentRegionAvail().X)
	padX, padY := 11*s, 9*s
	radioR := 5.5 * s
	textLeft := padX + radioR*2 + 9*s
	wrapW := max(24*s, w-textLeft-padX)

	pushThemeFont(themeFontUIBold, 13)
	titleH := imgui.CalcTextSizeV(title, false, wrapW).Y
	popThemeFont()

	var subH, reasonH float32
	if subtitle != "" {
		pushThemeFont(themeFontSmall, 11)
		subH = imgui.CalcTextSizeV(subtitle, false, wrapW).Y
		popThemeFont()
	}
	if blocked && blockReason != "" {
		pushThemeFont(themeFontSmall, 11)
		reasonH = imgui.CalcTextSizeV(blockReason, false, wrapW).Y
		popThemeFont()
	}

	h := padY*2 + titleH
	if subH > 0 {
		h += 3*s + subH
	}
	if reasonH > 0 {
		h += 4*s + reasonH
	}

	pos := imgui.CursorScreenPos()
	pMax := imgui.Vec2{X: pos.X + w, Y: pos.Y + h}
	pressed := imgui.InvisibleButton(id, imgui.Vec2{X: w, Y: h})
	hov := imgui.IsItemHovered()

	alpha := float32(1)
	if blocked {
		alpha = 0.55
	}
	dl := imgui.WindowDrawList()
	bg := themeU32(themeColCardBg, alpha)
	border := themeU32(themeColLine, alpha)
	if selected {
		bg = themeU32(themeColCardSelected, alpha)
		border = themeU32(themeColAccent, alpha)
	} else if hov {
		bg = themeU32(themeColButtonHover, alpha)
		border = themeU32(themeColOutline, alpha)
	}
	dl.AddRectFilledV(pos, pMax, bg, 3*s, 0)
	dl.AddRectV(pos, pMax, border, 3*s, 1, 0)

	// Radio circle aligned with the first line of the title.
	rc := imgui.Vec2{X: pos.X + padX + radioR, Y: pos.Y + padY + titleH*0.5}
	if selected {
		dl.AddCircleV(rc, radioR, themeU32(themeColAccent, alpha), 18, 1.5*s)
		dl.AddCircleFilledV(rc, radioR*0.52, themeU32(themeColAccent, alpha), 14)
	} else {
		dl.AddCircleV(rc, radioR, themeU32(themeColTextDim, alpha), 18, 1.2*s)
	}

	clipRect := imgui.Vec4{X: pos.X, Y: pos.Y, Z: pMax.X, W: pMax.Y}
	dl.PushClipRectV(pos, pMax, true)
	ty := pos.Y + padY
	pushThemeFont(themeFontUIBold, 13)
	dl.AddTextFontPtrV(imgui.CurrentFont(), imgui.FontSize(), imgui.Vec2{X: pos.X + textLeft, Y: ty}, themeU32(themeColText, alpha), title, wrapW, &clipRect)
	popThemeFont()
	ty += titleH

	if subH > 0 {
		ty += 3 * s
		pushThemeFont(themeFontSmall, 11)
		dl.AddTextFontPtrV(imgui.CurrentFont(), imgui.FontSize(), imgui.Vec2{X: pos.X + textLeft, Y: ty}, themeU32(themeColTextMuted, alpha), subtitle, wrapW, &clipRect)
		popThemeFont()
		ty += subH
	}
	if reasonH > 0 {
		ty += 4 * s
		pushThemeFont(themeFontSmall, 11)
		dl.AddTextFontPtrV(imgui.CurrentFont(), imgui.FontSize(), imgui.Vec2{X: pos.X + textLeft, Y: ty}, themeU32(themeColWarn, 0.92), blockReason, wrapW, &clipRect)
		popThemeFont()
	}
	dl.PopClipRect()
	return pressed
}

// drawPillRow returns the clicked index, or -1 if unchanged.
func drawPillRow(idPrefix string, options []string, active int) int {
	s := uiScale()
	h := 24 * s
	padX := 10 * s
	gap := 5 * s
	avail := max(1, imgui.ContentRegionAvail().X)
	startX := imgui.CursorScreenPos().X
	curX := startX
	curY := imgui.CursorScreenPos().Y
	dl := imgui.WindowDrawList()
	clicked := -1

	pushThemeFont(themeFontSmall, 11)
	defer popThemeFont()

	for i, label := range options {
		ts := imgui.CalcTextSize(label)
		w := ts.X + padX*2
		if i > 0 && curX-startX+w > avail {
			curX = startX
			curY += h + gap
		}
		pMin := imgui.Vec2{X: curX, Y: curY}
		pMax := imgui.Vec2{X: curX + w, Y: curY + h}
		imgui.SetCursorScreenPos(pMin)
		imgui.PushIDInt(int32(i))
		if imgui.InvisibleButton(idPrefix, imgui.Vec2{X: w, Y: h}) {
			clicked = i
		}
		imgui.PopID()
		hov := imgui.IsItemHovered()
		held := imgui.IsItemActive()
		isActive := i == active

		bg := themeU32(themeColField, 1)
		border := themeU32(themeColLine, 1)
		fg := themeU32(themeColTextMuted, 1)
		if isActive {
			bg = themeU32(themeColCardSelected, 1)
			border = themeU32(themeColAccent, 1)
			fg = themeU32(themeColText, 1)
		} else if held {
			bg = themeU32(themeColButtonActive, 1)
			fg = themeU32(themeColText, 1)
		} else if hov {
			bg = themeU32(themeColButtonHover, 1)
			border = themeU32(themeColOutline, 1)
			fg = themeU32(themeColText, 1)
		}
		dl.AddRectFilledV(pMin, pMax, bg, 3*s, 0)
		dl.AddRectV(pMin, pMax, border, 3*s, 1, 0)
		dl.AddTextVec2(imgui.Vec2{X: pMin.X + (w-ts.X)*0.5, Y: pMin.Y + (h-ts.Y)*0.5}, fg, label)
		curX += w + gap
	}
	imgui.SetCursorScreenPos(imgui.Vec2{X: startX, Y: curY + h})
	imgui.Dummy(imgui.Vec2{X: 0, Y: 0})
	return clicked
}

// drawNoticeCard draws a slim neutral card with a 2 px colored left accent strip for warnings,
// errors, or inline status notes.
func drawNoticeCard(text string, accentRGB uint32) {
	if text == "" {
		return
	}
	s := uiScale()
	w := max(1, imgui.ContentRegionAvail().X)
	padX, padY := 10*s, 7*s
	wrapW := max(24*s, w-padX*2-4*s)

	pushThemeFont(themeFontSmall, 11)
	defer popThemeFont()
	ts := imgui.CalcTextSizeV(text, false, wrapW)
	h := ts.Y + padY*2
	pos := imgui.CursorScreenPos()
	pMax := imgui.Vec2{X: pos.X + w, Y: pos.Y + h}
	dl := imgui.WindowDrawList()
	dl.AddRectFilledV(pos, pMax, themeU32(themeColCardBg, 1), 3*s, 0)
	dl.AddRectV(pos, pMax, themeU32(accentRGB, 0.45), 3*s, 1, 0)
	dl.AddRectFilled(imgui.Vec2{X: pos.X, Y: pos.Y + 1}, imgui.Vec2{X: pos.X + 2.5*s, Y: pMax.Y - 1}, themeU32(accentRGB, 1))
	textCol := themeU32(themeColText, 1)
	if accentRGB == themeColWarn {
		textCol = themeU32(themeColWarn, 1)
	}
	clipRect := imgui.Vec4{X: pos.X, Y: pos.Y, Z: pMax.X, W: pMax.Y}
	dl.AddTextFontPtrV(imgui.CurrentFont(), imgui.FontSize(), imgui.Vec2{X: pos.X + padX + 2*s, Y: pos.Y + padY}, textCol, text, wrapW, &clipRect)
	imgui.Dummy(imgui.Vec2{X: w, Y: h})
}

// drawStatusDot renders a smooth filled status dot (typically 8 px diameter).
func drawStatusDot(dl *imgui.DrawList, cx, cy, radius float32, col uint32) {
	dl.AddCircleFilledV(imgui.Vec2{X: cx, Y: cy}, radius, col, 16)
}

func drawThemedProgressBar(fraction, height float32, label string) {
	s := uiScale()
	if height <= 0 {
		height = 6 * s
	}
	w := max(1, imgui.ContentRegionAvail().X)
	frac := max(0, min(1, fraction))
	pos := imgui.CursorScreenPos()
	dl := imgui.WindowDrawList()
	barW := w
	var labelSz imgui.Vec2
	if label != "" {
		pushThemeFont(themeFontMono, 11)
		labelSz = imgui.CalcTextSize(label)
		popThemeFont()
		barW = max(24*s, w-labelSz.X-8*s)
	}
	rowH := max(height, labelSz.Y)
	barY := pos.Y + (rowH-height)*0.5
	dl.AddRectFilledV(imgui.Vec2{X: pos.X, Y: barY}, imgui.Vec2{X: pos.X + barW, Y: barY + height}, themeU32(themeColSliderTrack, 1), height*0.5, 0)
	if frac > 0 {
		fillW := max(height, barW*frac)
		dl.AddRectFilledV(imgui.Vec2{X: pos.X, Y: barY}, imgui.Vec2{X: pos.X + min(barW, fillW), Y: barY + height}, themeU32(themeColAccent, 1), height*0.5, 0)
	}
	if label != "" {
		pushThemeFont(themeFontMono, 11)
		dl.AddTextVec2(imgui.Vec2{X: pos.X + barW + 8*s, Y: pos.Y + (rowH-labelSz.Y)*0.5}, themeU32(themeColTextMuted, 1), label)
		popThemeFont()
	}
	imgui.Dummy(imgui.Vec2{X: w, Y: rowH})
}

func prepareModalPopup(width float32) {
	s := uiScale()
	vp := imgui.MainViewport()
	work := vp.WorkSize()
	origin := vp.WorkPos()
	clampedW := min(work.X*0.92, max(240*s, width))
	imgui.SetNextWindowSizeV(imgui.Vec2{X: clampedW, Y: 0}, imgui.CondAlways)
	imgui.SetNextWindowPosV(imgui.Vec2{X: origin.X + work.X*0.5, Y: origin.Y + work.Y*0.5}, imgui.CondAppearing, imgui.Vec2{X: 0.5, Y: 0.5})
}

func pushModalDialogStyle() {
	s := uiScale()
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 16 * s, Y: 14 * s})
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, 0)
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 1)
	imgui.PushStyleColorVec4(imgui.ColPopupBg, themeVec4(themeColBg, 1))
	imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColOutline, 1))
}

func popModalDialogStyle() {
	imgui.PopStyleColorV(2)
	imgui.PopStyleVarV(3)
}

// openPathInExplorer reveals a file in Windows File Explorer without blocking the UI thread.
func openPathInExplorer(path string) {
	if path == "" {
		return
	}
	clean := filepath.Clean(path)
	_ = exec.Command("explorer.exe", "/select,"+clean).Start()
}
