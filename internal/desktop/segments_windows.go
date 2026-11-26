package desktop

import (
	"fmt"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/editing"
)

type segmentControls struct {
	list               editing.Segments
	selected           int
	error              string
	validationDuration time.Duration
	validationRevision uint64
	validation         string
}

func (v *Preview) loadSegment(index int) {
	u := &v.segments
	u.list.EndUpdate()
	if index < 0 || index >= u.list.Len() {
		return
	}
	v.importedAudio.selected = 0
	start, end := u.list.At(index)
	if err := v.selection.rangeValue.set(start, end); err != nil {
		u.error = err.Error()
		return
	}
	u.selected, u.error = index, ""
	v.selection.text = [2]string{boundaryTimecode(start), boundaryTimecode(end)}
	v.selection.dirty, v.selection.errors = [2]bool{}, [2]string{}
	if v.player.RangeEnd() > 0 {
		v.player.SetPaused(true)
	}
}

// addSelection keeps the current In/Out selection as a new range and selects it.
func (v *Preview) addSelection() bool {
	u := &v.segments
	if err := u.list.Add(v.selection.rangeValue.start(), v.selection.rangeValue.end(), v.selection.rangeValue.duration); err != nil {
		u.error = err.Error()
		return false
	}
	u.selected, u.error = u.list.Len()-1, ""
	v.selectChangedSegment()
	return true
}

// selectChangedSegment loads the selected range after the list changed.
func (v *Preview) selectChangedSegment() {
	u := &v.segments
	u.selected = min(max(0, u.selected), u.list.Len()-1)
	v.loadSegment(u.selected)
	if u.selected >= 0 {
		v.followSelectionEdge(selectionIn)
	}
}

func (v *Preview) removeSelectedSegment() {
	if v.segments.list.Remove(v.segments.selected) {
		v.segments.error = ""
		v.selectChangedSegment()
	}
}

// newSelection detaches In/Out from the selected range so the next edit starts a new one.
func (v *Preview) newSelection() {
	v.segments.list.EndUpdate()
	v.segments.selected, v.segments.error = -1, ""
}

func (v *Preview) DrawSegments() {
	u := &v.segments
	available := v.controlsAvailable() && v.state.HasDuration && v.selection.rangeValue.ready()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	u.selected = min(u.selected, u.list.Len()-1)
	changed := false
	imgui.BeginDisabledV(!available)
	imgui.BeginDisabledV(v.selection.hasDraft() || u.selected >= 0)
	if imgui.Button("Add selection") && focused {
		v.addSelection()
	}
	imgui.EndDisabled()
	sameLineIfFits("New selection")
	if imgui.Button("New selection") && focused {
		v.newSelection()
	}
	imgui.BeginDisabledV(u.selected <= 0)
	if imgui.Button("Up") && focused && u.list.Move(u.selected, u.selected-1) {
		u.selected--
		u.error = ""
		changed = true
	}
	imgui.EndDisabled()
	sameLineIfFits("Down")
	imgui.BeginDisabledV(u.selected < 0 || u.selected >= u.list.Len()-1)
	if imgui.Button("Down") && focused && u.list.Move(u.selected, u.selected+1) {
		u.selected++
		u.error = ""
		changed = true
	}
	imgui.EndDisabled()
	sameLineIfFits("Remove")
	imgui.BeginDisabledV(u.selected < 0)
	if imgui.Button("Remove") && focused {
		v.removeSelectedSegment()
	}
	imgui.EndDisabled()
	sameLineIfFits("Undo")
	imgui.BeginDisabledV(!u.list.CanUndo())
	if imgui.Button("Undo") && focused {
		v.undoSegments(false)
		u.error = ""
	}
	imgui.EndDisabled()
	sameLineIfFits("Redo")
	imgui.BeginDisabledV(!u.list.CanRedo())
	if imgui.Button("Redo") && focused {
		v.undoSegments(true)
		u.error = ""
	}
	imgui.EndDisabled()
	imgui.EndDisabled()
	if changed {
		v.selectChangedSegment()
	}
	v.syncTimeline()
	outputDuration := timecode(v.timelineDuration(), available)
	if u.list.WholeSource() {
		label := "Whole video"
		if len(v.importedAudio.clips) > 0 {
			label = "Whole timeline"
		}
		imgui.TextUnformatted(label + " · Output: " + outputDuration)
	} else {
		imgui.TextUnformatted(fmt.Sprintf("Kept ranges: %d · Output: %s", u.list.Len(), outputDuration))
	}
	if available && (u.validationRevision != u.list.Revision() || u.validationDuration != v.selection.rangeValue.duration) {
		u.validationDuration, u.validation = v.selection.rangeValue.duration, ""
		u.validationRevision = u.list.Revision()
		if err := u.list.Validate(v.selection.rangeValue.duration); err != nil {
			u.validation = err.Error()
		}
	}
	message := u.error
	if message == "" && available {
		message = u.validation
	}
	if message != "" {
		imgui.PushTextWrapPos()
		imgui.TextUnformatted(message)
		imgui.PopTextWrapPos()
	}
	if u.list.Len() == 0 {
		if len(v.importedAudio.clips) > 0 {
			imgui.TextWrapped("Imported audio uses timeline positions. Export the entire timeline to include the audio tail.")
		} else if u.list.WholeSource() {
			imgui.TextWrapped("Operations use the whole video. Add a selection to keep only part of it.")
		} else {
			imgui.TextWrapped("Timeline is empty. Add a selection or undo the deletion.")
		}
		return
	}
	if u.selected < 0 {
		imgui.TextWrapped("New selection: adjust In/Out, then Add selection.")
	}
	imgui.BeginDisabledV(!available)
	flags := imgui.TableFlagsRowBg | imgui.TableFlagsScrollY | imgui.TableFlagsSizingFixedFit
	if imgui.BeginTableV("kept ranges", 3, flags, imgui.Vec2{Y: max(imgui.FrameHeight()*3, imgui.ContentRegionAvail().Y)}, 0) {
		imgui.TableSetupColumn("#")
		imgui.TableSetupColumn("In")
		imgui.TableSetupColumn("Out")
		imgui.TableSetupScrollFreeze(0, 1)
		imgui.TableHeadersRow()
		clipper := imgui.NewListClipper()
		clipper.Begin(int32(u.list.Len()))
		for clipper.Step() {
			for index := int(clipper.DisplayStart()); index < int(clipper.DisplayEnd()); index++ {
				imgui.TableNextRow()
				imgui.TableNextColumn()
				if imgui.SelectableBoolV(fmt.Sprintf("%d", index+1), index == u.selected, imgui.SelectableFlagsSpanAllColumns, imgui.Vec2{}) && focused {
					v.loadSegment(index)
					v.followSelectionEdge(selectionIn)
				}
				start, end := u.list.At(index)
				imgui.TableNextColumn()
				imgui.TextUnformatted(timecode(start, true))
				imgui.TableNextColumn()
				imgui.TextUnformatted(timecode(end, true))
			}
		}
		clipper.Destroy()
		imgui.EndTable()
	}
	imgui.EndDisabled()
}
