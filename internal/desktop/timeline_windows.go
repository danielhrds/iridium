package desktop

import (
	"fmt"
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/editing"
)

const timelineScrubRefineDelay = 100 * time.Millisecond

type timelineControls struct {
	index           editing.Timeline
	viewport        timelineViewport
	dragging        bool
	scrubMovedAt    time.Time
	scrubRefined    bool
	scrubRefinedPos time.Duration
	scrubTimer      *time.Timer
	focused         bool
	wholeSelected   bool
	escapeHandled   bool
	revision        uint64
	mark            timelineMark
	markDrag        timelineMarkDrag
	trimDrag        timelineTrimDrag
	first           int
	last            int
	rulerMin        imgui.Vec2
	rulerMax        imgui.Vec2
	slots           []thumbnailSlot
	audioGeneration uint64
	audioPath       string
	audioTracks     []timelineAudioTrack
	cacheSource     timelineCacheSource
	audioAligned    bool
	audioMonitor    int
	previewAudio    previewAudioRevision
	audioRequest    uint64
	audioMenu       audioClipMenu
	detachMenu      detachAudioMenu
}

func (v *Preview) syncTimeline() {
	v.syncImportedAudio()
	u := &v.timeline
	u.index.Sync(&v.segments.list, v.selection.rangeValue.duration)
	if revision := v.segments.list.Revision(); u.revision != revision || u.mark.end > u.index.Duration() {
		u.revision = revision
		u.mark, u.markDrag, u.trimDrag = timelineMark{}, timelineMarkDrag{}, timelineTrimDrag{}
		u.wholeSelected = false
	}
}

func (v *Preview) seekTimeline(position time.Duration) {
	if v.controlsAvailable() {
		v.seekTimelineAt(position, v.timelinePlaying())
	}
}

func (v *Preview) seekTimelineAt(position time.Duration, resume bool) {
	if position >= v.timeline.index.Duration() && v.timelineDuration() > v.timeline.index.Duration() {
		v.setAudioTail(position, resume, time.Now())
		return
	}
	source, clip, ok := v.timeline.index.SourceTime(position)
	if ok {
		v.seekTimelineSource(source, clip, resume)
	}
}

func (v *Preview) clearTimelineScrubRefine() {
	u := &v.timeline
	if u.scrubTimer != nil {
		u.scrubTimer.Stop()
		u.scrubTimer = nil
	}
	u.scrubMovedAt, u.scrubRefined, u.scrubRefinedPos = time.Time{}, false, 0
}

func (v *Preview) finishTimelineScrub(source time.Duration, clip int) {
	u := &v.timeline
	u.dragging, v.scrubbing = false, false
	refined := u.scrubRefined && u.scrubRefinedPos == source
	v.clearTimelineScrubRefine()
	if v.inAudioTail() && clip < 0 {
		v.setAudioTail(v.importedAudio.tail.position, v.seekResume, time.Now())
		return
	}
	atEnd := clip >= 0 && source == u.index.At(clip).SourceEnd
	if refined && !v.inAudioTail() && (v.segments.list.WholeSource() && v.timelineDuration() == u.index.Duration() || !v.seekResume && !atEnd) {
		v.updateTransport()
		return
	}
	v.seekTimelineSource(source, clip, v.seekResume)
}

func (v *Preview) seekTimelineSource(source time.Duration, clip int, resume bool) {
	if !v.controlsAvailable() {
		v.seekResume = false
		return
	}
	atEnd := clip >= 0 && source == v.timeline.index.At(clip).SourceEnd
	if v.segments.list.WholeSource() && v.timelineDuration() == v.timeline.index.Duration() && !v.inAudioTail() {
		v.Seek(source)
		return
	}
	v.seekResume = false
	if resume && clip >= 0 && !atEnd && v.startSequenceClip(clip, source) {
		return
	}
	if resume {
		v.player.SetPaused(true)
	}
	if v.Seek(source) != 0 && atEnd {
		v.sequence = sequencePlayback{revision: v.segments.list.Revision(), ended: true}
	}
}

func (v *Preview) DrawTimeline() {
	v.syncTimeline()
	u := &v.timeline
	u.escapeHandled = false
	duration := v.timelineDuration()
	span := u.viewport.span(duration)
	available := v.controlsAvailable() && v.state.Seekable && duration > 0 && u.index.Err() == nil
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	imgui.TextUnformatted(fmt.Sprintf("%d clips  |  %s", u.index.Len(), timecode(duration, duration > 0)))
	imgui.SameLine()
	zoom := float32(u.viewport.zoom)
	maximumZoom := float32(max(1, float64(duration)/float64(time.Millisecond)))
	imgui.SetNextItemWidth(imgui.FrameHeight() * 6)
	imgui.BeginDisabledV(duration <= 0)
	if imgui.SliderFloatV("Zoom", &zoom, 1, maximumZoom, "%.1fx", imgui.SliderFlagsLogarithmic|imgui.SliderFlagsNoInput) {
		u.viewport.setZoom(float64(zoom), .5, duration)
		span = u.viewport.span(duration)
	}
	imgui.SameLine()
	if imgui.Button("Show all") {
		u.viewport = timelineViewport{zoom: 1}
		span = u.viewport.span(duration)
	}
	imgui.EndDisabled()
	v.drawAudioMonitor()
	if v.importedAudio.previewError != "" {
		imgui.TextWrapped("Imported audio preview: " + v.importedAudio.previewError)
	}
	if v.importedAudio.errorText != "" {
		imgui.TextWrapped(v.importedAudio.errorText)
	}
	if v.state.AudioError != "" {
		imgui.TextWrapped("Audio preview: " + v.state.AudioError)
	}
	if label, _, show, _ := v.proxyHintLabels(); show {
		imgui.TextDisabled(label)
		imgui.SameLine()
		if imgui.SmallButton("Generate proxy…") {
			v.prepareProxy()
		}
		imgui.SameLine()
		if imgui.SmallButton("Dismiss") {
			v.proxy.hintDismissed = true
		}
	}
	imgui.Separator()
	origin := imgui.CursorScreenPos()
	width := max(1, imgui.ContentRegionAvail().X)
	labelWidth := imgui.CalcTextSize("V1 Video").X + imgui.FrameHeight()
	var muteWidth, gainWidth float32
	if len(u.audioTracks) > 0 {
		muteWidth = imgui.CalcTextSize("Muted").X + 10
		gainWidth = imgui.CalcTextSize("-60 dB").X + 10
		labelWidth = max(labelWidth+muteWidth+gainWidth, min(width/3, imgui.FrameHeight()*12))
	}
	left := origin.X + labelWidth
	muteLeft := left - muteWidth
	gainLeft := muteLeft - gainWidth
	trackWidth := max(1, width-labelWidth)
	rulerHeight := imgui.FrameHeight() * 1.5
	markHeight := imgui.FrameHeight()
	trackHeight := imgui.FrameHeight() * 4
	markTop := origin.Y + rulerHeight
	trackTop := markTop + markHeight
	videoBottom := trackTop + trackHeight
	audio := timelineAudioRows{top: videoBottom, height: imgui.FrameHeight() * 1.5}
	rowCount := len(u.audioTracks) + len(v.importedAudio.tracks)
	height := audio.y(rowCount) - origin.Y
	imgui.InvisibleButton("##timeline surface", imgui.Vec2{X: width, Y: height})
	hovered, active := imgui.IsItemHovered(), imgui.IsItemActive()
	activated := imgui.IsItemActivated()
	if hovered && imgui.IsMouseClickedBoolV(imgui.MouseButtonRight, false) {
		imgui.SetWindowFocus()
	}
	u.focused = imgui.IsWindowFocused()
	visible := imgui.IsItemVisible()
	mouse := imgui.MousePos()
	u.rulerMin, u.rulerMax = imgui.Vec2{X: left, Y: origin.Y}, imgui.Vec2{X: left + trackWidth, Y: origin.Y + rulerHeight}
	if hovered {
		if available && mouse.X >= left && mouse.Y < markTop {
			imgui.SetTooltip("Drag for a quick preview. Release to seek precisely.")
		}
		imgui.SetItemKeyOwner(imgui.KeyMouseWheelY)
		imgui.SetItemKeyOwner(imgui.KeyMouseWheelX)
		io := imgui.CurrentIO()
		wheel, horizontal := io.MouseWheel(), io.MouseWheelH()
		if focused && (wheel != 0 || horizontal != 0) {
			overAudio := mouse.Y >= videoBottom && rowCount > 0
			if overAudio && !io.KeyCtrl() && wheel != 0 && horizontal == 0 && imgui.ScrollMaxY() > 0 {
				imgui.SetScrollYFloat(max(0, imgui.ScrollY()-wheel*audio.height))
			} else if available && io.KeyCtrl() {
				u.viewport.setZoom(u.viewport.zoom*math.Pow(1.25, float64(wheel)), float64((mouse.X-left)/trackWidth), duration)
				span = u.viewport.span(duration)
			} else if available {
				u.viewport.start -= time.Duration(float64(span) * float64(wheel+horizontal) / 5)
				span = u.viewport.span(duration)
			}
		}
	}
	project := func(position time.Duration) float32 {
		if span <= 0 {
			return left
		}
		return left + float32(float64(position-u.viewport.start)/float64(span))*trackWidth
	}
	position := u.viewport.position(float64((mouse.X-left)/trackWidth), duration)
	v.handleTimelineAudio(audio, mouse, gainLeft, muteLeft, left, position, hovered && available && focused, activated)
	v.handleVideoAudioDetach(mouse, trackTop, videoBottom, left, position, hovered && available && focused)
	v.handleImportedAudio(audio, mouse, left, position, hovered, activated, available && focused && !v.exportBusy(), project)
	edge, clipIndex := selectionNone, -1
	if (hovered || activated) && available && focused && mouse.X >= left {
		radius := imgui.FrameHeight() / 3
		if mouse.Y >= trackTop && mouse.Y < videoBottom {
			if _, index, ok := u.index.SourceTime(position); ok {
				clipIndex = index
				clip := u.index.At(index)
				x1, x2 := project(clip.Start), project(clip.End)
				edge = timelineEdgeAt(mouse.X, x1, x2, min(radius, (x2-x1)/3))
			}
		} else if mouse.Y >= markTop && mouse.Y < trackTop && u.mark.active() {
			edge = timelineEdgeAt(mouse.X, project(u.mark.start), project(u.mark.end), radius)
		}
	}
	if available && focused && activated && mouse.X >= left {
		if mouse.Y >= markTop && mouse.Y < videoBottom || mouse.Y >= videoBottom && mouse.Y < audio.y(len(u.audioTracks)) {
			v.importedAudio.selected = 0
		}
		switch {
		case mouse.Y < markTop:
			v.seekTarget = v.cursorPosition()
			v.seekResume = v.seekResume || v.timelinePlaying()
			v.clearSequencePlayback()
			v.clearTimelineScrubRefine()
			v.scrubbing, u.dragging = true, true
			v.player.SetPaused(true)
		case mouse.Y < trackTop:
			u.beginMark(min(position, u.index.Duration()), edge)
		case clipIndex >= 0:
			if edge != selectionNone {
				u.beginTrim(position, clipIndex, edge)
			} else if v.segments.list.WholeSource() {
				u.wholeSelected = true
			} else {
				v.loadSegment(clipIndex)
				v.followSelectionEdge(selectionIn)
			}
		}
	}
	if v.updateTimelineGesture(min(position, u.index.Duration()), active, available && focused) {
		duration = v.timelineDuration()
		span = u.viewport.span(duration)
	}
	if edge != selectionNone || u.markDrag.active && u.markDrag.edge != selectionNone || u.trimDrag.edge != selectionNone {
		imgui.SetMouseCursor(imgui.MouseCursorResizeEW)
	}
	if u.dragging {
		source, clip, mapped := u.index.SourceTime(position)
		tail := position >= u.index.Duration() && duration > u.index.Duration()
		if available && focused && active && imgui.IsMouseDown(imgui.MouseButtonLeft) {
			if tail {
				v.clearTimelineScrubRefine()
				v.importedAudio.tail = audioTail{active: true, position: position}
			} else if mapped && (v.inAudioTail() || source != v.seekTarget && imgui.IsMouseDragging(imgui.MouseButtonLeft)) {
				v.importedAudio.tail = audioTail{}
				if id := v.player.SeekApproximate(source); id != 0 {
					v.trackSeek(id, source)
					v.clearTimelineScrubRefine()
					u.scrubMovedAt = time.Now()
					// One-shot wake while dragging only; stopped on next move, refine, or release.
					u.scrubTimer = time.AfterFunc(timelineScrubRefineDelay, requestRedraw)
				}
			} else if mapped && !u.scrubRefined && !u.scrubMovedAt.IsZero() && time.Since(u.scrubMovedAt) >= timelineScrubRefineDelay {
				if v.Seek(source) != 0 {
					if u.scrubTimer != nil {
						u.scrubTimer.Stop()
						u.scrubTimer = nil
					}
					u.scrubRefined = true
					u.scrubRefinedPos = source
				}
			}
		} else if available && focused && tail && imgui.IsMouseReleased(imgui.MouseButtonLeft) {
			v.importedAudio.tail = audioTail{active: true, position: position}
			v.finishTimelineScrub(0, -1)
		} else if available && focused && mapped && imgui.IsMouseReleased(imgui.MouseButtonLeft) {
			v.finishTimelineScrub(source, clip)
		} else {
			v.finishTimelineScrub(v.seekTarget, -1)
		}
	}
	draw := imgui.WindowDrawList()
	draw.PushClipRectV(origin, imgui.Vec2{X: origin.X + width, Y: origin.Y + height}, true)
	draw.AddRectFilled(origin, imgui.Vec2{X: origin.X + width, Y: origin.Y + height}, imgui.ColorU32Col(imgui.ColFrameBg))
	draw.AddTextVec2(imgui.Vec2{X: origin.X, Y: markTop + 2}, imgui.ColorU32Col(imgui.ColText), "In / Out")
	draw.AddTextVec2(imgui.Vec2{X: origin.X, Y: trackTop + imgui.FrameHeight()}, imgui.ColorU32Col(imgui.ColText), "V1 Video")
	var audioColor uint32
	if len(u.audioTracks) > 0 {
		audio.clip(draw.ClipRectMin().Y, draw.ClipRectMax().Y, len(u.audioTracks))
		if audio.first < audio.last {
			v.drawTimelineAudioLabels(draw, audio, origin.X, gainLeft, muteLeft, left, origin.X+width)
			audioColor = imgui.ColorU32Col(imgui.ColHeaderHovered)
		}
	}
	v.updateTimelineWaveforms(audio, span)
	draw.PushClipRectV(imgui.Vec2{X: left, Y: origin.Y}, imgui.Vec2{X: left + trackWidth, Y: origin.Y + height}, true)
	if span > 0 {
		spacing := imgui.CalcTextSize("00:00:00.000000").X + imgui.FrameHeight()
		step := timelineTickStep(max(1, time.Duration(float64(span)*float64(spacing/trackWidth))))
		end := u.viewport.start + span
		firstTick := u.viewport.start / step * step
		for tick := firstTick; tick <= end; {
			x := project(tick)
			draw.AddLine(imgui.Vec2{X: x, Y: origin.Y + rulerHeight - 5}, imgui.Vec2{X: x, Y: origin.Y + height}, imgui.ColorU32Col(imgui.ColBorder))
			label := timecode(tick, true)
			if step < time.Millisecond {
				label = boundaryTimecode(tick)
			}
			if x >= left && x+imgui.CalcTextSize(label).X+3 <= left+trackWidth {
				draw.AddTextVec2(imgui.Vec2{X: x + 3, Y: origin.Y + 3}, imgui.ColorU32Col(imgui.ColTextDisabled), label)
			}
			if step > end-tick {
				break
			}
			tick += step
		}
	}
	draw.AddRectFilled(imgui.Vec2{X: left, Y: markTop}, imgui.Vec2{X: left + trackWidth, Y: trackTop}, imgui.ColorU32Col(imgui.ColFrameBgHovered))
	if u.mark.active() {
		in, out := project(u.mark.start), project(u.mark.end)
		draw.AddRectFilled(imgui.Vec2{X: in, Y: markTop}, imgui.Vec2{X: out, Y: trackTop}, imgui.ColorU32Col(imgui.ColHeaderActive))
		for _, x := range [...]float32{in, out} {
			draw.AddLineArgs(imgui.Vec2{X: x, Y: markTop}, imgui.Vec2{X: x, Y: trackTop}, imgui.ColorU32Col(imgui.ColText), 2)
		}
	}
	u.first, u.last = u.index.Visible(u.viewport.start, u.viewport.start+span)
	u.slots = u.slots[:0]
	if available && visible && videoBottom > draw.ClipRectMin().Y && trackTop < draw.ClipRectMax().Y {
		tileWidth := imgui.FrameHeight() * 4.5
		u.slots = timelineThumbnailSlots(u.slots, &u.index, u.viewport.start, span, max(1, int(trackWidth/tileWidth)))
	}
	v.updateTimelineThumbnails(u.slots)
	slots := u.slots
	for index := u.first; index < u.last; index++ {
		clip := u.index.At(index)
		x1, x2 := max(left, project(clip.Start)), min(left+trackWidth, project(clip.End))
		top, bottom := trackTop+4, videoBottom-4
		audio.drawClip(draw, x1+1, max(x1+1, x2-1), audioColor)
		color := imgui.ColHeader
		if v.segments.list.WholeSource() && u.wholeSelected || !v.segments.list.WholeSource() && index == v.segments.selected {
			color = imgui.ColHeaderActive
		}
		draw.AddRectFilled(imgui.Vec2{X: x1 + 1, Y: top}, imgui.Vec2{X: max(x1+1, x2-1), Y: bottom}, imgui.ColorU32Col(color))
		draw.PushClipRectV(imgui.Vec2{X: x1 + 3, Y: top}, imgui.Vec2{X: max(x1+3, x2-3), Y: bottom}, true)
		for len(slots) > 0 && slots[0].clip == index {
			slot := slots[0]
			v.thumbnails.draw(draw, slot, project(slot.start)+3, project(slot.end)-3, top+imgui.FrameHeight(), bottom-3)
			slots = slots[1:]
		}
		label := fmt.Sprintf("Clip %d", index+1)
		if x2-x1 > imgui.CalcTextSize(label+"  00:00:00.000 - 00:00:00.000").X+10 {
			label += "  " + timecode(clip.SourceStart, true) + " - " + timecode(clip.SourceEnd, true)
		}
		draw.AddTextVec2(imgui.Vec2{X: x1 + 5, Y: top + 4}, imgui.ColorU32Col(imgui.ColText), label)
		draw.PopClipRect()
	}
	v.waveforms.draw(draw, u, audio, left, trackWidth, project)
	v.drawMutedAudio(draw, audio, left, left+trackWidth, project)
	v.drawDetachedAudio(draw, audio, left, left+trackWidth, project)
	v.drawImportedAudioClips(draw, audio, left, left+trackWidth, project)
	if drag := u.trimDrag; drag.edge != selectionNone {
		at := drag.clip.Start
		if drag.edge == selectionIn {
			at += drag.target - drag.clip.SourceStart
		} else {
			at = drag.clip.End + (drag.target - drag.clip.SourceEnd)
		}
		x := project(at)
		draw.AddLineArgs(imgui.Vec2{X: x, Y: trackTop}, imgui.Vec2{X: x, Y: videoBottom}, imgui.ColorU32Col(imgui.ColText), 2)
	}
	position, onTimeline := v.editorTimelinePosition()
	if onTimeline {
		x := project(position)
		draw.AddLine(imgui.Vec2{X: x, Y: origin.Y}, imgui.Vec2{X: x, Y: origin.Y + height}, imgui.ColorU32Col(imgui.ColPlotHistogram))
		draw.AddTriangleFilled(imgui.Vec2{X: x - 4, Y: origin.Y}, imgui.Vec2{X: x + 4, Y: origin.Y}, imgui.Vec2{X: x, Y: origin.Y + 6}, imgui.ColorU32Col(imgui.ColPlotHistogram))
	}
	draw.PopClipRect()
	draw.PopClipRect()
	imgui.BeginDisabledV(duration <= span)
	pan := float32(0)
	if duration > span {
		pan = float32(float64(u.viewport.start) / float64(duration-span))
	}
	imgui.SetNextItemWidth(-1)
	if imgui.SliderFloatV("##timeline scroll", &pan, 0, 1, "", imgui.SliderFlagsNoInput) {
		u.viewport.start = time.Duration(float64(duration-span) * float64(pan))
	}
	imgui.EndDisabled()
	if u.mark.active() {
		imgui.TextUnformatted("In " + boundaryTimecode(u.mark.start) + "  Out " + boundaryTimecode(u.mark.end))
	} else {
		imgui.TextUnformatted(timecode(u.viewport.start, duration > 0) + " - " + timecode(u.viewport.start+span, duration > 0))
	}
	if hovered {
		switch {
		case u.trimDrag.edge != selectionNone:
			imgui.SetTooltip("Source " + boundaryTimecode(u.trimDrag.target))
		case mouse.Y < markTop:
			imgui.SetTooltip("Drag the ruler to seek. Wheel: scroll. Ctrl+wheel: zoom.")
		case mouse.Y < trackTop:
			imgui.SetTooltip("Drag to mark In/Out. " + v.shortcuts.bindings.Delete.String() + " removes the interval. Escape clears it.")
		case mouse.Y >= videoBottom:
			index := int((mouse.Y - videoBottom) / audio.height)
			if index < len(u.audioTracks) && imgui.BeginTooltip() {
				imgui.TextUnformatted(u.audioTracks[index].detail)
				if mouse.X >= muteLeft && mouse.X < left {
					imgui.TextUnformatted("Click to toggle mute for the entire track.")
				} else if mouse.X >= gainLeft && mouse.X < muteLeft {
					imgui.TextUnformatted("Click to adjust track gain.")
				} else if mouse.X >= left {
					imgui.TextUnformatted("Right-click to change clip gain or mute.")
				}
				imgui.EndTooltip()
			}
		default:
			imgui.SetTooltip("Click a clip to select it. Drag an edge to trim. S splits at the playhead.")
		}
	}
	if u.index.Err() != nil {
		imgui.TextWrapped(u.index.Err().Error())
	} else if v.segments.list.Empty() && duration == 0 {
		imgui.TextDisabled("Timeline is empty. Add a selection or undo the deletion.")
	} else if available && !onTimeline {
		imgui.TextDisabled("The source preview is outside the kept clips.")
	}
}
