package desktop

import (
	"math"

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
)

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

func drawWhitePlayButton(id string, playing bool) bool {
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
	if playing {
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
