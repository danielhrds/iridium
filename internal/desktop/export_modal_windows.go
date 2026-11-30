package desktop

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

func (v *Preview) drawExportWindow(viewport *imgui.Viewport) {
	l := &v.layout
	s := uiScale()
	work := viewport.WorkSize()
	origin := viewport.WorkPos()
	winW := min(work.X*0.94, 1180*s)
	winH := min(work.Y*0.90, 720*s)
	imgui.SetNextWindowSizeConstraints(imgui.Vec2{X: min(work.X, 420*s), Y: min(work.Y, 320*s)}, work)
	imgui.SetNextWindowSizeV(imgui.Vec2{X: winW, Y: winH}, imgui.CondAppearing)
	imgui.SetNextWindowPosV(imgui.Vec2{X: origin.X + work.X*0.5, Y: origin.Y + work.Y*0.5}, imgui.CondAppearing, imgui.Vec2{X: 0.5, Y: 0.5})
	if l.focusExport {
		imgui.SetNextWindowFocus()
		l.focusExport = false
	}

	flags := imgui.WindowFlagsNoDocking | imgui.WindowFlagsNoTitleBar | imgui.WindowFlagsNoCollapse |
		imgui.WindowFlagsNoScrollbar | imgui.WindowFlagsNoScrollWithMouse
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, 0)
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 1)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, themeVec4(themeColBg, 1))
	imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColOutline, 1))
	open := imgui.BeginV(winExportID, &l.showExport, flags)
	imgui.PopStyleColorV(2)
	imgui.PopStyleVarV(3)

	if open {
		winFocused := imgui.IsWindowFocusedV(imgui.FocusedFlagsRootAndChildWindows)
		if winFocused && !v.exportBusy() && !imgui.IsPopupOpenStrV("", imgui.PopupFlagsAnyPopup) &&
			!imgui.CurrentIO().WantTextInput() && imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
			l.showExport = false
			l.exportAutoSave = false
		}

		subtitle := "No media loaded"
		if src := v.Source(); src.Path != "" {
			subtitle = filepath.Base(src.Path)
		}
		drawModalHeaderBar("Export", subtitle, "###export_modal_close", func() {
			if !v.exportBusy() {
				l.showExport = false
				l.exportAutoSave = false
			}
		})

		avail := imgui.ContentRegionAvail()
		v.drawExportModalBody(avail)
	}
	imgui.End()
	if !l.showExport {
		l.exportAutoSave = false
	}
}

func (v *Preview) exportScopeIsAll() bool {
	if v.segments.list.WholeSource() || v.segments.list.Len() == 0 {
		return true
	}
	if v.segments.selected < 0 || v.segments.selected >= v.segments.list.Len() {
		return true
	}
	return !v.layout.exportScopeSingle
}

func (v *Preview) losslessCopyBlocked(scopeAll bool) (bool, string) {
	if v.imageEditsActive() {
		return true, "Video has crop, rotate, or flip"
	}
	if v.copyBlockedByAudioEdits(scopeAll) {
		return true, "Audio edits, mixing, or imported audio"
	}
	return false, ""
}

func (v *Preview) hybridModeBlocked() (bool, string) {
	if v.imageEditsActive() {
		return true, "Video has crop, rotate, or flip"
	}
	e := &v.encoding
	if e.fps != 0 || e.limitSize || !e.profile.Resolution.Source() {
		return true, "Requires Source FPS, resolution, and no size limit"
	}
	return false, ""
}

func (v *Preview) prepareCopyForScope(scopeAll bool) {
	wholeVideo := v.segments.list.WholeSource()
	if wholeVideo {
		v.prepareCopy(false)
		return
	}
	if scopeAll && v.segments.list.Len() >= 2 {
		v.prepareCopy(true)
		return
	}
	if scopeAll && v.segments.list.Len() == 1 && v.segments.selected != 0 {
		v.segments.selected = 0
	}
	v.prepareCopy(false)
}

func (v *Preview) copyMatchesScope(scopeAll bool) bool {
	wholeVideo := v.segments.list.WholeSource()
	if wholeVideo {
		return !v.trim.all
	}
	if scopeAll && v.segments.list.Len() >= 2 {
		return v.trim.all
	}
	if scopeAll && v.segments.list.Len() == 1 {
		return !v.trim.all && v.trim.selected == 0
	}
	return !v.trim.all && v.trim.selected == v.segments.selected
}

func (v *Preview) updateExportAutoSave(scopeAll bool) {
	l := &v.layout
	if !l.exportAutoSave {
		return
	}
	if v.picker != nil || v.wantDialog || v.queueActive() {
		return
	}
	if v.encoding.mode == domain.StreamCopy {
		if v.trim.worker == nil {
			l.exportAutoSave = false
			return
		}
		s := v.trim.worker.Snapshot()
		if s.Busy {
			return
		}
		l.exportAutoSave = false
		if s.Error == "" && !s.Cancelled && s.Ready() && !s.Adjusted() && v.copyMatchesScope(scopeAll) {
			v.requestTrimSave()
		}
		return
	}
	if v.encoding.worker == nil {
		l.exportAutoSave = false
		return
	}
	s := v.encoding.worker.Snapshot()
	if s.Busy {
		return
	}
	l.exportAutoSave = false
	if s.Error == "" && !s.Cancelled && s.Plan != nil && v.encoding.all == scopeAll && v.encodeSelectionError(scopeAll) == nil {
		v.requestEncodeSave()
	}
}

func (v *Preview) drawExportModalBody(avail imgui.Vec2) {
	v.syncCutAnalysis()
	v.syncTrim()
	v.syncEncode()
	v.encoding.initialize()
	if v.encoding.mode == "" {
		v.encoding.mode = domain.StreamCopy
	}
	if v.cuts.format == "" {
		v.cuts.format = domain.MP4
	}
	scopeAll := v.exportScopeIsAll()
	v.updateExportAutoSave(scopeAll)
	focused := windowFocused() && v.picker == nil && !v.wantDialog && v.destination.conflict == nil

	s := uiScale()
	if avail.X < 680*s {
		// Compact single-column fallback for very narrow viewports or small test windows.
		imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 12 * s, Y: 10 * s})
		if imgui.BeginChildStrV("##export_compact_scroll", avail, imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
			v.drawExportModeColumn(focused, scopeAll)
			imgui.Spacing()
			imgui.Separator()
			imgui.Spacing()
			v.drawExportOptionsColumn(focused, scopeAll)
			imgui.Spacing()
			imgui.Separator()
			imgui.Spacing()
			v.drawExportSummaryColumn(focused, scopeAll)
		}
		imgui.EndChild()
		imgui.PopStyleVar()
		v.drawProfileNameDialog()
		return
	}

	leftW := min(248*s, avail.X*0.24)
	rightW := min(304*s, avail.X*0.29)
	midW := max(160*s, avail.X-leftW-rightW)
	h := max(1, avail.Y)
	startPos := imgui.CursorScreenPos()
	dl := imgui.WindowDrawList()

	// Column 1: Mode, Scope, Container.
	imgui.SetCursorScreenPos(startPos)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 14 * s, Y: 14 * s})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColBg, 1))
	if imgui.BeginChildStrV("##export_col_mode", imgui.Vec2{X: leftW, Y: h}, imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		v.drawExportModeColumn(focused, scopeAll)
	}
	imgui.EndChild()
	imgui.PopStyleColor()
	imgui.PopStyleVar()

	// Column 2: Options (scrollable).
	imgui.SetCursorScreenPos(imgui.Vec2{X: startPos.X + leftW, Y: startPos.Y})
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 18 * s, Y: 14 * s})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColBg, 1))
	if imgui.BeginChildStrV("##export_col_options", imgui.Vec2{X: midW, Y: h}, imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		v.drawExportOptionsColumn(focused, scopeAll)
	}
	imgui.EndChild()
	imgui.PopStyleColor()
	imgui.PopStyleVar()

	// Column 3: Summary & Actions (darker #0E0F0F surface).
	imgui.SetCursorScreenPos(imgui.Vec2{X: startPos.X + leftW + midW, Y: startPos.Y})
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 16 * s, Y: 14 * s})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColSurfaceDark, 1))
	if imgui.BeginChildStrV("##export_col_summary", imgui.Vec2{X: rightW, Y: h}, imgui.ChildFlagsAlwaysUseWindowPadding, imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoScrollWithMouse) {
		v.drawExportSummaryColumn(focused, scopeAll)
	}
	imgui.EndChild()
	imgui.PopStyleColor()
	imgui.PopStyleVar()

	// Crisp 1 px vertical column dividers.
	lineCol := themeU32(themeColLine, 1)
	dl.AddLine(imgui.Vec2{X: startPos.X + leftW, Y: startPos.Y}, imgui.Vec2{X: startPos.X + leftW, Y: startPos.Y + h}, lineCol)
	dl.AddLine(imgui.Vec2{X: startPos.X + leftW + midW, Y: startPos.Y}, imgui.Vec2{X: startPos.X + leftW + midW, Y: startPos.Y + h}, lineCol)

	v.drawProfileNameDialog()
}

func (v *Preview) drawExportModeColumn(focused, scopeAll bool) {
	s := uiScale()
	e := &v.encoding
	disabled := !focused || v.exportBusy()

	drawSectionLabel("MODE")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})

	losslessBlocked, losslessReason := v.losslessCopyBlocked(scopeAll)
	hybridBlocked, hybridReason := v.hybridModeBlocked()

	imgui.BeginDisabledV(disabled)
	if drawRadioCard("###mode_lossless", "Lossless", "Stream copy · instant, no re-encode", e.mode == domain.StreamCopy, losslessBlocked, losslessReason) {
		v.layout.exportAutoSave = false
		v.setExportMode(domain.StreamCopy)
	}
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	if drawRadioCard("###mode_precise", "Precise", "Re-encode · frame-accurate, all filters", e.mode == domain.Reencode, false, "") {
		v.layout.exportAutoSave = false
		v.setExportMode(domain.Reencode)
	}
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	if drawRadioCard("###mode_hybrid", "Hybrid", "Copy video · re-encode audio", e.mode == domain.Hybrid, hybridBlocked, hybridReason) {
		v.layout.exportAutoSave = false
		v.setExportMode(domain.Hybrid)
	}

	imgui.Dummy(imgui.Vec2{Y: 14 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 10 * s})

	drawSectionLabel("SCOPE")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	wholeSource := v.segments.list.WholeSource()
	clipCount := v.segments.list.Len()
	if wholeSource || clipCount == 0 {
		durText := "--:--:--.---"
		if d := v.Source().Metadata.Duration; d != nil && *d > 0 {
			durText = boundaryTimecode(*d)
		}
		drawRadioCard("###scope_whole_video", "Whole video", durText, true, false, "")
	} else {
		wholeSub := fmt.Sprintf("%d clips · %s", clipCount, boundaryTimecode(v.timelineDuration()))
		if clipCount == 1 {
			wholeSub = fmt.Sprintf("1 clip · %s", boundaryTimecode(v.timelineDuration()))
		}
		if drawRadioCard("###scope_whole_edit", "Whole edit", wholeSub, scopeAll, false, "") {
			v.layout.exportScopeSingle = false
		}
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		hasSel := v.segments.selected >= 0 && v.segments.selected < clipCount
		selSub := "Select a clip on the timeline"
		if hasSel {
			a, b := v.segments.list.At(v.segments.selected)
			selSub = fmt.Sprintf("Clip #%d · %s", v.segments.selected+1, boundaryTimecode(b-a))
		}
		imgui.BeginDisabledV(!hasSel)
		if drawRadioCard("###scope_selected_clip", "Selected clip", selSub, !scopeAll && hasSel, !hasSel, "") {
			v.layout.exportScopeSingle = true
		}
		imgui.EndDisabled()
	}

	imgui.Dummy(imgui.Vec2{Y: 14 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 10 * s})

	drawSectionLabel("CONTAINER")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	curFmt := 0
	if v.cuts.format == domain.MKV {
		curFmt = 1
	}
	if pick := drawPillRow("###export_container", []string{"MP4", "MKV"}, curFmt); pick >= 0 {
		target := domain.MP4
		if pick == 1 {
			target = domain.MKV
		}
		if target != v.cuts.format {
			v.layout.exportAutoSave = false
			v.setCutFormat(target)
		}
	}
	imgui.EndDisabled()
}

func (v *Preview) drawExportOptionsColumn(focused, scopeAll bool) {
	switch v.encoding.mode {
	case domain.StreamCopy:
		v.drawExportLosslessOptions(focused, scopeAll)
	case domain.Hybrid:
		v.drawExportHybridOptions(focused)
	default:
		v.drawExportPreciseOptions(focused)
	}
}

func (v *Preview) drawExportPreciseOptions(focused bool) {
	s := uiScale()
	e := &v.encoding
	e.initialize()
	source := v.Source()
	if e.audioGeneration != source.Generation {
		e.excludedAudio = make(map[int]bool)
		e.excludedImportedAudio = nil
		e.audioGeneration = source.Generation
	}

	disabled := !focused || v.exportBusy()
	changed, manual := false, false

	// 1. Video Encoder + Check GPU.
	drawSectionLabel("VIDEO ENCODER")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	v.encoders.sync()
	encState := v.encoders.sync()

	checkLabel := "Check GPU"
	if encState.Running {
		checkLabel = "Checking…"
	} else if encState.Ready {
		checkLabel = "Re-check GPU"
	}
	gpuBtnW := imgui.CalcTextSize(checkLabel).X + 20*s
	comboW := max(100*s, imgui.ContentRegionAvail().X-gpuBtnW-8*s)

	imgui.BeginDisabledV(disabled)
	imgui.SetNextItemWidth(comboW)
	currentEnc := e.profile.Backend() + " / " + e.profile.VideoName()
	if !e.limitSize {
		for _, preset := range amfAV1Presets {
			if preset.matches(e.profile) {
				currentEnc = preset.name
			}
		}
	}
	if imgui.BeginCombo("###export_video_encoder", currentEnc) {
		choices := append([]string(nil), cpuEncoders[:]...)
		for _, encoder := range v.encoders.available {
			if encoder.Hardware {
				choices = append(choices, encoder.Name)
			}
		}
		for _, name := range choices {
			if name == "av1_amf" && !e.limitSize {
				for _, preset := range amfAV1Presets {
					selected := preset.matches(e.profile)
					if imgui.SelectableBoolV(preset.name, selected, 0, imgui.Vec2{}) && !selected {
						e.applyAMFAV1Preset(preset)
						changed = true
					}
					if selected {
						imgui.SetItemDefaultFocus()
					}
				}
				continue
			}
			profile := reencode.Profile{VideoEncoder: name}
			selected := e.profile.VideoEncoder == name
			if imgui.SelectableBoolV(profile.Backend()+" / "+profile.VideoName(), selected, 0, imgui.Vec2{}) && !selected {
				e.selectEncoder(name)
				changed = true
			}
			if selected {
				imgui.SetItemDefaultFocus()
			}
		}
		imgui.EndCombo()
	}
	imgui.EndDisabled()

	imgui.SameLineV(0, 8*s)
	imgui.BeginDisabledV(disabled || encState.Running || v.queueActive())
	if imgui.ButtonV(checkLabel+"###export_check_gpu", imgui.Vec2{X: gpuBtnW, Y: 0}) {
		v.layout.exportGPUOpen = true
		v.checkEncoders(encState.Ready)
	}
	imgui.EndDisabled()

	if e.profile.Hardware() {
		drawMutedWrapped("GPU encodes video; decoding, filters, and audio also use the CPU.")
	} else if len(v.encoders.available) == 0 && !encState.Running {
		drawMutedWrapped("Click Check GPU to detect available hardware encoders (AMF / NVENC).")
	}
	if e.profile.VideoName() == "AV1" {
		imgui.Dummy(imgui.Vec2{Y: 2 * s})
		drawNoticeCard("Some older players do not decode AV1. Choose H.264 for widest compatibility.", themeColWarn)
	}
	if v.layout.exportGPUOpen || encState.Running || encState.Error != "" {
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		v.drawExportGPUSupportCard(focused)
	}

	imgui.Dummy(imgui.Vec2{Y: 12 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 10 * s})

	// 2. Rate Control & Quality.
	imgui.BeginDisabledV(disabled)
	drawSectionLabel("QUALITY & RATE CONTROL")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	qualityLabel := "Quality (CRF)"
	if e.profile.Hardware() {
		qualityLabel = "Constant QP"
	}
	rcIdx := 0
	if e.limitSize {
		rcIdx = 2
	} else if e.profile.RateControl == reencode.AverageBitrate {
		rcIdx = 1
	}
	if pick := drawPillRow("###export_rc", []string{qualityLabel, "Average bitrate", "Max file size"}, rcIdx); pick >= 0 && pick != rcIdx {
		switch pick {
		case 0:
			e.setRateControl(false, reencode.Quality)
		case 1:
			e.setRateControl(false, reencode.AverageBitrate)
		case 2:
			e.setRateControl(true, reencode.Quality)
		}
		changed, manual = true, true
	}
	imgui.Dummy(imgui.Vec2{Y: 8 * s})

	if !e.limitSize && !e.profile.Hardware() {
		presets := reencode.BuiltinProfiles()
		curName := "Manual"
		if e.preset >= 0 && e.preset < len(presets) {
			curName = presets[e.preset].Name
		}
		names := []string{"Manual"}
		for _, preset := range presets {
			names = append(names, preset.Name)
		}
		if selected, ok := choice("Preset", curName, names); ok {
			e.preset = -1
			e.profile.Name = "Custom"
			for n, preset := range presets {
				if preset.Name == selected {
					e.preset = n
					e.profile.CRF = preset.CRF
					e.profile.Speed = preset.Speed
					e.profile.AudioKbps = preset.AudioKbps
					e.profile.RateControl = reencode.Quality
					e.profile.Name = preset.Name
				}
			}
			changed = true
		}
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}

	if e.limitSize {
		if e.profile.Hardware() {
			drawNoticeCard("Max file size uses verified two-pass CPU encoding. GPU encoders do not enforce a hard size cap.", themeColWarn)
			imgui.Dummy(imgui.Vec2{Y: 4 * s})
			if name, ok := e.profile.SizeLimitEncoder(); ok {
				if imgui.Button("Switch to CPU / " + e.profile.VideoName() + "###size_limit_cpu") {
					e.selectEncoder(name)
					changed, manual = true, true
				}
			} else {
				for _, name := range cpuEncoders {
					p := reencode.Profile{VideoEncoder: name}
					if imgui.Button("Use CPU / " + p.VideoName() + "###size_limit_" + name) {
						e.selectEncoder(name)
						changed, manual = true, true
					}
					imgui.SameLine()
				}
				imgui.NewLine()
			}
			imgui.Dummy(imgui.Vec2{Y: 6 * s})
		}
		sizePresets := []int{20, 50, 200, 500}
		sizeLabels := []string{"20 MB", "50 MB", "200 MB", "500 MB", "Custom"}
		sizeIdx := 4
		if !e.customSizeLimit {
			for i, mb := range sizePresets {
				if e.sizePresetMB == mb {
					sizeIdx = i
					break
				}
			}
		}
		if pick := drawPillRow("###export_size_chips", sizeLabels, sizeIdx); pick >= 0 {
			if pick == 4 {
				e.customSizeLimit = true
			} else {
				e.customSizeLimit = false
				e.sizePresetMB = sizePresets[pick]
			}
			changed = true
		}
		if e.customSizeLimit {
			imgui.Dummy(imgui.Vec2{Y: 4 * s})
			imgui.SetNextItemWidth(160 * s)
			if imgui.InputTextWithHint("###export_custom_mb", "e.g. 35.5 MB", &e.customMaxMB, imgui.InputTextFlagsAutoSelectAll, nil) {
				changed = true
			}
		}
		drawMutedWrapped("Two-pass maximum target (1 MB = 1,000,000 bytes). Final size is verified before saving.")
	} else if e.profile.RateControl == reencode.AverageBitrate {
		if integerField("Target video bitrate (kbit/s)", &e.profile.VideoKbps) {
			changed, manual = true, true
		}
		drawMutedWrapped("Single-pass average bitrate target (not a strict file-size cap).")
	} else if e.profile.RateControl == reencode.ConstantQP {
		maxQ := float32(e.profile.MaximumQuantizer())
		qp := float32(e.profile.Quantizer)
		v.drawLabeledValueRow("Constant QP", fmt.Sprintf("%d", e.profile.Quantizer))
		if drawNeutralSlider("###export_qp_slider", &qp, 0, maxQ, max(80*s, imgui.ContentRegionAvail().X), 12*s, -1) {
			e.profile.Quantizer = int(math.Round(float64(qp)))
			changed, manual = true, true
		}
		drawMutedWrapped("Lower QP produces higher quality and larger files.")
	} else {
		crf := float32(e.profile.CRF)
		v.drawLabeledValueRow("Constant quality (CRF)", fmt.Sprintf("%d", e.profile.CRF))
		if drawNeutralSlider("###export_crf_slider", &crf, 0, 51, max(80*s, imgui.ContentRegionAvail().X), 12*s, -1) {
			e.profile.CRF = int(math.Round(float64(crf)))
			changed, manual = true, true
		}
		drawMutedWrapped("Lower CRF produces higher quality and larger files (18–23 recommended).")
	}

	// 3. Encoder Speed Slider.
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	speeds := e.profile.Speeds()
	if len(speeds) > 1 {
		speedIdx := 0
		for i, sp := range speeds {
			if sp == e.profile.Speed {
				speedIdx = i
				break
			}
		}
		v.drawLabeledValueRow("Encoder speed", e.profile.Speed)
		sliderVal := float32(speedIdx)
		if drawNeutralSlider("###export_speed_slider", &sliderVal, 0, float32(len(speeds)-1), max(80*s, imgui.ContentRegionAvail().X), 12*s, -1) {
			nextIdx := max(0, min(len(speeds)-1, int(math.Round(float64(sliderVal)))))
			if speeds[nextIdx] != e.profile.Speed {
				e.profile.Speed = speeds[nextIdx]
				changed, manual = true, true
			}
		}
		pushThemeFont(themeFontSmall, 10)
		imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextDim, 1))
		imgui.TextUnformatted("Faster encode")
		endLabel := "Smaller / higher efficiency"
		endW := imgui.CalcTextSize(endLabel).X
		imgui.SameLineV(max(1, imgui.ContentRegionAvail().X+imgui.CursorPosX()-endW), 0)
		imgui.TextUnformatted(endLabel)
		imgui.PopStyleColor()
		popThemeFont()
	}

	imgui.Dummy(imgui.Vec2{Y: 12 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 10 * s})

	// 4. Frame Rate & Resolution.
	drawSectionLabel("FRAME RATE & RESOLUTION")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	rates := reencode.FrameRates()
	fpsOptions := make([]string, 0, len(rates)+1)
	fpsOptions = append(fpsOptions, "Source")
	fpsIdx := 0
	for i, rate := range rates {
		fpsOptions = append(fpsOptions, fmt.Sprintf("%d fps", rate.Numerator))
		if e.fps == rate.Numerator {
			fpsIdx = i + 1
		}
	}
	if pick := drawPillRow("###export_fps", fpsOptions, fpsIdx); pick >= 0 && pick != fpsIdx {
		if pick == 0 {
			e.fps = 0
		} else {
			e.fps = rates[pick-1].Numerator
		}
		changed = true
	}
	if e.fps != 0 {
		imgui.TextDisabled("Repeats or drops frames while preserving the final source frame.")
	}

	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	resChanged := v.drawExportResolutionControls()
	if resChanged {
		v.crop.drag = cropGesture{}
		v.visualChanged()
		v.rememberExportPreferences()
	}

	imgui.Dummy(imgui.Vec2{Y: 12 * s})
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 10 * s})

	// 5. Audio Settings.
	drawSectionLabel("AUDIO")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	audioChanged, audioManual := v.drawExportAudioControls()
	changed, manual = changed || audioChanged, manual || audioManual

	imgui.EndDisabled()

	if manual {
		e.preset = -1
		e.profile.Name = "Custom"
	}
	if changed {
		v.layout.exportAutoSave = false
		v.encodeSettingsChanged()
		v.rememberExportPreferences()
	}
}

func (v *Preview) drawExportGPUSupportCard(focused bool) {
	s := uiScale()
	u := &v.encoders
	state := u.sync()
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColCardBg, 1))
	imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColLine, 1))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 10 * s, Y: 8 * s})
	if imgui.BeginChildStrV("##export_gpu_card", imgui.Vec2{X: 0, Y: 0}, imgui.ChildFlagsAutoResizeY|imgui.ChildFlagsBorders|imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		pushThemeFont(themeFontSmall, 11)
		imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
		imgui.TextUnformatted("GPU ENCODER SUPPORT")
		imgui.PopStyleColor()
		popThemeFont()
		imgui.SameLineV(max(1, imgui.ContentRegionAvail().X+imgui.CursorPosX()-42*s), 0)
		if imgui.SmallButton("Hide###hide_gpu_card") {
			v.layout.exportGPUOpen = false
		}
		if state.Running {
			imgui.TextWrapped(state.Progress)
			imgui.BeginDisabledV(!focused || state.Cancelling)
			if imgui.SmallButton("Cancel check###cancel_gpu_check") {
				u.worker.Cancel()
			}
			imgui.EndDisabled()
		}
		if state.Error != "" {
			drawNoticeCard(state.Error, themeColDanger)
		}
		if state.Ready {
			if imgui.BeginTableV("##export_gpu_table", 2, imgui.TableFlagsSizingStretchProp|imgui.TableFlagsBordersInnerH, imgui.Vec2{}, 0) {
				imgui.TableSetupColumnV("Encoder", imgui.TableColumnFlagsWidthStretch, 0, 0)
				imgui.TableSetupColumnV("Status", imgui.TableColumnFlagsWidthFixed, 96*s, 0)
				for _, row := range u.rows {
					imgui.TableNextRow()
					imgui.TableNextColumn()
					imgui.TextUnformatted(row.label)
					imgui.TableNextColumn()
					dotCol := themeU32(themeColTextFaint, 1)
					if row.status == "Test passed" {
						dotCol = themeU32(themeColAccent, 1)
					}
					p := imgui.CursorScreenPos()
					drawStatusDot(imgui.WindowDrawList(), p.X+4*s, p.Y+imgui.TextLineHeight()*0.5, 3.5*s, dotCol)
					imgui.SetCursorScreenPos(imgui.Vec2{X: p.X + 12*s, Y: p.Y})
					imgui.PushIDStr(row.label)
					if imgui.SmallButton(row.status) {
						imgui.OpenPopupStr("gpu_enc_details")
					}
					if imgui.BeginPopup("gpu_enc_details") {
						imgui.PushTextWrapPosV(imgui.FontSize() * 38)
						imgui.TextUnformatted(row.details)
						imgui.PopTextWrapPos()
						imgui.EndPopup()
					}
					imgui.PopID()
				}
				imgui.EndTable()
			}
		}
	}
	imgui.EndChild()
	imgui.PopStyleVar()
	imgui.PopStyleColorV(2)
}

func (v *Preview) drawExportResolutionControls() bool {
	s := uiScale()
	e := &v.encoding
	changed := false
	resName := "Source"
	if !e.profile.Resolution.Source() {
		resName = fmt.Sprintf("%d × %d", e.profile.Resolution.Width, e.profile.Resolution.Height)
	}
	if e.customResolution {
		resName = "Custom"
	}
	if selected, ok := choice("Resolution", resName, []string{"Source", "1280 × 720", "1920 × 1080", "2560 × 1440", "Custom"}); ok {
		e.customResolution = selected == "Custom"
		switch selected {
		case "Source":
			e.profile.Resolution = reencode.Resolution{}
		case "1280 × 720":
			e.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
		case "1920 × 1080":
			e.profile.Resolution = reencode.Resolution{Width: 1920, Height: 1080}
		case "2560 × 1440":
			e.profile.Resolution = reencode.Resolution{Width: 2560, Height: 1440}
		case "Custom":
			e.profile.Resolution = reencode.Resolution{Width: int(e.customSize[0]), Height: int(e.customSize[1])}
		}
		changed = true
	}
	if e.customResolution {
		imgui.TextUnformatted("Width × Height")
		imgui.SetNextItemWidth(-1)
		if imgui.InputInt2("###export_custom_res", &e.customSize) {
			e.profile.Resolution = reencode.Resolution{Width: int(e.customSize[0]), Height: int(e.customSize[1])}
			changed = true
		}
	}
	if !e.profile.Resolution.Source() {
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		imgui.TextUnformatted("Framing")
		scaleIdx := int(e.profile.ScaleMode)
		if pick := drawPillRow("###export_framing", []string{"Fit", "Fill", "Stretch"}, scaleIdx); pick >= 0 && pick != scaleIdx {
			e.profile.ScaleMode = videogeometry.ScaleMode(pick)
			changed = true
		}
		switch e.profile.ScaleMode {
		case videogeometry.Fit:
			imgui.TextDisabled("Fit preserves the full image and letterboxes when needed.")
		case videogeometry.Fill:
			imgui.TextDisabled("Fill covers the output frame and crops excess edges.")
		case videogeometry.Stretch:
			imgui.TextDisabled("Stretch fills the frame without preserving aspect ratio.")
		}
		if err := e.profile.Resolution.Validate(); err != nil {
			drawNoticeCard(err.Error(), themeColDanger)
		}
	}
	return changed
}

func (v *Preview) drawExportAudioControls() (changed, manual bool) {
	s := uiScale()
	e := &v.encoding
	meta := v.Source().Metadata

	codecIdx := 0
	if e.profile.AudioEncoder == "pcm_s16le" {
		codecIdx = 1
	}
	imgui.TextUnformatted("Codec")
	if pick := drawPillRow("###export_audio_codec", []string{"AAC", "PCM 16-bit"}, codecIdx); pick >= 0 && pick != codecIdx {
		if pick == 0 {
			e.profile.AudioEncoder = "aac"
		} else {
			e.profile.AudioEncoder = "pcm_s16le"
		}
		changed = true
	}
	if e.profile.AudioEncoder == "aac" {
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		if integerField("Bitrate per stream (kbit/s)", &e.profile.AudioKbps) {
			changed, manual = true, true
		}
	}

	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	imgui.TextUnformatted("Track layout")
	mixIdx := 0
	if e.audioOutput.Mix {
		mixIdx = 1
	}
	if pick := drawPillRow("###export_audio_mix", []string{"Separate tracks", "Mix into one track"}, mixIdx); pick >= 0 && pick != mixIdx {
		if pick == 0 {
			e.audioOutput = domain.AudioOutput{}
		} else {
			e.audioOutput = domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"}
		}
		v.resetCutAnalysis()
		v.resetTrim()
		changed = true
	}
	if e.audioOutput.Mix {
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		srIdx := 1
		if e.audioOutput.SampleRate == 44100 {
			srIdx = 0
		}
		if pick := drawPillRow("###export_mix_sr", []string{"44100 Hz", "48000 Hz"}, srIdx); pick >= 0 && pick != srIdx {
			if pick == 0 {
				e.audioOutput.SampleRate = 44100
			} else {
				e.audioOutput.SampleRate = 48000
			}
			changed = true
		}
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		chIdx := 1
		if e.audioOutput.Layout == "mono" {
			chIdx = 0
		}
		if pick := drawPillRow("###export_mix_ch", []string{"Mono", "Stereo"}, chIdx); pick >= 0 && pick != chIdx {
			if pick == 0 {
				e.audioOutput.Layout = "mono"
			} else {
				e.audioOutput.Layout = "stereo"
			}
			changed = true
		}
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		if imgui.Checkbox("Average selected tracks (1/N)###export_mix_avg", &e.audioOutput.Average) {
			changed = true
		}
		if e.audioOutput.Average {
			imgui.TextDisabled("Fixed attenuation by track count; muted tracks still count.")
		} else {
			imgui.TextDisabled("Sums track levels directly. Peaks above 0 dB may clip.")
		}
	} else {
		imgui.TextDisabled("Each included track keeps its original sample rate and channel layout.")
	}

	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	imgui.TextUnformatted("Included tracks")
	count := 0
	audioIdx := 0
	for _, stream := range meta.Streams {
		if stream.Audio == nil || !v.sourceAudioLinked(-1, stream.Index) {
			continue
		}
		waveRGB, _ := trackWaveAndBody(audioIdx, false)
		audioIdx++
		count++
		selected := !e.excludedAudio[stream.Index]
		p := imgui.CursorScreenPos()
		drawStatusDot(imgui.WindowDrawList(), p.X+5*s, p.Y+imgui.FrameHeight()*0.5, 3.5*s, themeU32(waveRGB, 1))
		imgui.SetCursorScreenPos(imgui.Vec2{X: p.X + 14*s, Y: p.Y})
		if imgui.Checkbox(streamDescription(stream)+"###src_audio_"+fmt.Sprint(stream.Index), &selected) {
			if e.excludedAudio == nil {
				e.excludedAudio = make(map[int]bool)
			}
			e.excludedAudio[stream.Index] = !selected
			v.resetCutAnalysis()
			v.resetTrim()
			changed = true
		}
	}
	for idx, track := range v.importedAudio.tracks {
		waveRGB, _ := trackWaveAndBody(idx, true)
		count++
		selected := !e.excludedImportedAudio[track.id]
		p := imgui.CursorScreenPos()
		drawStatusDot(imgui.WindowDrawList(), p.X+5*s, p.Y+imgui.FrameHeight()*0.5, 3.5*s, themeU32(waveRGB, 1))
		imgui.SetCursorScreenPos(imgui.Vec2{X: p.X + 14*s, Y: p.Y})
		if imgui.Checkbox(fmt.Sprintf("%s###imp_audio_%d", track.name, track.id), &selected) {
			if e.excludedImportedAudio == nil {
				e.excludedImportedAudio = make(map[uint64]bool)
			}
			e.excludedImportedAudio[track.id] = !selected
			v.resetCutAnalysis()
			v.resetTrim()
			changed = true
		}
	}
	if count == 0 {
		imgui.TextDisabled("No audio tracks in source.")
	}
	return changed, manual
}

func (v *Preview) drawExportHybridOptions(focused bool) {
	s := uiScale()
	e := &v.encoding
	e.initialize()
	source := v.Source()
	if e.audioGeneration != source.Generation {
		e.excludedAudio = make(map[int]bool)
		e.excludedImportedAudio = nil
		e.audioGeneration = source.Generation
	}

	drawSectionLabel("HYBRID VIDEO COPY")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	imgui.TextDisabled("Copies original video packets without re-encoding while encoding audio edits, mixing, and imported tracks. Cuts require verified keyframes.")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})

	if v.imageEditsActive() {
		drawNoticeCard("Crop, rotate, and flip are active. Switch to Precise mode to export image edits.", themeColWarn)
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
	}
	if e.fps != 0 || e.limitSize || !e.profile.Resolution.Source() {
		drawNoticeCard("Hybrid mode requires Source FPS, Source resolution, and no file-size limit.", themeColWarn)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		imgui.BeginDisabledV(!focused || v.exportBusy())
		if imgui.Button("Use Source video settings###hybrid_source_video") {
			v.useSourceVideoSettings()
		}
		imgui.EndDisabled()
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
	}

	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 10 * s})

	drawSectionLabel("AUDIO")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	imgui.BeginDisabledV(!focused || v.exportBusy())
	changed, _ := v.drawExportAudioControls()
	imgui.EndDisabled()
	if changed {
		v.layout.exportAutoSave = false
		v.encodeSettingsChanged()
		v.rememberExportPreferences()
	}
}

func (v *Preview) drawExportLosslessOptions(focused, scopeAll bool) {
	s := uiScale()
	source := v.Source()
	available := !source.Loading && source.Error == "" && source.Metadata.Duration != nil && *source.Metadata.Duration > 0 && len(source.Metadata.Streams) > 0 && v.controlsAvailable()
	blocked, blockReason := v.losslessCopyBlocked(scopeAll)

	// 1. Keyframe visual bar + safe cut buttons at top.
	v.drawLosslessKeyframeBar(focused, scopeAll, available, blocked)

	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	if blocked {
		drawNoticeCard("Lossless mode is blocked: "+blockReason+". Switch to Precise (or Hybrid for audio-only edits).", themeColWarn)
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
	}
	if v.segments.list.Empty() {
		drawNoticeCard("The timeline is empty. Keep at least one clip before exporting.", themeColWarn)
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
	}
	if v.cuts.actionError != "" {
		drawNoticeCard(v.cuts.actionError, themeColDanger)
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
	}

	// 2. Prepared packet bounds confirmation (when lossless changes boundaries).
	trimState := cut.TrimState{}
	if v.trim.worker != nil {
		trimState = v.trim.worker.Snapshot()
	}
	if trimState.Guidance != nil {
		idx := max(0, v.trim.selected)
		if v.trim.all {
			idx = trimState.GuidanceIndex
		}
		v.drawLosslessBoundarySnapCard(idx, trimState.Guidance.In, trimState.Guidance.Out, focused && available, true)
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
	} else if v.cuts.submitted && v.cuts.worker != nil {
		cs := v.cuts.worker.Snapshot()
		if !cs.Loading && cs.Error == "" {
			for n, rng := range cs.Report.Ranges {
				if !rng.In.PacketAligned || !rng.Out.PacketAligned {
					v.drawLosslessBoundarySnapCard(n, rng.In, rng.Out, focused && available, false)
					imgui.Dummy(imgui.Vec2{Y: 6 * s})
				}
			}
		}
	}

	if trimState.Plan != nil && trimState.Plan.Adjusted {
		v.drawLosslessAdjustedCard(trimState.Plan.Requested, trimState.Plan.Bounds(), nil)
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
	} else if trimState.Join != nil && trimState.Join.Adjusted {
		v.drawLosslessAdjustedCard(nil, nil, trimState.Join)
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
	}

	// 3. Disabled features notice (concise).
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	drawSectionLabel("LOSSLESS STREAM COPY LIMITS")
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	imgui.PushStyleVarFloat(imgui.StyleVarAlpha, 0.78)
	imgui.TextWrapped("Copies original video and audio packets directly with zero re-encoding.")
	drawMutedWrapped("Unavailable in Lossless: crop, rotate, flip, audio edits/mixing, imported audio, FPS conversion, resolution scaling, and file-size limits.")
	imgui.PopStyleVar()
}

func (v *Preview) drawLosslessKeyframeBar(focused, scopeAll, available, blocked bool) {
	s := uiScale()
	src := v.Source()
	var totalDur time.Duration
	if src.Metadata.Duration != nil {
		totalDur = *src.Metadata.Duration
	}

	// Gather boundary info from trim guidance, prepared plan, or cut analysis report.
	var cutState cut.State
	if v.cuts.submitted && v.cuts.worker != nil {
		cutState = v.cuts.worker.Snapshot()
	}
	var trimState cut.TrimState
	if v.trim.worker != nil {
		trimState = v.trim.worker.Snapshot()
	}

	var activeIn, activeOut *cut.Boundary
	verdictText := "Not analyzed"
	verdictCol := themeColTextFaint
	switch {
	case cutState.Loading || trimState.Preparing:
		verdictText = "Analyzing keyframes…"
		verdictCol = themeColAccent
	case trimState.Guidance != nil:
		activeIn, activeOut = &trimState.Guidance.In, &trimState.Guidance.Out
		verdictText = "Needs keyframe alignment"
		verdictCol = themeColWarn
	case trimState.Plan != nil:
		if trimState.Plan.Adjusted {
			verdictText = "Packet bounds adjusted"
			verdictCol = themeColWarn
		} else {
			verdictText = "Verified safe"
			verdictCol = themeColAccent
		}
	case trimState.Join != nil:
		if trimState.Join.Adjusted {
			verdictText = "Join bounds adjusted"
			verdictCol = themeColWarn
		} else {
			verdictText = "Verified safe"
			verdictCol = themeColAccent
		}
	case v.cuts.submitted && cutState.Error == "" && cutState.Report.Verdict != "":
		verdictText = string(cutState.Report.Verdict)
		verdictCol = themeColAccent
		for i := range cutState.Report.Ranges {
			r := &cutState.Report.Ranges[i]
			if !r.In.PacketAligned || !r.Out.PacketAligned {
				activeIn, activeOut = &r.In, &r.Out
				verdictCol = themeColWarn
				break
			}
		}
		if activeIn == nil && len(cutState.Report.Ranges) > 0 {
			activeIn, activeOut = &cutState.Report.Ranges[0].In, &cutState.Report.Ranges[0].Out
		}
	case cutState.Error != "":
		verdictText = "Analysis error"
		verdictCol = themeColDanger
	}

	// Card container.
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColSurfaceDark, 1))
	imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColLine, 1))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 12 * s, Y: 10 * s})
	if imgui.BeginChildStrV("##lossless_kf_card", imgui.Vec2{X: 0, Y: 0}, imgui.ChildFlagsAutoResizeY|imgui.ChildFlagsBorders|imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		drawSectionLabel("KEYFRAME BOUNDARIES")
		pushThemeFont(themeFontSmall, 11)
		vSz := imgui.CalcTextSize(verdictText)
		popThemeFont()
		rowRight := imgui.WindowPos().X + imgui.WindowWidth() - 12*s
		dotX := rowRight - vSz.X - 12*s
		dotY := imgui.ItemRectMin().Y + imgui.ItemRectSize().Y*0.5
		dl := imgui.WindowDrawList()
		drawStatusDot(dl, dotX, dotY, 3.5*s, themeU32(verdictCol, 1))
		pushThemeFont(themeFontSmall, 11)
		dl.AddTextVec2(imgui.Vec2{X: dotX + 8*s, Y: dotY - vSz.Y*0.5}, themeU32(themeColText, 1), verdictText)
		popThemeFont()

		imgui.Dummy(imgui.Vec2{Y: 6 * s})

		// Visual timeline bar.
		barW := max(80*s, imgui.ContentRegionAvail().X)
		barH := 34 * s
		barPos := imgui.CursorScreenPos()
		barMax := imgui.Vec2{X: barPos.X + barW, Y: barPos.Y + barH}
		dl.AddRectFilledV(barPos, barMax, themeU32(themeColField, 1), 3*s, 0)
		dl.AddRectV(barPos, barMax, themeU32(themeColLine, 1), 3*s, 1, 0)

		projectX := func(t time.Duration) float32 {
			if totalDur <= 0 {
				return barPos.X
			}
			frac := float32(max(0, min(1, float64(t)/float64(totalDur))))
			return barPos.X + 4*s + frac*(barW-8*s)
		}

		// Kept range(s) highlight.
		if totalDur > 0 {
			if v.segments.list.WholeSource() {
				x1, x2 := projectX(0), projectX(totalDur)
				dl.AddRectFilled(imgui.Vec2{X: x1, Y: barPos.Y + 4*s}, imgui.Vec2{X: x2, Y: barMax.Y - 4*s}, themeU32(themeColAccent, 0.16))
			} else {
				for i := range v.segments.list.Len() {
					if !scopeAll && i != v.segments.selected {
						continue
					}
					a, b := v.segments.list.At(i)
					x1, x2 := projectX(a), projectX(b)
					fillCol := themeU32(themeColAccent, 0.22)
					if activeIn != nil && (!activeIn.PacketAligned || (activeOut != nil && !activeOut.PacketAligned)) {
						fillCol = themeU32(themeColWarn, 0.20)
					}
					dl.AddRectFilled(imgui.Vec2{X: x1, Y: barPos.Y + 4*s}, imgui.Vec2{X: max(x1+2*s, x2), Y: barMax.Y - 4*s}, fillCol)
				}
			}

			// Draw actual copied bounds if prepared and adjusted.
			if trimState.Plan != nil {
				for _, b := range trimState.Plan.Bounds() {
					if b.Kind == "video" {
						x1, x2 := projectX(b.Start), projectX(b.End)
						dl.AddRectV(imgui.Vec2{X: x1, Y: barPos.Y + 2*s}, imgui.Vec2{X: max(x1+2*s, x2), Y: barMax.Y - 2*s}, themeU32(themeColAccent, 0.9), 1*s, 1.5, 0)
					}
				}
			}

			// Draw requested and verified nearby keyframe ticks.
			drawBoundary := func(b *cut.Boundary) {
				if b == nil {
					return
				}
				rx := projectX(b.Requested)
				reqCol := themeU32(themeColAccent, 1)
				if !b.PacketAligned {
					reqCol = themeU32(themeColWarn, 1)
				}
				// Nearby keyframe markers (Previous / Next).
				for _, kf := range []struct {
					t        *time.Duration
					verified bool
				}{{b.Previous, b.PreviousVerified}, {b.Next, b.NextVerified}} {
					if kf.t == nil {
						continue
					}
					kx := projectX(*kf.t)
					kCol := themeU32(themeColTextFaint, 0.85)
					if kf.verified {
						kCol = themeU32(themeColAccent, 0.95)
					}
					dl.AddLine(imgui.Vec2{X: kx, Y: barPos.Y + 7*s}, imgui.Vec2{X: kx, Y: barMax.Y - 7*s}, kCol)
					dl.AddCircleFilledV(imgui.Vec2{X: kx, Y: barPos.Y + barH*0.5}, 3.5*s, kCol, 12)
				}
				// Requested boundary line + top triangle.
				dl.AddLineArgs(imgui.Vec2{X: rx, Y: barPos.Y + 1}, imgui.Vec2{X: rx, Y: barMax.Y - 1}, reqCol, 2*s)
				dl.AddTriangleFilled(
					imgui.Vec2{X: rx - 4*s, Y: barPos.Y + 1},
					imgui.Vec2{X: rx + 4*s, Y: barPos.Y + 1},
					imgui.Vec2{X: rx, Y: barPos.Y + 6*s},
					reqCol,
				)
			}
			drawBoundary(activeIn)
			drawBoundary(activeOut)
		}
		imgui.Dummy(imgui.Vec2{X: barW, Y: barH})

		// Scale & legend row.
		pushThemeFont(themeFontMono, 10)
		imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextDim, 1))
		imgui.TextUnformatted("00:00:00.000")
		if totalDur > 0 {
			endStr := boundaryTimecode(totalDur)
			endW := imgui.CalcTextSize(endStr).X
			imgui.SameLineV(max(1, imgui.ContentRegionAvail().X+imgui.CursorPosX()-endW), 0)
			imgui.TextUnformatted(endStr)
		}
		imgui.PopStyleColor()
		popThemeFont()

		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		// Analyze button + compact keyframe legend.
		imgui.BeginDisabledV(!available || !focused || v.segments.list.Empty() || blocked || cutState.Loading)
		analyzeLabel := "Analyze keyframes###lossless_analyze"
		if cutState.Loading {
			analyzeLabel = "Analyzing…###lossless_analyze"
		}
		if imgui.Button(analyzeLabel) {
			v.analyzeCuts()
		}
		imgui.EndDisabled()
		if cutState.Loading {
			imgui.SameLine()
			if imgui.Button("Cancel###lossless_cancel_analyze") {
				v.resetCutAnalysis()
			}
		} else {
			imgui.SameLineV(0, 14*s)
			lp := imgui.CursorScreenPos()
			ly := lp.Y + imgui.FrameHeight()*0.5
			drawStatusDot(dl, lp.X+4*s, ly, 3*s, themeU32(themeColAccent, 1))
			pushThemeFont(themeFontSmall, 10)
			dl.AddTextVec2(imgui.Vec2{X: lp.X + 11*s, Y: ly - imgui.TextLineHeight()*0.5}, themeU32(themeColTextDim, 1), "Verified keyframe")
			kW := imgui.CalcTextSize("Verified keyframe").X
			ax := lp.X + 11*s + kW + 12*s
			dl.AddRectFilled(imgui.Vec2{X: ax, Y: ly - 5*s}, imgui.Vec2{X: ax + 2*s, Y: ly + 5*s}, themeU32(themeColWarn, 1))
			dl.AddTextVec2(imgui.Vec2{X: ax + 7*s, Y: ly - imgui.TextLineHeight()*0.5}, themeU32(themeColTextDim, 1), "Unaligned cut")
			popThemeFont()
		}
		if cutState.Error != "" {
			imgui.Dummy(imgui.Vec2{Y: 4 * s})
			drawNoticeCard("Analysis inconclusive: "+cutState.Error, themeColDanger)
		}
	}
	imgui.EndChild()
	imgui.PopStyleVar()
	imgui.PopStyleColorV(2)
}

func (v *Preview) drawLosslessBoundarySnapCard(rangeIdx int, inB, outB cut.Boundary, enabled, fromTrim bool) {
	s := uiScale()
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColCardBg, 1))
	imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColWarn, 0.55))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 12 * s, Y: 10 * s})
	imgui.PushIDInt(int32(rangeIdx))
	if imgui.BeginChildStrV("##snap_card", imgui.Vec2{X: 0, Y: 0}, imgui.ChildFlagsAutoResizeY|imgui.ChildFlagsBorders|imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColWarn, 1))
		imgui.TextUnformatted(fmt.Sprintf("Clip #%d: cut falls between keyframes", rangeIdx+1))
		imgui.PopStyleColor()
		for edgeIdx, b := range []cut.Boundary{inB, outB} {
			if b.PacketAligned {
				continue
			}
			edge := selectionEdge(edgeIdx + 1)
			edgeLabel := "In"
			if edge == selectionOut {
				edgeLabel = "Out"
			}
			drawMutedWrapped(fmt.Sprintf("%s requested: %s — %s", edgeLabel, boundaryTimecode(b.Requested), b.Description))
			imgui.PushIDInt(int32(edge))
			first := true
			for n, pt := range []struct {
				pos      *time.Duration
				verified bool
				dir      string
			}{{b.Previous, b.PreviousVerified, "Prev"}, {b.Next, b.NextVerified, "Next"}} {
				if pt.pos == nil || !pt.verified {
					continue
				}
				if !first {
					imgui.SameLine()
				}
				first = false
				imgui.PushIDInt(int32(n))
				imgui.BeginDisabledV(!enabled)
				btnLabel := fmt.Sprintf("Snap %s to %s (%s)", edgeLabel, boundaryTimecode(*pt.pos), pt.dir)
				if imgui.Button(btnLabel) && enabled {
					if v.applyVideoBoundary(rangeIdx, edge, *pt.pos) {
						if fromTrim {
							v.prepareCopy(v.trim.all)
						} else {
							v.analyzeCuts()
						}
					}
				}
				imgui.EndDisabled()
				imgui.PopID()
			}
			imgui.PopID()
		}
	}
	imgui.EndChild()
	imgui.PopID()
	imgui.PopStyleVar()
	imgui.PopStyleColorV(2)
}

func (v *Preview) drawLosslessAdjustedCard(requested func() (time.Duration, time.Duration), bounds []cut.StreamBounds, join *cut.JoinPlan) {
	s := uiScale()
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColCardBg, 1))
	imgui.PushStyleColorVec4(imgui.ColBorder, themeVec4(themeColWarn, 0.65))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 12 * s, Y: 10 * s})
	if imgui.BeginChildStrV("##adjusted_card", imgui.Vec2{X: 0, Y: 0}, imgui.ChildFlagsAutoResizeY|imgui.ChildFlagsBorders|imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColWarn, 1))
		imgui.TextUnformatted("Lossless packet bounds differ from requested selection")
		imgui.PopStyleColor()
		if join != nil {
			imgui.TextWrapped("Stream copy preserves whole audio packets, which may extend cut edges or introduce brief spacing at joins.")
			imgui.TextDisabled(fmt.Sprintf("%d clips · planned packet span %s", join.Count(), boundaryTimecode(join.Duration())))
		} else {
			imgui.TextWrapped("Whole audio packets include samples slightly outside the selected video range.")
			if requested != nil {
				a, b := requested()
				imgui.TextDisabled("Requested: " + boundaryTimecode(a) + " – " + boundaryTimecode(b))
			}
			for _, b := range bounds {
				imgui.TextDisabled(fmt.Sprintf("Copy %s #%d: %s – %s", b.Kind, b.Index, boundaryTimecode(b.Start), boundaryTimecode(b.End)))
			}
		}
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		imgui.Checkbox("Accept adjusted packet bounds###accept_lossless_bounds", &v.trim.accept)
	}
	imgui.EndChild()
	imgui.PopStyleVar()
	imgui.PopStyleColorV(2)
}

func (v *Preview) drawExportSummaryColumn(focused, scopeAll bool) {
	s := uiScale()
	e := &v.encoding
	e.initialize()
	src := v.Source()

	// Reserve space at bottom for the pinned action stack so all buttons stay visible without clipping.
	actionStackH := 104 * s
	if v.preferences != nil {
		actionStackH = 148 * s
	}
	scrollH := max(80*s, imgui.ContentRegionAvail().Y-actionStackH)

	if imgui.BeginChildStrV("##export_summary_scroll", imgui.Vec2{X: 0, Y: scrollH}, 0, 0) {
		drawSectionLabel("SUMMARY")
		imgui.Dummy(imgui.Vec2{Y: 6 * s})

		modeName := "Precise"
		switch e.mode {
		case domain.StreamCopy:
			modeName = "Lossless"
		case domain.Hybrid:
			modeName = "Hybrid"
		}
		v.drawSummaryRow("Mode", modeName)

		// Scope & duration.
		var clipLabel, durLabel string
		if v.segments.list.WholeSource() || v.segments.list.Len() == 0 {
			clipLabel = "Whole video"
			if src.Metadata.Duration != nil {
				durLabel = boundaryTimecode(*src.Metadata.Duration)
			} else {
				durLabel = "--:--:--.---"
			}
		} else if scopeAll {
			clipLabel = fmt.Sprintf("%d clips", v.segments.list.Len())
			durLabel = boundaryTimecode(v.timelineDuration())
		} else {
			clipLabel = fmt.Sprintf("Clip #%d", v.segments.selected+1)
			if v.segments.selected >= 0 && v.segments.selected < v.segments.list.Len() {
				a, b := v.segments.list.At(v.segments.selected)
				durLabel = boundaryTimecode(b - a)
			}
		}
		v.drawSummaryRow("Scope", clipLabel)
		v.drawSummaryRow("Duration", durLabel)
		v.drawSummaryRow("Format", strings.ToUpper(string(v.cuts.format)))

		// Video summary.
		videoDesc := "Stream copy"
		if e.mode == domain.Reencode {
			videoDesc = e.profile.VideoName() + " (" + e.profile.Backend() + ")"
		}
		v.drawSummaryRow("Video", videoDesc)

		resDesc := "Source"
		if e.mode == domain.Reencode && !e.profile.Resolution.Source() {
			resDesc = fmt.Sprintf("%d×%d", e.profile.Resolution.Width, e.profile.Resolution.Height)
		} else if v.width > 0 && v.height > 0 {
			resDesc = fmt.Sprintf("Source (%d×%d)", v.width, v.height)
		}
		v.drawSummaryRow("Resolution", resDesc)

		fpsDesc := "Source"
		if e.mode == domain.Reencode && e.fps != 0 {
			fpsDesc = fmt.Sprintf("%d fps", e.fps)
		}
		v.drawSummaryRow("Frame rate", fpsDesc)

		// Audio summary.
		audioDesc := "Stream copy"
		if e.mode != domain.StreamCopy {
			if e.audioOutput.Mix {
				audioDesc = fmt.Sprintf("Mix · %s · %d Hz %s", e.profile.AudioName(), e.audioOutput.SampleRate, e.audioOutput.Layout)
			} else if e.profile.AudioEncoder == "aac" {
				audioDesc = fmt.Sprintf("AAC %d kbit/s", e.profile.AudioKbps)
			} else {
				audioDesc = e.profile.AudioName()
			}
		}
		v.drawSummaryRow("Audio", audioDesc)

		// Rate / size estimate.
		rateDesc := "Same as source"
		if e.mode == domain.Reencode {
			switch {
			case e.limitSize:
				mb := fmt.Sprintf("%d MB", e.sizePresetMB)
				if e.customSizeLimit {
					mb = strings.TrimSpace(e.customMaxMB) + " MB"
				}
				rateDesc = "Max " + mb
				if e.worker != nil {
					if st := e.worker.Snapshot(); st.Plan != nil {
						rateDesc = fmt.Sprintf("≤ %s (%d kbit/s)", megabytesText(st.Plan.Timeline().MaxBytes())+" MB", st.Plan.Profile().VideoKbps)
					}
				}
			case e.profile.RateControl == reencode.AverageBitrate:
				rateDesc = fmt.Sprintf("%d kbit/s avg", e.profile.VideoKbps)
			case e.profile.RateControl == reencode.ConstantQP:
				rateDesc = fmt.Sprintf("QP %d · %s", e.profile.Quantizer, e.profile.Speed)
			default:
				rateDesc = fmt.Sprintf("CRF %d · %s", e.profile.CRF, e.profile.Speed)
			}
		}
		v.drawSummaryRow("Rate", rateDesc)

		if v.proxy.using {
			imgui.Dummy(imgui.Vec2{Y: 6 * s})
			drawNoticeCard("Preview proxy active — export always uses the original source file.", themeColAccent)
		}

		// Destination & conflict policy.
		imgui.Dummy(imgui.Vec2{Y: 10 * s})
		imgui.Separator()
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
		drawSectionLabel("DESTINATION")
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		dest := v.destination.settings
		folderName := "Ask every time"
		if dest.Directory != "" {
			folderName = filepath.Base(dest.Directory)
			if folderName == "." || folderName == string(filepath.Separator) {
				folderName = dest.Directory
			}
		}
		v.drawSummaryRow("Folder", folderName)
		if dest.Directory != "" && imgui.IsItemHovered() {
			imgui.SetTooltip(dest.Directory)
		}
		v.drawSummaryRow("If exists", collisionPolicyLabel(dest.Collision))
		imgui.Dummy(imgui.Vec2{Y: 2 * s})
		if drawTransparentButton("###export_open_prefs", "Change in Preferences…", imgui.Vec2{X: -1, Y: 22 * s}, themeU32(themeColTextMuted, 1), false) {
			v.openPreferencesTab(prefsTabExport)
		}

		// Active export progress, validation, errors, or completed result.
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
		v.drawExportSummaryStatus(focused, scopeAll)
	}
	imgui.EndChild()

	// Pinned bottom action buttons.
	imgui.Separator()
	imgui.Dummy(imgui.Vec2{Y: 2 * s})
	v.drawExportSummaryActions(focused, scopeAll)
}

func (v *Preview) drawSummaryRow(label, value string) {
	s := uiScale()
	rightEdge := imgui.CursorScreenPos().X + imgui.ContentRegionAvail().X
	pushThemeFont(themeFontSmall, 11)
	imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
	imgui.TextUnformatted(label)
	imgui.PopStyleColor()
	popThemeFont()

	pushThemeFont(themeFontMono, 11)
	valW := imgui.CalcTextSize(value).X
	curX := imgui.ItemRectMax().X + 8*s
	x := max(curX, rightEdge-valW)
	y := imgui.ItemRectMin().Y
	dl := imgui.WindowDrawList()
	dl.PushClipRectV(imgui.Vec2{X: curX, Y: y - 2}, imgui.Vec2{X: rightEdge, Y: y + imgui.TextLineHeight() + 2}, true)
	dl.AddTextVec2(imgui.Vec2{X: x, Y: y}, themeU32(themeColText, 1), value)
	dl.PopClipRect()
	popThemeFont()
	imgui.Dummy(imgui.Vec2{Y: 1 * s})
}

func (v *Preview) drawLabeledValueRow(label, value string) {
	s := uiScale()
	rightX := imgui.CursorScreenPos().X + imgui.ContentRegionAvail().X
	imgui.TextUnformatted(label)
	pushThemeFont(themeFontMono, 12)
	valW := imgui.CalcTextSize(value).X
	x := max(imgui.ItemRectMax().X+8*s, rightX-valW)
	imgui.WindowDrawList().AddTextVec2(imgui.Vec2{X: x, Y: imgui.ItemRectMin().Y}, themeU32(themeColText, 1), value)
	popThemeFont()
}

func (v *Preview) drawExportSummaryStatus(focused, scopeAll bool) {
	s := uiScale()
	e := &v.encoding

	// Active export progress.
	if e.worker != nil {
		if st := e.worker.Snapshot(); st.Busy {
			v.drawSummaryEncodeActivity(st, focused)
			return
		}
	}
	if v.trim.worker != nil {
		if st := v.trim.worker.Snapshot(); st.Busy {
			stage := st.Status
			if st.Cancelled {
				stage = "Cancelling export…"
			}
			drawNoticeCard(stage, themeColAccent)
			imgui.Dummy(imgui.Vec2{Y: 4 * s})
			imgui.BeginDisabledV(!focused || st.Cancelled)
			if drawOutlinedButton("###cancel_copy_export", "Cancel export", -1) {
				v.layout.exportAutoSave = false
				v.trim.worker.Cancel()
			}
			imgui.EndDisabled()
			return
		}
	}

	// Validation or errors.
	if e.mode == domain.StreamCopy {
		if v.trim.worker != nil {
			st := v.trim.worker.Snapshot()
			if st.Error != "" {
				drawNoticeCard(st.Error, themeColDanger)
			} else if st.Cancelled {
				drawNoticeCard("Export cancelled.", themeColWarn)
			} else if st.Skipped {
				drawNoticeCard("Export skipped because destination already exists.", themeColWarn)
			} else if st.Result.Path != "" {
				v.drawExportSuccessCard(st.Result.Path, boundaryTimecode(st.Result.Duration), "")
			}
		}
		if v.trim.error != "" {
			drawNoticeCard(v.trim.error, themeColDanger)
		}
	} else {
		if _, err := v.encodeRequest(scopeAll); err != nil {
			drawNoticeCard(err.Error(), themeColWarn)
		}
		if e.error != "" && e.error != errSelectedRangeDraft.Error() {
			drawNoticeCard(e.error, themeColDanger)
		}
		if e.worker != nil {
			st := e.worker.Snapshot()
			if st.Error != "" {
				drawNoticeCard(st.Error, themeColDanger)
			} else if st.Cancelled {
				drawNoticeCard("Export cancelled.", themeColWarn)
			} else if st.Skipped {
				drawNoticeCard("Export skipped because destination already exists.", themeColWarn)
			} else if st.Result.Path != "" {
				sizeText := megabytesText(st.Result.Bytes) + " MB"
				v.drawExportSuccessCard(st.Result.Path, boundaryTimecode(st.Result.Duration), sizeText)
			} else if st.Plan != nil {
				drawNoticeCard("Export plan verified and ready.", themeColAccent)
			}
		}
	}
	if v.profiles.status != "" {
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		imgui.TextDisabled(v.profiles.status)
	}
}

func (v *Preview) drawSummaryEncodeActivity(state reencode.State, focused bool) {
	s := uiScale()
	stage := state.Progress.Stage
	if state.Cancelled {
		stage = "Cancelling export…"
	}
	imgui.TextWrapped(stage)
	if state.Exporting && state.Plan != nil {
		tl := state.Plan.Timeline()
		dur := tl.TargetDuration()
		if c := tl.Cadence(); c != nil {
			dur = c.Duration()
		}
		nanos, err := domain.RescaleTicks(dur.Ticks, dur.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
		processed := max(0, state.Progress.OutputTime)
		if err == nil && nanos > 0 {
			frac := float32(min(1, float64(processed)/float64(nanos)))
			drawThemedProgressBar(frac, 6*s, fmt.Sprintf("%.0f%%", frac*100))
		}
		info := boundaryTimecode(processed)
		if state.Progress.Bytes > 0 {
			info += fmt.Sprintf(" · %.1f MB", float64(state.Progress.Bytes)/1_000_000)
		}
		imgui.TextDisabled(info)
	}
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	imgui.BeginDisabledV(!focused || state.Cancelled)
	if drawOutlinedButton("###cancel_encode_export", "Cancel export", -1) {
		v.layout.exportAutoSave = false
		v.encoding.worker.Cancel()
	}
	imgui.EndDisabled()
}

func (v *Preview) drawExportSuccessCard(path, duration, sizeText string) {
	s := uiScale()
	msg := "Exported " + filepath.Base(path)
	if duration != "" {
		msg += " · " + duration
	}
	if sizeText != "" {
		msg += " · " + sizeText
	}
	drawNoticeCard(msg, themeColAccent)
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	if drawOutlinedButton("###export_open_folder", "Open folder", -1) {
		openPathInExplorer(path)
	}
}

func (v *Preview) drawExportSummaryActions(focused, scopeAll bool) {
	s := uiScale()
	e := &v.encoding
	busy := v.exportBusy()
	blockedLossless, _ := v.losslessCopyBlocked(scopeAll)
	_, encodeValErr := v.encodeRequest(scopeAll)

	canPrimary := focused && !busy && !v.queueActive()
	canQueue := focused && !busy
	primaryLabel := "Export now…###export_primary_btn"

	if e.mode == domain.StreamCopy {
		src := v.Source()
		metaReady := !src.Loading && src.Error == "" && len(src.Metadata.Streams) > 0 && v.controlsAvailable()
		canPrimary = canPrimary && metaReady && !v.segments.list.Empty() && !blockedLossless
		var trimState cut.TrimState
		if v.trim.worker != nil {
			trimState = v.trim.worker.Snapshot()
		}
		readyCopy := trimState.Ready() && v.copyMatchesScope(scopeAll)
		if readyCopy && trimState.Adjusted() && !v.trim.accept {
			canPrimary = false
			primaryLabel = "Accept bounds to export###export_primary_btn"
		}
		canQueue = canQueue && readyCopy && (!trimState.Adjusted() || v.trim.accept)
	} else {
		canPrimary = canPrimary && encodeValErr == nil
		canQueue = canQueue && encodeValErr == nil
	}

	// Primary green Accent button.
	imgui.BeginDisabledV(!canPrimary)
	if accentButton(primaryLabel, imgui.Vec2{X: -1, Y: 32 * s}) {
		if e.mode == domain.StreamCopy {
			var trimState cut.TrimState
			if v.trim.worker != nil {
				trimState = v.trim.worker.Snapshot()
			}
			if trimState.Ready() && !trimState.Busy && v.copyMatchesScope(scopeAll) && (!trimState.Adjusted() || v.trim.accept) {
				v.requestTrimSave()
			} else {
				v.layout.exportAutoSave = true
				v.prepareCopyForScope(scopeAll)
			}
		} else {
			var st reencode.State
			if e.worker != nil {
				st = e.worker.Snapshot()
			}
			if st.Plan != nil && !st.Busy && e.all == scopeAll && v.encodeSelectionError(scopeAll) == nil {
				v.requestEncodeSave()
			} else {
				v.layout.exportAutoSave = true
				v.prepareEncode(scopeAll)
			}
		}
	}
	imgui.EndDisabled()

	imgui.Dummy(imgui.Vec2{Y: 1 * s})
	halfW := max(40*s, (imgui.ContentRegionAvail().X-6*s)*0.5)

	// Secondary row: Add to queue + Verify plan.
	imgui.BeginDisabledV(!canQueue)
	if drawOutlinedButton("###export_add_queue", "Add to queue", halfW) {
		if e.mode == domain.StreamCopy {
			v.requestQueueCopy()
		} else {
			v.requestQueueEncode(scopeAll)
		}
	}
	imgui.EndDisabled()

	imgui.SameLineV(0, 6*s)
	canVerify := focused && !busy && !v.queueActive()
	if e.mode == domain.StreamCopy {
		src := v.Source()
		canVerify = canVerify && !src.Loading && src.Error == "" && len(src.Metadata.Streams) > 0 && v.controlsAvailable() && !v.segments.list.Empty() && !blockedLossless
	} else {
		canVerify = canVerify && encodeValErr == nil
	}
	imgui.BeginDisabledV(!canVerify)
	if drawOutlinedButton("###export_verify", "Verify plan", halfW) {
		v.layout.exportAutoSave = false
		if e.mode == domain.StreamCopy {
			v.prepareCopyForScope(scopeAll)
		} else {
			v.prepareEncode(scopeAll)
		}
	}
	imgui.EndDisabled()

	// Profiles row: Save as profile + Apply profile combo.
	if v.preferences != nil {
		imgui.Dummy(imgui.Vec2{Y: 1 * s})
		imgui.BeginDisabledV(!focused || busy || v.project.task != nil || v.destination.conflict != nil)
		if profile, ok := v.chooseExportProfileWidth("Apply profile", halfW); ok {
			v.applyExportProfile(profile)
			v.profiles.status = "Applied profile " + profile.Name
		}
		imgui.SameLineV(0, 6*s)
		if imgui.ButtonV("Save profile…###export_save_profile", imgui.Vec2{X: halfW, Y: 0}) {
			v.profiles.name, v.profiles.validation = "", ""
			imgui.OpenPopupStr("Save export profile")
		}
		imgui.EndDisabled()
	}
}

func collisionPolicyLabel(policy exportfile.CollisionPolicy) string {
	switch policy {
	case exportfile.Ask:
		return "Ask"
	case exportfile.Overwrite:
		return "Overwrite"
	case exportfile.Skip:
		return "Skip"
	default:
		return "Rename"
	}
}
