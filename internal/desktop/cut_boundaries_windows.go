package desktop

import (
	"fmt"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
)

func (v *Preview) applyVideoBoundary(index int, edge selectionEdge, position time.Duration) bool {
	if !v.controlsAvailable() || index < 0 || index >= v.segments.list.Len() {
		v.cuts.actionError = "The range is no longer available. Analyze it again."
		return false
	}
	start, end := v.segments.list.At(index)
	switch edge {
	case selectionIn:
		start = position
	case selectionOut:
		end = position
	default:
		v.cuts.actionError = "Unknown video boundary."
		return false
	}
	if err := v.segments.list.Update(index, start, end, v.selection.rangeValue.duration); err != nil {
		v.cuts.actionError = err.Error()
		return false
	}
	v.cuts.actionError = ""
	v.loadSegment(index)
	v.followSelectionEdge(edge)
	v.syncCutAnalysis()
	v.syncTrim()
	return true
}

// Suggestions carry the inspected nanosecond timestamp; never parse the label
// back through the millisecond selection fields.
func (v *Preview) drawVideoBoundaryChoices(index int, edge selectionEdge, boundary cut.Boundary, enabled bool) bool {
	if boundary.PacketAligned {
		return false
	}
	label := "In"
	if edge == selectionOut {
		label = "Out"
	}
	imgui.PushIDInt(int32(index))
	defer imgui.PopID()
	imgui.PushIDInt(int32(edge))
	defer imgui.PopID()
	for n, point := range []struct {
		position  *time.Duration
		verified  bool
		direction string
	}{
		{boundary.Previous, boundary.PreviousVerified, "Previous"},
		{boundary.Next, boundary.NextVerified, "Next"},
	} {
		if point.position == nil {
			continue
		}
		at := boundaryTimecode(*point.position)
		if !point.verified {
			imgui.TextUnformatted(point.direction + " keyframe (unverified): " + at)
			continue
		}
		imgui.TextUnformatted(point.direction + " verified video boundary: " + at)
		imgui.PushIDInt(int32(n))
		imgui.BeginDisabledV(!enabled)
		pressed := imgui.Button(fmt.Sprintf("Set %s to %s", label, at))
		imgui.EndDisabled()
		imgui.PopID()
		if pressed && enabled && v.applyVideoBoundary(index, edge, *point.position) {
			return true
		}
	}
	return false
}
