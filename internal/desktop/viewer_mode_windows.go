package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/mediafiles"
	"video-editor/internal/shortcuts"
)

// viewerControls is the state of viewer mode: a large preview with a trim strip, opened from
// "Open with" or the View menu. It shares the player, the edit and the export with the editor,
// so switching modes keeps the video, the position and the trim.
type viewerControls struct {
	active   bool
	confirm  int // folder step waiting for the discard dialog: -1, 1, or 0 for none
	saveMenu bool
	saveMode domain.ExportMode
	// savedRevision is the edit revision sent to export by Save trim; stepping away from it needs no prompt.
	savedRevision uint64
	saveNotice    string

	scrubbing bool
	scrubAt   time.Duration
	handle    selectionEdge
	// stripMin and stripMax are the trim strip bounds from the last frame, for tests.
	stripMin, stripMax imgui.Vec2
	slots              []thumbnailSlot
	folder             viewerFolder

	tcPos               time.Duration
	tcValid             bool
	tcMain, tcFrac      string
	tcSubPos            time.Duration
	tcSubFrom           bool
	tcSub               string
	trimStart, trimEnd  time.Duration
	trimText            string
	counterIndex        int
	counterLen          int
	counterText         string
	titlePath, titleTxt string
}

// viewerFolder is the list of videos next to the open one, ordered by modification time.
type viewerFolder struct {
	path  string // source the list belongs to
	files []string
	index int
	// scan returns the result of the background folder read. The read is a single bounded
	// directory listing; its goroutine always finishes and sends into this buffered channel.
	scan chan viewerFolderScan
}

type viewerFolderScan struct {
	path  string
	files []string
	index int
}

const viewerStripHeight = 36

// enterViewerMode switches to the viewer layout. The edit, player and selection stay as they are.
func (v *Preview) enterViewerMode() {
	if v.viewer.saveMode == "" {
		v.viewer.saveMode = domain.Reencode
	}
	v.viewer.active = true
	v.timeline.dragging = false
	v.redrawNextFrame = true
	requestRedraw()
}

// openInEditor switches to the full editor with the same video, position and trim.
func (v *Preview) openInEditor() {
	vw := &v.viewer
	vw.active, vw.saveMenu, vw.confirm = false, false, 0
	v.endViewerGestures()
	v.layout.rebuild = true
	v.redrawNextFrame = true
	requestRedraw()
}

func (v *Preview) endViewerGestures() {
	vw := &v.viewer
	if vw.handle != selectionNone {
		v.segments.list.EndUpdate()
		vw.handle = selectionNone
	}
	if vw.scrubbing {
		vw.scrubbing, v.scrubbing, v.seekResume = false, false, false
		v.clearScrubRefine()
	}
}

// viewerTrim returns the kept range. editable is false when the edit has several clips, which
// only the editor can change.
func (v *Preview) viewerTrim() (start, end time.Duration, trimmed, editable bool) {
	duration := v.selection.rangeValue.duration
	switch {
	case v.segments.list.WholeSource():
		return 0, duration, false, true
	case v.segments.list.Len() == 1:
		start, end = v.segments.list.At(0)
		return start, end, true, true
	default:
		return 0, duration, false, false
	}
}

func (v *Preview) setViewerTrim(start, end time.Duration) bool {
	duration := v.selection.rangeValue.duration
	start, end = max(0, start), min(end, duration)
	if end <= start || duration <= 0 {
		return false
	}
	if v.segments.list.WholeSource() {
		if start == 0 && end == duration {
			return false
		}
		if v.setSelection(start, end) != nil {
			return false
		}
		return v.addSelection()
	}
	if v.segments.list.Len() != 1 {
		return false
	}
	v.segments.selected = 0
	return v.setSelection(start, end) == nil
}

func (v *Preview) markViewerTrim(isIn bool) {
	if !v.controlsAvailable() {
		return
	}
	start, end, _, editable := v.viewerTrim()
	if !editable {
		return
	}
	position := v.cursorPosition()
	duration := v.selection.rangeValue.duration
	if isIn {
		if position >= end {
			end = duration
		}
		v.setViewerTrim(position, end)
	} else {
		if position <= start {
			start = 0
		}
		v.setViewerTrim(start, position)
	}
}

// saveViewerTrim exports the trim with the chosen mode through the editor's export flow, which
// shows the save dialog, bound adjustments for lossless cuts, progress and errors.
func (v *Preview) saveViewerTrim() {
	vw := &v.viewer
	_, _, trimmed, editable := v.viewerTrim()
	if !trimmed || !editable || v.exportBusy() || v.queueActive() || v.picker != nil {
		return
	}
	v.setExportMode(vw.saveMode)
	if v.encoding.mode != vw.saveMode {
		vw.saveNotice = "Wait for the current export to finish."
		return
	}
	vw.saveNotice, vw.saveMenu = "", false
	vw.savedRevision = v.segments.list.Revision()
	l := &v.layout
	l.exportScopeSingle = false
	l.showExport, l.focusExport, l.exportAutoSave = true, true, true
	if vw.saveMode == domain.StreamCopy {
		v.prepareCopyForScope(true)
	} else {
		v.prepareEncode(true)
	}
}

// viewerPreciseText says what a Precise save does, naming the export settings it uses when they
// differ from the source.
func (v *Preview) viewerPreciseText() string {
	e := &v.encoding
	var changes []string
	if r := e.profile.Resolution; !r.Source() {
		changes = append(changes, fmt.Sprintf("%d×%d", r.Width, r.Height))
	}
	if e.fps != 0 {
		changes = append(changes, fmt.Sprintf("%d fps", e.fps))
	}
	if e.limitSize {
		changes = append(changes, "size limit")
	}
	if len(changes) == 0 {
		return "Frame-exact cut. Re-encodes the trim at the source resolution and frame rate; takes longer than Lossless."
	}
	return "Frame-exact cut. Re-encodes the trim with your export settings (" + strings.Join(changes, ", ") + "); change them in the editor."
}

// stepVideo opens the previous (-1) or next (1) video in the folder, asking first when the
// current trim or edit was not saved.
func (v *Preview) stepVideo(direction int) {
	vw := &v.viewer
	if v.closing || vw.confirm != 0 || !v.hasVideoStep(direction) {
		return
	}
	if v.unsavedEdits() && v.segments.list.Revision() != vw.savedRevision {
		vw.confirm = direction
		return
	}
	v.openFolderVideo(direction)
}

func (v *Preview) hasVideoStep(direction int) bool {
	f := &v.viewer.folder
	if f.path == "" || f.path != v.Source().Path || f.index < 0 {
		return false
	}
	next := f.index + direction
	return next >= 0 && next < len(f.files)
}

func (v *Preview) openFolderVideo(direction int) {
	f := &v.viewer.folder
	if !v.hasVideoStep(direction) {
		return
	}
	f.index += direction
	f.path = f.files[f.index]
	v.viewer.savedRevision = 0
	v.viewer.saveNotice = ""
	v.openVideo(f.path)
}

// syncViewerFolder lists the open video's folder in the background and keeps the position.
func (v *Preview) syncViewerFolder() {
	f := &v.viewer.folder
	if f.scan != nil {
		select {
		case result := <-f.scan:
			f.scan = nil
			if result.path == v.Source().Path {
				f.path, f.files, f.index = result.path, result.files, result.index
			}
		default:
		}
	}
	path := v.Source().Path
	if path == "" || path == f.path || f.scan != nil {
		return
	}
	for i, file := range f.files {
		if strings.EqualFold(file, path) {
			f.path, f.index = path, i
			return
		}
	}
	f.scan = make(chan viewerFolderScan, 1)
	go func(path string, results chan<- viewerFolderScan) {
		files, index, err := mediafiles.Siblings(path)
		if err != nil {
			files, index = nil, -1
		}
		results <- viewerFolderScan{path: path, files: files, index: index}
		C.host_wake()
	}(path, f.scan)
}

// drawViewerMode draws the whole window in viewer mode: top bar, video and trim panel.
func (v *Preview) drawViewerMode(viewport *imgui.Viewport) {
	vw := &v.viewer
	v.syncViewerFolder()
	v.timeline.syncAudioTracks(v.Source())
	v.waveforms.hide()
	v.timeline.focused = false
	v.drawTopBar(viewport, false)

	s := uiScale()
	work, origin := viewport.WorkSize(), viewport.WorkPos()
	imgui.SetNextWindowPos(origin)
	imgui.SetNextWindowSize(work)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, themeVec4(themeColBg, 1))
	flags := imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoDocking | imgui.WindowFlagsNoSavedSettings |
		imgui.WindowFlagsNoScrollbar | imgui.WindowFlagsNoScrollWithMouse | imgui.WindowFlagsNoBringToFrontOnFocus
	open := imgui.BeginV(winViewerModeID, nil, flags)
	imgui.PopStyleColor()
	imgui.PopStyleVarV(2)
	if open {
		panelH := float32(math.Round(float64(18*s + viewerStripHeight*s + 14*s + 34*s + 12*s)))
		stageH := max(1, work.Y-panelH)
		imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColViewerBg, 1))
		imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
		stage := imgui.BeginChildStrV("##viewer_stage", imgui.Vec2{X: work.X, Y: stageH}, 0, imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoScrollWithMouse)
		imgui.PopStyleVar()
		imgui.PopStyleColor()
		if stage {
			v.Draw()
			v.drawViewerArrows(imgui.WindowPos(), imgui.Vec2{X: work.X, Y: stageH})
		}
		imgui.EndChild()
		v.drawViewerTrimPanel(imgui.Vec2{X: origin.X, Y: origin.Y + stageH}, imgui.Vec2{X: work.X, Y: panelH})
	} else {
		v.endViewerGestures()
	}
	imgui.End()
	v.drawViewerDiscardDialog()
	if v.layout.showExport {
		v.drawExportWindow(viewport)
	}
	if v.queue.visible {
		v.drawQueue()
	}
	if vw.active {
		v.HandleTransportShortcuts()
		v.handleViewerShortcuts()
	}
}

func (v *Preview) handleViewerShortcuts() {
	if !v.editorShortcutsAvailable() {
		return
	}
	if v.shortcutPressed(shortcuts.PreviousVideo, true) {
		v.stepVideo(-1)
	} else if v.shortcutPressed(shortcuts.NextVideo, true) {
		v.stepVideo(1)
	}
}

// drawViewerArrows shows previous/next buttons on the stage edges while the pointer is over it.
func (v *Preview) drawViewerArrows(pos, size imgui.Vec2) {
	if !imgui.IsWindowHoveredV(imgui.HoveredFlagsAllowWhenBlockedByActiveItem) && !imgui.IsAnyItemActive() {
		return
	}
	s := uiScale()
	w, h := 40*s, 64*s
	y := pos.Y + (size.Y-h)*0.5
	b := &v.shortcuts.bindings
	for _, arrow := range [...]struct {
		direction int
		x         float32
		id        string
		tip       string
	}{
		{-1, pos.X + 16*s, "###viewer_previous", "Previous video (" + b.PreviousVideo.String() + ")"},
		{1, pos.X + size.X - 16*s - w, "###viewer_next", "Next video (" + b.NextVideo.String() + ")"},
	} {
		if !v.hasVideoStep(arrow.direction) {
			continue
		}
		imgui.SetCursorScreenPos(imgui.Vec2{X: arrow.x, Y: y})
		if imgui.InvisibleButton(arrow.id, imgui.Vec2{X: w, Y: h}) {
			v.stepVideo(arrow.direction)
		}
		hovered := imgui.IsItemHovered()
		alpha := float32(0.72)
		if hovered {
			alpha = 0.92
			imgui.SetTooltip(arrow.tip)
		}
		dl := imgui.WindowDrawList()
		dl.AddRectFilledV(imgui.Vec2{X: arrow.x, Y: y}, imgui.Vec2{X: arrow.x + w, Y: y + h}, themeU32(themeColBg, alpha), 3*s, 0)
		cx, cy, r := arrow.x+w*0.5, y+h*0.5, 5*s
		tip := cx - r*0.6*float32(-arrow.direction)
		back := cx + r*0.6*float32(-arrow.direction)
		col := themeU32(themeColText, 1)
		dl.AddLineArgs(imgui.Vec2{X: back, Y: cy - r}, imgui.Vec2{X: tip, Y: cy}, col, 2*s)
		dl.AddLineArgs(imgui.Vec2{X: tip, Y: cy}, imgui.Vec2{X: back, Y: cy + r}, col, 2*s)
	}
}

// drawViewerPanel draws the trim strip and the transport row under the video.
func (v *Preview) drawViewerTrimPanel(pos, size imgui.Vec2) {
	vw := &v.viewer
	s := uiScale()
	dl := imgui.WindowDrawList()
	dl.AddLine(pos, imgui.Vec2{X: pos.X + size.X, Y: pos.Y}, themeU32(themeColLine, 1))
	available := v.controlsAvailable()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	duration := v.selection.rangeValue.duration

	// Trim strip with thumbnails, kept range, handles, start point and playhead.
	stripMin := imgui.Vec2{X: pos.X + 16*s, Y: pos.Y + 18*s}
	stripMax := imgui.Vec2{X: pos.X + size.X - 16*s, Y: stripMin.Y + viewerStripHeight*s}
	stripW := stripMax.X - stripMin.X
	vw.stripMin, vw.stripMax = stripMin, stripMax
	project := func(at time.Duration) float32 {
		if duration <= 0 {
			return stripMin.X
		}
		return stripMin.X + stripW*float32(float64(at)/float64(duration))
	}
	unproject := func(x float32) time.Duration {
		if stripW <= 0 {
			return 0
		}
		fraction := min(1, max(0, float64((x-stripMin.X)/stripW)))
		return time.Duration(fraction * float64(duration))
	}
	dl.AddRectFilled(stripMin, stripMax, themeU32(themeColField, 1))
	if duration > 0 {
		v.drawViewerThumbnails(dl, stripMin, stripMax, duration)
	}
	start, end, trimmed, editable := v.viewerTrim()
	handleW := 10 * s
	if duration > 0 {
		inX, outX := project(start), project(end)
		if trimmed {
			dim := themeU32(themeColViewerBg, 0.72)
			dl.AddRectFilled(stripMin, imgui.Vec2{X: inX, Y: stripMax.Y}, dim)
			dl.AddRectFilled(imgui.Vec2{X: outX, Y: stripMin.Y}, stripMax, dim)
			dl.AddRectV(imgui.Vec2{X: inX, Y: stripMin.Y}, imgui.Vec2{X: outX, Y: stripMax.Y}, themeU32(themeColAccent, 1), 0, 2*s, 0)
		}
		if editable {
			for _, h := range [...]struct {
				edge selectionEdge
				x    float32
			}{{selectionIn, inX}, {selectionOut, outX}} {
				hMin := imgui.Vec2{X: h.x - handleW*0.5, Y: stripMin.Y - 2*s}
				hMax := imgui.Vec2{X: h.x + handleW*0.5, Y: stripMax.Y + 2*s}
				col := themeU32(themeColAccent, 1)
				if !trimmed {
					col = themeU32(themeColTextMuted, 1)
				}
				dl.AddRectFilledV(hMin, hMax, col, 2*s, 0)
				cy := (hMin.Y + hMax.Y) * 0.5
				dl.AddLineArgs(imgui.Vec2{X: h.x, Y: cy - 6*s}, imgui.Vec2{X: h.x, Y: cy + 6*s}, themeU32(themeColAccentText, 1), 2*s)
			}
		}
	}

	// Strip interaction: handles trim, everywhere else scrubs.
	imgui.SetCursorScreenPos(imgui.Vec2{X: stripMin.X - handleW, Y: stripMin.Y - 6*s})
	imgui.InvisibleButton("###viewer_strip", imgui.Vec2{X: stripW + handleW*2, Y: viewerStripHeight*s + 10*s})
	mouseX := imgui.MousePos().X
	if imgui.IsItemActivated() && available && focused && duration > 0 {
		switch {
		case editable && abs32(mouseX-project(start)) <= handleW:
			vw.handle = selectionIn
		case editable && abs32(mouseX-project(end)) <= handleW:
			vw.handle = selectionOut
		default:
			v.beginViewerScrub(unproject(mouseX))
		}
		if vw.handle != selectionNone {
			if v.segments.list.Len() == 1 {
				v.segments.list.BeginUpdate(0)
			}
			// Like the Windows viewer, the playhead follows the dragged handle so the frame at the
			// cut stays visible; playback pauses and stays paused after the drag.
			edge := start
			if vw.handle == selectionOut {
				edge = end
			}
			v.beginViewerScrub(edge)
			v.seekResume = false
		}
	}
	if imgui.IsItemHovered() && editable && (abs32(mouseX-project(start)) <= handleW || abs32(mouseX-project(end)) <= handleW) || vw.handle != selectionNone {
		imgui.SetMouseCursor(imgui.MouseCursorResizeEW)
	}
	if imgui.IsItemActive() && available && focused {
		at := unproject(mouseX)
		if vw.handle == selectionIn {
			if at < end && v.setViewerTrim(at, end) && v.segments.list.Len() == 1 {
				v.segments.list.BeginUpdate(0)
			}
			v.followViewerHandle()
		} else if vw.handle == selectionOut {
			if at > start && v.setViewerTrim(start, at) && v.segments.list.Len() == 1 {
				v.segments.list.BeginUpdate(0)
			}
			v.followViewerHandle()
		} else if vw.scrubbing && at != vw.scrubAt {
			vw.scrubAt = at
			v.scrubTo(at)
		} else if vw.scrubbing {
			v.refineScrub(at)
		}
	} else if vw.handle != selectionNone || vw.scrubbing {
		if vw.scrubbing {
			v.finishViewerScrub(vw.scrubAt)
		}
		v.endViewerGestures()
	}

	if duration > 0 {
		if v.showPlayStart() {
			if source, _, ok := v.timeline.index.SourceTime(v.playStart.at); ok {
				drawPlayStartMarker(dl, project(source), stripMin.Y-6*s, stripMax.Y+4*s)
			}
		}
		px := float32(math.Round(float64(project(v.cursorPosition()))))
		accent := themeU32(themeColAccent, 1)
		dl.AddLine(imgui.Vec2{X: px, Y: stripMin.Y - 6*s}, imgui.Vec2{X: px, Y: stripMax.Y + 4*s}, accent)
		hw := 4.5 * s
		dl.AddTriangleFilled(imgui.Vec2{X: px - hw, Y: stripMin.Y - 8*s}, imgui.Vec2{X: px + hw, Y: stripMin.Y - 8*s}, imgui.Vec2{X: px, Y: stripMin.Y - 2*s}, accent)
	}

	v.drawViewerTransport(imgui.Vec2{X: pos.X, Y: stripMax.Y + 14*s}, imgui.Vec2{X: size.X, Y: 34 * s}, start, end, trimmed, editable)
}

func abs32(x float32) float32 {
	if x < 0 {
		return -x
	}
	return x
}

func (v *Preview) beginViewerScrub(at time.Duration) {
	vw := &v.viewer
	playing := v.timelinePlaying()
	v.clearSequencePlayback()
	if playing {
		v.player.SetPaused(true)
	}
	v.seekResume, v.scrubbing, vw.scrubbing, vw.scrubAt = playing, true, true, at
	v.beginScrub()
	v.scrubTo(at)
}

// followViewerHandle moves the playhead to the dragged trim handle: the in point, or the out
// point, the same position Mark out uses.
func (v *Preview) followViewerHandle() {
	vw := &v.viewer
	start, end, _, _ := v.viewerTrim()
	edge := start
	if vw.handle == selectionOut {
		edge = end
	}
	if vw.scrubbing && edge != vw.scrubAt {
		vw.scrubAt = edge
		v.scrubTo(edge)
	} else if vw.scrubbing {
		v.refineScrub(edge)
	}
}

// finishViewerScrub lands exactly on the release position and resumes playback when the scrub
// interrupted it, inside the kept range through the editor's sequence playback.
func (v *Preview) finishViewerScrub(at time.Duration) {
	resume := v.seekResume
	v.scrubbing = false
	refined := v.scrubRefinedAt(at)
	v.clearScrubRefine()
	if refined && !resume {
		// Resting before the release already showed the exact frame there.
		return
	}
	if resume {
		v.movePlayStartToSource(at)
	}
	if _, clip, inside := v.timeline.index.TimelineTime(at); inside {
		v.seekTimelineSource(at, clip, resume)
		return
	}
	v.seekResume = false
	v.Seek(at)
}

func (v *Preview) drawViewerThumbnails(dl *imgui.DrawList, stripMin, stripMax imgui.Vec2, duration time.Duration) {
	vw := &v.viewer
	tileW := max(1, (stripMax.Y-stripMin.Y)*16/9)
	columns := min(maxTimelineThumbnails, max(1, int(math.Ceil(float64((stripMax.X-stripMin.X)/tileW)))))
	vw.slots = vw.slots[:0]
	width := (stripMax.X - stripMin.X) / float32(columns)
	for i := range columns {
		at := time.Duration((float64(i) + 0.5) / float64(columns) * float64(duration))
		vw.slots = append(vw.slots, thumbnailSlot{clip: 0, source: at})
	}
	v.updateTimelineThumbnails(vw.slots)
	for i, slot := range vw.slots {
		x1 := stripMin.X + width*float32(i)
		v.thumbnails.drawMosaicTile(dl, slot, x1, min(stripMax.X, x1+width), stripMin.Y, stripMax.Y)
	}
}

func (v *Preview) drawViewerTransport(pos, size imgui.Vec2, start, end time.Duration, trimmed, editable bool) {
	vw := &v.viewer
	s := uiScale()
	dl := imgui.WindowDrawList()
	available := v.controlsAvailable()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	duration := v.selection.rangeValue.duration

	// Left: source timecode, then the start point while playing or the duration.
	position := v.cursorPosition()
	valid := available && (v.state.HasPosition || v.seekFinish != 0 || v.scrubbing)
	if vw.tcMain == "" || vw.tcPos != position || vw.tcValid != valid {
		vw.tcPos, vw.tcValid = position, valid
		full := timecode(position, valid)
		if dot := strings.LastIndexByte(full, '.'); dot >= 0 {
			vw.tcMain, vw.tcFrac = full[:dot], full[dot:]
		} else {
			vw.tcMain, vw.tcFrac = full, ""
		}
	}
	from := v.showPlayStart()
	subPos := duration
	if from {
		if source, _, ok := v.timeline.index.SourceTime(v.playStart.at); ok {
			subPos = source
		}
	}
	if vw.tcSub == "" || vw.tcSubPos != subPos || vw.tcSubFrom != from {
		vw.tcSubPos, vw.tcSubFrom = subPos, from
		if from {
			vw.tcSub = "from " + timecode(subPos, true)
		} else {
			vw.tcSub = "/ " + timecode(subPos, duration > 0)
		}
	}
	x := pos.X + 16*s
	pushThemeFont(themeFontMonoBig, 17)
	mainSz := imgui.CalcTextSize(vw.tcMain)
	ty := pos.Y + (size.Y-mainSz.Y)*0.5
	dl.AddTextVec2(imgui.Vec2{X: x, Y: ty}, themeU32(themeColText, 1), vw.tcMain)
	fracSz := imgui.CalcTextSize(vw.tcFrac)
	dl.AddTextVec2(imgui.Vec2{X: x + mainSz.X, Y: ty}, themeU32(themeColTextDim, 1), vw.tcFrac)
	popThemeFont()
	pushThemeFont(themeFontMono, 11)
	subSz := imgui.CalcTextSize(vw.tcSub)
	dl.AddTextVec2(imgui.Vec2{X: x + mainSz.X + fracSz.X + 8*s, Y: ty + mainSz.Y - subSz.Y - 2*s}, themeU32(themeColTextDim, 1), vw.tcSub)
	popThemeFont()

	// Center: start, previous frame, play/stop, next frame, end.
	iconBtn, playW, gap, playGap := 28*s, 40*s, 2*s, 6*s
	clusterW := iconBtn*4 + playW + gap*2 + playGap*2
	cx := pos.X + (size.X-clusterW)*0.5
	iconY, playY := pos.Y+(size.Y-iconBtn)*0.5, pos.Y+(size.Y-32*s)*0.5
	imgui.BeginDisabledV(!available || !focused)
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###viewer_start", 0, themeU32(themeColTextMuted, 1)) {
		v.seekResume = false
		v.seekTimeline(0)
	}
	cx += iconBtn + gap
	imgui.PushItemFlag(imgui.ItemFlagsButtonRepeat, true)
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###viewer_prev_frame", 1, themeU32(themeColText, 1)) {
		v.stepEditor(-1)
	}
	imgui.PopItemFlag()
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Previous frame (" + v.shortcuts.bindings.PreviousFrame.String() + ")")
	}
	cx += iconBtn + playGap
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: playY})
	if drawWhitePlayButton("###viewer_play", available && v.timelinePlaying(), v.showPlayStart()) {
		v.playStop()
	}
	if imgui.IsItemHovered() {
		b := &v.shortcuts.bindings
		imgui.SetTooltip("Play / stop (" + b.PlayPause.String() + ")   Pause here (" + b.PauseHere.String() + ")")
	}
	cx += playW + playGap
	imgui.PushItemFlag(imgui.ItemFlagsButtonRepeat, true)
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###viewer_next_frame", 2, themeU32(themeColText, 1)) {
		v.stepEditor(1)
	}
	imgui.PopItemFlag()
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Next frame (" + v.shortcuts.bindings.NextFrame.String() + ")")
	}
	cx += iconBtn + gap
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransportIconButton("###viewer_end", 3, themeU32(themeColTextMuted, 1)) {
		v.seekResume = false
		v.seekTimeline(v.timelineDuration())
	}
	imgui.EndDisabled()

	// Listening volume: mute toggle and a neutral slider. It never changes the export.
	// It sits after the timecode, where the left side has room at every window width.
	cx = x + mainSz.X + fracSz.X + 8*s + subSz.X + 24*s
	volumeIcon, volumeColor := iconVolume, themeU32(themeColTextMuted, 1)
	if v.playback.Volume == 0 {
		volumeIcon, volumeColor = iconVolumeMute, themeU32(themeColText, 1)
	}
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: iconY})
	if drawTransparentButton("###viewer_mute", volumeIcon, imgui.Vec2{X: iconBtn, Y: iconBtn}, volumeColor, false) {
		v.toggleListeningMute()
	}
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Mute or unmute (listening only; exports keep their audio)")
	}
	cx += iconBtn + 4*s
	sliderW := 90 * s
	sliderH := 16 * s
	imgui.SetCursorScreenPos(imgui.Vec2{X: cx, Y: pos.Y + (size.Y-sliderH)*0.5})
	volume := float32(v.playback.Volume)
	if drawNeutralSlider("###viewer_volume", &volume, 0, 100, sliderW, 12*s, 0) {
		v.setListeningVolume(int(math.Round(float64(volume))), false)
	}
	if imgui.IsItemDeactivated() {
		v.setListeningVolume(v.playback.Volume, true)
	}
	if imgui.IsItemHovered() || imgui.IsItemActive() {
		imgui.SetTooltip(fmt.Sprintf("Volume %d%%", v.playback.Volume))
	}

	// Right: trim range, Mark in / Mark out, and the Save trim split button.
	pushThemeFont(themeFontUIBold, 13)
	saveW := imgui.CalcTextSize("Save trim").X + 22*s
	popThemeFont()
	menuW := 26 * s
	btnH := 28 * s
	rx := pos.X + size.X - 16*s - menuW
	by := pos.Y + (size.Y-btnH)*0.5
	canSave := available && focused && trimmed && editable && !v.exportBusy() && !v.queueActive()
	imgui.BeginDisabledV(!canSave)
	imgui.SetCursorScreenPos(imgui.Vec2{X: rx, Y: by})
	if accentButton(iconChevronDown+"###viewer_save_options", imgui.Vec2{X: menuW, Y: btnH}) {
		vw.saveMenu = !vw.saveMenu
		vw.saveNotice = ""
	}
	optionsMin := imgui.Vec2{X: rx, Y: by}
	rx -= saveW + 1*s
	imgui.SetCursorScreenPos(imgui.Vec2{X: rx, Y: by})
	if accentButton("Save trim###viewer_save", imgui.Vec2{X: saveW, Y: btnH}) {
		v.saveViewerTrim()
	}
	imgui.EndDisabled()
	if !editable && imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
		imgui.SetTooltip("This edit has several clips. Open it in the editor to change or export it.")
	} else if !trimmed && imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
		imgui.SetTooltip("Mark in and out, or drag the strip handles, to trim.")
	}
	rx -= 12 * s
	imgui.BeginDisabledV(!available || !focused || !editable)
	for _, mark := range [...]struct {
		label, id string
		in        bool
	}{{"Mark out", "###viewer_mark_out", false}, {"Mark in", "###viewer_mark_in", true}} {
		w := imgui.CalcTextSize(mark.label).X + 18*s
		rx -= w
		imgui.SetCursorScreenPos(imgui.Vec2{X: rx, Y: pos.Y + (size.Y-26*s)*0.5})
		if drawFilledButton(mark.id, mark.label, imgui.Vec2{X: w, Y: 26 * s}) {
			v.markViewerTrim(mark.in)
		}
		rx -= 4 * s
	}
	imgui.EndDisabled()
	if trimmed {
		if vw.trimText == "" || vw.trimStart != start || vw.trimEnd != end {
			vw.trimStart, vw.trimEnd = start, end
			vw.trimText = fmt.Sprintf("%s – %s · %.3f s", shortTimecode(start), shortTimecode(end), (end - start).Seconds())
		}
		pushThemeFont(themeFontMono, 11)
		tw := imgui.CalcTextSize(vw.trimText)
		rx -= tw.X + 8*s
		dl.AddTextVec2(imgui.Vec2{X: rx, Y: pos.Y + (size.Y-tw.Y)*0.5}, themeU32(themeColTextMuted, 1), vw.trimText)
		popThemeFont()
	}

	if vw.saveMenu {
		v.drawViewerSaveMenu(optionsMin)
	}
}

// shortTimecode drops the hours when they are zero.
func shortTimecode(value time.Duration) string {
	text := timecode(value, true)
	return strings.TrimPrefix(text, "00:")
}

func (v *Preview) drawViewerSaveMenu(anchor imgui.Vec2) {
	vw := &v.viewer
	s := uiScale()
	width := 360 * s
	imgui.SetNextWindowPosV(imgui.Vec2{X: anchor.X + 26*s, Y: anchor.Y - 8*s}, imgui.CondAlways, imgui.Vec2{X: 1, Y: 1})
	imgui.SetNextWindowSize(imgui.Vec2{X: width, Y: 0})
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 12 * s, Y: 12 * s})
	flags := imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoDocking | imgui.WindowFlagsNoSavedSettings | imgui.WindowFlagsAlwaysAutoResize
	open := imgui.BeginV("###viewer_save_menu", nil, flags)
	imgui.PopStyleVar()
	if open {
		if imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) || imgui.IsMouseClickedBool(imgui.MouseButtonLeft) && !imgui.IsWindowHoveredV(imgui.HoveredFlagsRootAndChildWindows) && !imgui.IsAnyItemHovered() {
			vw.saveMenu = false
		}
		drawSectionLabel("HOW TO SAVE THE TRIM")
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
		lossless := "Instant, no re-encoding. The cut snaps to the nearest keyframes."
		if interval := v.Source().KeyframeInterval; interval > 0 {
			lossless = fmt.Sprintf("Instant, no re-encoding. The cut snaps to keyframes, up to %.1f s from your marks in this video.", interval.Seconds())
		}
		// Hybrid stays in the editor: it copies the video and only re-encodes audio, so it needs
		// cuts on verified keyframes and adds nothing to a plain trim.
		for _, mode := range [...]struct {
			mode           domain.ExportMode
			id, title, sub string
			blocked        bool
			reason         string
		}{
			{domain.Reencode, "###viewer_mode_precise", "Precise (recommended)", v.viewerPreciseText(), false, ""},
			{domain.StreamCopy, "###viewer_mode_lossless", "Lossless", lossless, false, ""},
		} {
			if drawRadioCard(mode.id, mode.title, mode.sub, vw.saveMode == mode.mode, mode.blocked, mode.reason) && !mode.blocked {
				vw.saveMode = mode.mode
				vw.saveNotice = ""
			}
			imgui.Dummy(imgui.Vec2{Y: 4 * s})
		}
		if vw.saveNotice != "" {
			drawNoticeCard(vw.saveNotice, themeColWarn)
			imgui.Dummy(imgui.Vec2{Y: 4 * s})
		}
		if drawTransparentButton("###viewer_more_export", "More export options in the editor…", imgui.Vec2{}, themeU32(themeColTextMuted, 1), false) {
			vw.saveMenu = false
			v.openInEditor()
			v.layout.showExport, v.layout.focusExport = true, true
		}
	}
	imgui.End()
}

func (v *Preview) drawViewerDiscardDialog() {
	vw := &v.viewer
	const popup = "Discard the trim?###viewer_discard"
	if vw.confirm != 0 && !imgui.IsPopupOpenStr(popup) {
		imgui.OpenPopupStr(popup)
	}
	s := uiScale()
	imgui.SetNextWindowSize(imgui.Vec2{X: 400 * s, Y: 0})
	if !imgui.BeginPopupModalV(popup, nil, imgui.WindowFlagsNoResize|imgui.WindowFlagsAlwaysAutoResize) {
		return
	}
	start, end, trimmed, _ := v.viewerTrim()
	if trimmed {
		imgui.TextWrapped(fmt.Sprintf("You marked a %.3f s trim on this video and haven't saved it. Opening another video discards it.", (end - start).Seconds()))
	} else {
		imgui.TextWrapped("This video has unsaved edits. Opening another video discards them.")
	}
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	if drawFilledButton("###viewer_discard_cancel", "Cancel", imgui.Vec2{}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		vw.confirm = 0
		imgui.CloseCurrentPopup()
	}
	imgui.SameLineV(0, 6*s)
	if drawFilledButton("###viewer_discard_confirm", "Discard", imgui.Vec2{}) {
		direction := vw.confirm
		vw.confirm = 0
		imgui.CloseCurrentPopup()
		v.openFolderVideo(direction)
	}
	if trimmed {
		imgui.SameLineV(0, 6*s)
		if accentButton("Save trim…###viewer_discard_save", imgui.Vec2{}) {
			vw.confirm = 0
			imgui.CloseCurrentPopup()
			vw.saveMenu = true
		}
	}
	imgui.EndPopup()
}

// viewerTitle returns the window title shown in viewer mode: the file name and its place in
// the folder.
func (v *Preview) viewerTitle() (name, counter string) {
	vw := &v.viewer
	path := v.Source().Path
	if path != vw.titlePath {
		vw.titlePath, vw.titleTxt = path, filepath.Base(path)
	}
	f := &vw.folder
	index, total := -1, 0
	if f.path == path {
		index, total = f.index, len(f.files)
	}
	if index != vw.counterIndex || total != vw.counterLen || vw.counterText == "" && total > 0 {
		vw.counterIndex, vw.counterLen = index, total
		vw.counterText = ""
		if index >= 0 && total > 0 {
			vw.counterText = fmt.Sprintf("%d of %d", index+1, total)
		}
	}
	return vw.titleTxt, vw.counterText
}

// drawViewerTopActions draws "Open in editor" and the More menu, right to left, ending at right.
func (v *Preview) drawViewerTopActions(right, barBottom, y, height float32, record func()) float32 {
	s := uiScale()
	moreW := 28 * s
	right -= moreW
	imgui.SetCursorScreenPos(imgui.Vec2{X: right, Y: y})
	const popup = "##popup_viewer_more"
	if drawTransparentButton("###viewer_more", "···", imgui.Vec2{X: moreW, Y: height}, themeU32(themeColTextMuted, 1), imgui.IsPopupOpenStr(popup)) {
		imgui.OpenPopupStr(popup)
	}
	record()
	imgui.SetNextWindowPosV(imgui.Vec2{X: right + moreW, Y: barBottom}, imgui.CondAlways, imgui.Vec2{X: 1})
	if imgui.BeginPopup(popup) {
		if imgui.MenuItemBool("Open Video…###viewer_menu_open") {
			v.RequestOpen()
		}
		if imgui.MenuItemBool("Open in editor###viewer_menu_editor") {
			v.openInEditor()
		}
		imgui.Separator()
		if imgui.MenuItemBool("Preferences…###viewer_menu_prefs") {
			v.openPreferencesTab(v.layout.prefsTab)
		}
		imgui.EndPopup()
	}
	right = v.drawUpdateChip(right, y, height, record)
	right -= 6 * s
	label := "Open in editor"
	w := imgui.CalcTextSize(label).X + 20*s
	right -= w
	imgui.SetCursorScreenPos(imgui.Vec2{X: right, Y: y})
	if drawFilledButton("###viewer_open_editor", label, imgui.Vec2{X: w, Y: height}) {
		v.openInEditor()
	}
	record()
	return right
}
