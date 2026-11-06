package desktop

import (
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

type selectionControls struct {
	rangeValue rangeSelection
	text       [2]string
	editing    [2]bool
	dirty      [2]bool
	errors     [2]string
	drag       selectionEdge
	dragMouse  float32
	dragTime   time.Duration
}

func (u *selectionControls) hasDraft() bool {
	return u.errors != [2]string{} || u.dirty != [2]bool{}
}

func (v *Preview) commitSelection(edge selectionEdge) {
	u := &v.selection
	position, err := parseTimecode(u.text[edge-1])
	if err != nil {
		u.errors[edge-1] = err.Error()
		return
	}
	v.setSelectionEdge(edge, position)
}

func (v *Preview) setSelection(start, end time.Duration) error {
	next := v.selection.rangeValue
	if err := next.set(start, end); err != nil {
		return err
	}
	if index := v.segments.selected; index >= 0 && index < v.segments.list.Len() {
		if err := v.segments.list.Update(index, start, end, v.selection.rangeValue.duration); err != nil {
			return err
		}
	}
	v.selection.rangeValue = next
	v.segments.error = ""
	v.syncCutAnalysis()
	v.syncTrim()
	return nil
}

func (v *Preview) setSelectionEdge(edge selectionEdge, position time.Duration) {
	u := &v.selection
	start, end := u.rangeValue.start(), u.rangeValue.end()
	if edge == selectionIn {
		start = position
	} else {
		end = position
	}
	previous := u.rangeValue.interval
	if err := v.setSelection(start, end); err != nil {
		u.errors[edge-1] = err.Error()
		return
	}
	u.errors[edge-1], u.dirty[edge-1] = "", false
	u.text[edge-1] = boundaryTimecode(position)
	if previous != u.rangeValue.interval {
		v.followSelectionEdge(edge)
	}
}

func (v *Preview) followSelectionEdge(edge selectionEdge) {
	v.seekResume = false
	if !v.player.Paused() || v.player.RangeEnd() > 0 {
		v.player.SetPaused(true)
	}
	position := v.selection.rangeValue.start()
	if edge == selectionOut {
		position = v.selection.rangeValue.end()
	}
	v.Seek(position)
}

func (v *Preview) DrawSelection() {
	v.drawSelection(false)
}

func (v *Preview) drawSelection(compact bool) {
	u := &v.selection
	previous := u.rangeValue.interval
	available := v.controlsAvailable() && v.state.HasDuration && u.rangeValue.ready()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	imgui.BeginDisabledV(!available)
	v.drawSelectionBar(available && focused)
	columns := int32(4)
	if compact {
		columns = 2
	}
	if imgui.BeginTableV("selection times", columns, imgui.TableFlagsSizingFixedFit, imgui.Vec2{}, 0) {
		for _, edge := range []selectionEdge{selectionIn, selectionOut} {
			imgui.PushIDInt(int32(edge))
			imgui.TableNextRow()
			imgui.TableNextColumn()
			label, position := "In", u.rangeValue.start()
			if edge == selectionOut {
				label, position = "Out", u.rangeValue.end()
			}
			imgui.TextUnformatted(label)
			imgui.TableNextColumn()
			index := edge - 1
			if !u.editing[index] && !u.dirty[index] {
				u.text[index] = timecode(position, false)
				if available {
					u.text[index] = boundaryTimecode(position)
				}
			}
			imgui.SetNextItemWidth(imgui.CalcTextSize("000:00:00.000000000").X + imgui.FrameHeight())
			enter := imgui.InputTextWithHint("##time", "HH:MM:SS.mmm", &u.text[index], imgui.InputTextFlagsEnterReturnsTrue|imgui.InputTextFlagsAutoSelectAll, nil)
			if imgui.IsItemEdited() {
				u.dirty[index] = true
			}
			u.editing[index] = imgui.IsItemActive()
			if (enter || imgui.IsItemDeactivatedAfterEdit()) && u.dirty[index] && available {
				v.commitSelection(edge)
			}
			if compact {
				imgui.TableNextRow()
				imgui.TableNextColumn()
			} else {
				imgui.TableNextColumn()
			}
			imgui.BeginDisabledV(!v.state.HasPosition || v.state.Seeking || v.scrubbing || v.seekFinish != 0 || available && v.player.Moving())
			if imgui.Button("Set "+label) && focused {
				v.setSelectionEdge(edge, v.state.Position)
			}
			if imgui.IsItemHovered() {
				if edge == selectionIn {
					imgui.SetTooltip("Pause and step to the first frame to keep, then Set In.")
				} else {
					imgui.SetTooltip("Pause and step to the first frame to exclude, then Set Out.")
				}
			}
			imgui.EndDisabled()
			imgui.TableNextColumn()
			imgui.BeginDisabledV(!v.state.Seekable)
			if imgui.Button("Go "+label) && focused {
				if edge == selectionIn {
					v.Seek(u.rangeValue.start())
				} else {
					v.Seek(u.rangeValue.end())
				}
			}
			imgui.EndDisabled()
			imgui.PopID()
		}
		imgui.EndTable()
	}
	if previous != u.rangeValue.interval && v.player != nil && v.player.RangeEnd() > 0 {
		v.player.SetPaused(true)
	}
	imgui.TextUnformatted("Selected: " + timecode(u.rangeValue.length(), available))
	if !compact {
		imgui.SameLine()
	}
	imgui.BeginDisabledV(!v.state.Seekable)
	if imgui.Button("Play selection") && focused {
		v.PlaySelection()
	}
	imgui.EndDisabled()
	sameLineIfFits("Reset range")
	if imgui.Button("Reset range") && focused {
		if v.player.RangeEnd() > 0 {
			v.player.SetPaused(true)
		}
		if err := v.setSelection(0, u.rangeValue.duration); err != nil {
			u.errors[0] = err.Error()
		} else {
			u.text, u.dirty, u.errors = [2]string{}, [2]bool{}, [2]string{}
			v.followSelectionEdge(selectionIn)
		}
	}
	imgui.EndDisabled()
	// Reserve the validation row so errors do not resize the video.
	message := u.errors[0]
	if message == "" {
		message = u.errors[1]
	}
	if message != "" {
		imgui.TextUnformatted(message)
	} else {
		imgui.Dummy(imgui.Vec2{Y: imgui.TextLineHeight()})
	}
}

func (v *Preview) PlaySelection() uint64 {
	if !v.controlsAvailable() || !v.selection.rangeValue.ready() {
		return 0
	}
	v.scrubbing, v.seekResume, v.seekFinish = false, false, 0
	v.clearSequencePlayback()
	return v.player.PlayRange(v.selection.rangeValue.start(), v.selection.rangeValue.end())
}

func (v *Preview) drawSelectionBar(interactive bool) {
	u := &v.selection
	origin := imgui.CursorScreenPos()
	size := imgui.Vec2{X: max(1, imgui.ContentRegionAvail().X), Y: imgui.FrameHeight()}
	imgui.InvisibleButton("selection range", size)
	radius := size.Y / 2
	left, width := origin.X+radius, max(1, size.X-2*radius)
	project := func(value time.Duration) float32 {
		if !u.rangeValue.ready() {
			return left
		}
		return left + width*float32(float64(value)/float64(u.rangeValue.duration))
	}
	in, out := project(u.rangeValue.start()), project(u.rangeValue.end())
	mouse := imgui.MousePos()
	hit := selectionNone
	if imgui.IsItemHovered() {
		distanceIn, distanceOut := math.Abs(float64(mouse.X-in)), math.Abs(float64(mouse.X-out))
		if min(distanceIn, distanceOut) <= float64(radius) {
			hit = selectionIn
			if distanceOut < distanceIn || (distanceIn == distanceOut && mouse.X > (in+out)/2) {
				hit = selectionOut
			}
		}
	}
	if interactive && imgui.IsItemActivated() {
		u.drag = hit
		u.dragMouse = mouse.X
		u.dragTime = u.rangeValue.start()
		if hit == selectionOut {
			u.dragTime = u.rangeValue.end()
		}
		if hit != selectionNone {
			v.segments.list.BeginUpdate(v.segments.selected)
			v.followSelectionEdge(hit)
		}
	}
	if !interactive || !imgui.IsItemActive() {
		if u.drag != selectionNone {
			v.segments.list.EndUpdate()
		}
		u.drag = selectionNone
	}
	if u.drag != selectionNone && imgui.IsMouseDown(imgui.MouseButtonLeft) {
		delta := math.Round(float64((mouse.X-u.dragMouse)/width) * float64(u.rangeValue.duration) / float64(time.Millisecond))
		target := u.dragTime
		if delta != 0 {
			position := float64(u.dragTime) + delta*float64(time.Millisecond)
			switch {
			case position <= 0:
				target = 0
			case position >= float64(u.rangeValue.duration):
				target = u.rangeValue.duration
			default:
				target = time.Duration(position)
			}
		}
		next := u.rangeValue
		next.drag(u.drag, target)
		if next.interval != u.rangeValue.interval {
			position := next.start()
			if u.drag == selectionOut {
				position = next.end()
			}
			v.setSelectionEdge(u.drag, position)
		}
		in, out = project(u.rangeValue.start()), project(u.rangeValue.end())
	}
	draw := imgui.WindowDrawList()
	draw.PushClipRectV(origin, imgui.Vec2{X: origin.X + size.X, Y: origin.Y + size.Y}, true)
	top, bottom := origin.Y+size.Y/3, origin.Y+size.Y*2/3
	draw.AddRectFilled(imgui.Vec2{X: left, Y: top}, imgui.Vec2{X: left + width, Y: bottom}, imgui.ColorU32Col(imgui.ColFrameBg))
	if u.rangeValue.ready() {
		draw.AddRectFilled(imgui.Vec2{X: in, Y: top}, imgui.Vec2{X: out, Y: bottom}, imgui.ColorU32Col(imgui.ColHeaderActive))
		marker := imgui.ColorU32Col(imgui.ColPlotHistogram)
		for _, x := range []float32{in, out} {
			draw.AddLine(imgui.Vec2{X: x, Y: origin.Y}, imgui.Vec2{X: x, Y: origin.Y + size.Y}, marker)
		}
		draw.AddTriangleFilled(imgui.Vec2{X: in - radius/2, Y: origin.Y}, imgui.Vec2{X: in + radius/2, Y: origin.Y}, imgui.Vec2{X: in, Y: top}, marker)
		draw.AddTriangleFilled(imgui.Vec2{X: out - radius/2, Y: origin.Y + size.Y}, imgui.Vec2{X: out + radius/2, Y: origin.Y + size.Y}, imgui.Vec2{X: out, Y: bottom}, marker)
		playhead := project(max(0, min(v.cursorPosition(), u.rangeValue.duration)))
		draw.AddLine(imgui.Vec2{X: playhead, Y: top}, imgui.Vec2{X: playhead, Y: bottom}, imgui.ColorU32Col(imgui.ColText))
	}
	draw.PopClipRect()
	if hit != selectionNone || u.drag != selectionNone {
		imgui.SetMouseCursor(imgui.MouseCursorResizeEW)
	}
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Drag the In/Out markers to select a range")
	}
}
