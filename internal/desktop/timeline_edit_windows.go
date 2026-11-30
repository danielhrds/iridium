package desktop

import (
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/editing"
	"video-editor/internal/shortcuts"
)

type timelineMark struct {
	start, end time.Duration
}

func (m timelineMark) active() bool { return m.start < m.end }

type timelineMarkDrag struct {
	active         bool
	edge           selectionEdge
	anchor, offset time.Duration
	original       timelineMark
}

type timelineTrimDrag struct {
	edge                      selectionEdge
	index                     int
	clip                      editing.TimelineClip
	anchor, low, high, target time.Duration
}

func timelineEdgeAt(mouse, left, right, radius float32) selectionEdge {
	in, out := math.Abs(float64(mouse-left)), math.Abs(float64(mouse-right))
	if min(in, out) > float64(radius) {
		return selectionNone
	}
	if in <= out {
		return selectionIn
	}
	return selectionOut
}

func (u *timelineControls) beginMark(position time.Duration, edge selectionEdge) {
	u.markDrag = timelineMarkDrag{active: true, edge: edge, anchor: position, original: u.mark}
	switch edge {
	case selectionIn:
		u.markDrag.offset = u.mark.start - position
	case selectionOut:
		u.markDrag.offset = u.mark.end - position
	default:
		u.mark = timelineMark{position, position}
	}
}

func (u *timelineControls) beginTrim(position time.Duration, index int, edge selectionEdge) {
	clip := u.index.At(index)
	lo, hi := u.index.TrimLimits(index)
	u.trimDrag = timelineTrimDrag{edge: edge, index: index, clip: clip, anchor: position, low: lo, high: hi}
}

func (u *timelineControls) cancelEditGesture() {
	if u.markDrag.active {
		u.mark = u.markDrag.original
	}
	u.markDrag, u.trimDrag = timelineMarkDrag{}, timelineTrimDrag{}
}

func (v *Preview) updateTimelineGesture(position time.Duration, active, interactive bool) bool {
	u := &v.timeline
	held := imgui.IsMouseDown(imgui.MouseButtonLeft)
	if u.markDrag.active || u.trimDrag.edge != selectionNone {
		u.escapeHandled = imgui.IsKeyPressedBoolV(imgui.KeyEscape, false)
		if !interactive || held && !active || u.escapeHandled {
			u.cancelEditGesture()
			return false
		}
	}
	if drag := &u.markDrag; drag.active {
		switch drag.edge {
		case selectionIn:
			u.mark.start = offsetTimelinePosition(position, drag.offset, 0, u.mark.end-1)
		case selectionOut:
			u.mark.end = offsetTimelinePosition(position, drag.offset, u.mark.start+1, u.index.Duration())
		default:
			u.mark = timelineMark{min(drag.anchor, position), max(drag.anchor, position)}
			if !held && !u.mark.active() {
				v.seekTimeline(position)
			}
		}
		drag.active = held
	}
	if drag := &u.trimDrag; drag.edge != selectionNone {
		delta := position - drag.anchor
		start, end := drag.clip.SourceStart, drag.clip.SourceEnd
		if drag.edge == selectionIn {
			start = offsetTimelinePosition(start, delta, drag.low, end-1)
			drag.target = start
		} else {
			end = offsetTimelinePosition(end, delta, start+1, drag.high)
			drag.target = end
		}
		if !held {
			index, edge := drag.index, drag.edge
			*drag = timelineTrimDrag{}
			if u.index.Trim(index, start, end) {
				v.loadSegment(index)
				v.followSelectionEdge(edge)
				v.syncTimeline()
				return true
			}
		}
	}
	return false
}

func offsetTimelinePosition(position, delta, low, high time.Duration) time.Duration {
	if delta > high-position {
		return high
	}
	if delta < low-position {
		return low
	}
	return position + delta
}

func (v *Preview) splitTimelineAtPlayhead() {
	if !v.controlsAvailable() || v.exportBusy() {
		return
	}
	v.syncTimeline()
	if v.importedAudio.selected != 0 {
		v.splitImportedClip()
		return
	}
	u := &v.timeline
	if position, ok := v.editorTimelinePosition(); ok && !v.inAudioTail() {
		if right, changed := u.index.Split(position); changed {
			v.loadSegment(right)
			v.syncTimeline()
		}
	}
}

func (v *Preview) removeMarkedTimelineRange() {
	if !v.controlsAvailable() || v.exportBusy() {
		return
	}
	v.syncTimeline()
	if v.importedAudio.selected != 0 {
		v.removeImportedClip()
		return
	}
	v.deleteTimelineSelection()
}

func (v *Preview) playMarkedTimelineRange() {
	if !v.controlsAvailable() {
		return
	}
	v.syncTimeline()
	u := &v.timeline
	if !u.mark.active() {
		v.seekTimelineAt(0, true)
		return
	}
	srcStart, clipA, okA := u.index.SourceTime(u.mark.start)
	srcEnd, clipB, okB := u.index.SourceTime(max(u.mark.start, u.mark.end-1))
	if okA && okB && clipA == clipB {
		srcEnd = min(u.index.At(clipB).SourceEnd, srcEnd+1)
		v.clearSequencePlayback()
		v.seekResume = false
		if id := v.player.PlayRange(srcStart, srcEnd); id != 0 {
			v.trackSeek(id, srcStart)
			return
		}
	}
	v.seekTimelineAt(u.mark.start, true)
}

func (v *Preview) handleTimelineShortcuts() {
	u := &v.timeline
	if !u.focused || !v.editorShortcutsAvailable() {
		return
	}
	io := imgui.CurrentIO()
	v.syncTimeline()
	switch {
	case !io.KeyCtrl() && !io.KeyShift() && !io.KeyAlt() && imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) && !u.escapeHandled:
		u.mark = timelineMark{}
		v.importedAudio.selected = 0
	case v.shortcutPressed(shortcuts.Undo, false):
		v.undoSegments(false)
	case v.shortcutPressed(shortcuts.Redo, false):
		v.undoSegments(true)
	case v.shortcutPressed(shortcuts.Split, false):
		v.splitTimelineAtPlayhead()
	case v.shortcutPressed(shortcuts.Delete, false):
		v.removeMarkedTimelineRange()
	}
}

func (v *Preview) deleteTimelineSelection() {
	u := &v.timeline
	selection := u.mark
	if !selection.active() {
		index := v.segments.selected
		if v.segments.list.WholeSource() {
			if !u.wholeSelected {
				return
			}
			index = 0
		}
		if index < 0 || index >= u.index.Len() {
			return
		}
		clip := u.index.At(index)
		selection = timelineMark{clip.Start, clip.End}
	}
	if !u.index.DeleteRange(selection.start, selection.end) {
		return
	}
	v.syncTimeline()
	v.seekResume = false
	v.player.SetPaused(true)
	v.segments.selected = -1
	if duration := u.index.Duration(); duration > 0 {
		if source, index, ok := u.index.SourceTime(min(selection.start, duration-1)); ok {
			v.loadSegment(index)
			v.Seek(source)
		}
	} else if v.timelineDuration() > 0 {
		v.seekTimelineAt(selection.start, false)
	}
}
