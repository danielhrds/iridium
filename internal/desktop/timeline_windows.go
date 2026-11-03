package desktop

import (
	"fmt"
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/editing"
)

type timelineControls struct {
	index    editing.Timeline
	viewport timelineViewport
	dragging bool
	first    int
	last     int
	rulerMin imgui.Vec2
	rulerMax imgui.Vec2
	slots    []thumbnailSlot
}

func (v *Preview) syncTimeline() {
	v.timeline.index.Sync(&v.segments.list, v.selection.rangeValue.duration)
}

func (v *Preview) seekTimeline(position time.Duration) {
	if source, _, ok := v.timeline.index.SourceTime(position); ok {
		v.Seek(source)
	}
}

func (v *Preview) DrawTimeline() {
	v.syncTimeline()
	u := &v.timeline
	duration := u.index.Duration()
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
	imgui.Separator()
	origin := imgui.CursorScreenPos()
	width := max(1, imgui.ContentRegionAvail().X)
	labelWidth := imgui.CalcTextSize("V1 Video").X + imgui.FrameHeight()
	left := origin.X + labelWidth
	trackWidth := max(1, width-labelWidth)
	rulerHeight := imgui.FrameHeight() * 1.5
	trackHeight := imgui.FrameHeight() * 4
	height := rulerHeight + trackHeight
	imgui.InvisibleButton("##timeline surface", imgui.Vec2{X: width, Y: height})
	hovered, active := imgui.IsItemHovered(), imgui.IsItemActive()
	visible := imgui.IsItemVisible()
	mouse := imgui.MousePos()
	u.rulerMin, u.rulerMax = imgui.Vec2{X: left, Y: origin.Y}, imgui.Vec2{X: left + trackWidth, Y: origin.Y + rulerHeight}
	if hovered {
		imgui.SetItemKeyOwner(imgui.KeyMouseWheelY)
		imgui.SetItemKeyOwner(imgui.KeyMouseWheelX)
		io := imgui.CurrentIO()
		wheel, horizontal := io.MouseWheel(), io.MouseWheelH()
		if focused && available && (wheel != 0 || horizontal != 0) {
			if io.KeyCtrl() {
				u.viewport.setZoom(u.viewport.zoom*math.Pow(1.25, float64(wheel)), float64((mouse.X-left)/trackWidth), duration)
			} else {
				u.viewport.start -= time.Duration(float64(span) * float64(wheel+horizontal) / 5)
			}
			span = u.viewport.span(duration)
		}
	}
	if available && focused && imgui.IsItemActivated() && mouse.X >= left {
		if mouse.Y < origin.Y+rulerHeight {
			if v.seekFinish == 0 && !v.seekResume {
				v.seekResume = !v.player.Paused()
			}
			v.seekTarget = v.cursorPosition()
			v.scrubbing, u.dragging = true, true
			v.player.SetPaused(true)
		} else {
			position := u.viewport.position(float64((mouse.X-left)/trackWidth), duration)
			if _, index, ok := u.index.SourceTime(position); ok && v.segments.list.Len() > 0 {
				v.loadSegment(index)
				v.followSelectionEdge(selectionIn)
			}
		}
	}
	if u.dragging {
		if available && focused && active && imgui.IsMouseDown(imgui.MouseButtonLeft) {
			position := u.viewport.position(float64((mouse.X-left)/trackWidth), duration)
			if source, _, ok := u.index.SourceTime(position); ok && source != v.seekTarget {
				v.seekTimeline(position)
			}
		} else {
			u.dragging, v.scrubbing = false, false
			v.updateTransport()
		}
	}
	project := func(position time.Duration) float32 {
		if span <= 0 {
			return left
		}
		return left + float32(float64(position-u.viewport.start)/float64(span))*trackWidth
	}
	draw := imgui.WindowDrawList()
	draw.PushClipRectV(origin, imgui.Vec2{X: origin.X + width, Y: origin.Y + height}, true)
	draw.AddRectFilled(origin, imgui.Vec2{X: origin.X + width, Y: origin.Y + height}, imgui.ColorU32Col(imgui.ColFrameBg))
	draw.AddTextVec2(imgui.Vec2{X: origin.X, Y: origin.Y + rulerHeight + imgui.FrameHeight()}, imgui.ColorU32Col(imgui.ColText), "V1 Video")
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
	u.first, u.last = u.index.Visible(u.viewport.start, u.viewport.start+span)
	u.slots = u.slots[:0]
	if available && visible {
		tileWidth := imgui.FrameHeight() * 4.5
		u.slots = timelineThumbnailSlots(u.slots, &u.index, u.viewport.start, span, max(1, int(trackWidth/tileWidth)))
	}
	v.updateTimelineThumbnails(u.slots)
	slots := u.slots
	for index := u.first; index < u.last; index++ {
		clip := u.index.At(index)
		x1, x2 := max(left, project(clip.Start)), min(left+trackWidth, project(clip.End))
		top, bottom := origin.Y+rulerHeight+4, origin.Y+height-4
		color := imgui.ColHeader
		if index == v.segments.selected || v.segments.list.Len() == 0 {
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
	position, _, onTimeline := u.index.TimelineTime(v.cursorPosition())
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
	imgui.TextUnformatted(timecode(u.viewport.start, duration > 0) + " - " + timecode(u.viewport.start+span, duration > 0))
	if hovered {
		imgui.SetTooltip("Drag the ruler to seek. Click a clip to select it. Wheel: scroll. Ctrl+wheel: zoom.")
	}
	if u.index.Err() != nil {
		imgui.TextWrapped(u.index.Err().Error())
	} else if available && !onTimeline {
		imgui.TextDisabled("The source preview is outside the kept clips.")
	}
}
