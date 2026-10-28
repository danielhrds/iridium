//go:build native_smoke

package desktop

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func segmentsHarness(t *testing.T) *transportHarness {
	h := selectionHarness(t)
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 250})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 250})
		imgui.BeginV("Segments", nil, imgui.WindowFlagsNoDecoration)
		h.v.DrawSegments()
		imgui.End()
	}
	h.step()
	return h
}

func segmentText(h *transportHarness, edge selectionEdge, text string) {
	h.t.Helper()
	before := h.before
	h.before = func() { imgui.SetNextWindowFocus() }
	h.step()
	h.before = before
	selectionText(h, edge, text)
}

// Navigate the actual enabled widgets, including rows inside the scrolling table.
func segmentAction(h *transportHarness, target string) {
	h.t.Helper()
	if target == "first row" {
		after := h.after
		var point imgui.Vec2
		h.after = func() {
			imgui.SetNextWindowPos(imgui.Vec2{Y: 250})
			imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 250})
			imgui.BeginV("Segments", nil, imgui.WindowFlagsNoDecoration)
			h.v.DrawSegments()
			min := imgui.ItemRectMin()
			point = imgui.Vec2{X: min.X + 20, Y: min.Y + imgui.FrameHeight() + imgui.TextLineHeight()/2}
			imgui.End()
		}
		h.step()
		h.after = after
		io := imgui.CurrentIO()
		down := true
		h.input = func() { io.AddMousePosEvent(point.X, point.Y); io.AddMouseButtonEvent(0, down) }
		h.step()
		down = false
		h.step()
		h.step()
		h.input = nil
		return
	}
	after := h.after
	var targetID imgui.ID
	h.after = func() {
		imgui.SetNextWindowFocus()
		imgui.SetNextWindowPos(imgui.Vec2{Y: 250})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 250})
		imgui.BeginV("Segments", nil, imgui.WindowFlagsNoDecoration)
		targetID = imgui.IDStr(target)
		imgui.SetKeyboardFocusHere()
		h.v.DrawSegments()
		imgui.End()
	}
	h.step()
	imgui.SetNavCursorVisible(true)
	h.after = after
	h.step()
	for n := 0; n < 32 && imgui.CurrentContext().NavId() != targetID; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	if imgui.CurrentContext().NavId() != targetID {
		h.t.Fatalf("segment control %q was not focused", target)
	}
	selectionKey(h, imgui.KeyEnter)
}

func TestSegmentsWorkflow(t *testing.T) {
	h := segmentsHarness(t)
	v, u := h.v, &h.v.segments
	segmentText(h, selectionIn, "00:00:03.000")
	segmentText(h, selectionOut, "00:00:04.500")
	segmentAction(h, "Add selection")
	if u.list.Len() != 1 || u.list.Duration() != 1500*time.Millisecond {
		t.Fatal("Add selection failed")
	}
	segmentAction(h, "New selection")
	segmentText(h, selectionIn, "00:00:01.000")
	segmentText(h, selectionOut, "00:00:02.000")
	if start, end := u.list.At(0); start != 3*time.Second || end != 4500*time.Millisecond || u.selected != -1 {
		t.Fatal("preparing a new selection changed an existing range")
	}
	segmentAction(h, "Add selection")
	if u.list.Len() != 2 || u.list.Duration() != 2500*time.Millisecond || u.selected != 1 {
		t.Fatal("second range was not retained")
	}
	segmentAction(h, "Up")
	if start, _ := u.list.At(0); start != time.Second || u.selected != 0 {
		t.Fatal("Up did not reorder ranges")
	}
	segmentAction(h, "Down")
	if start, _ := u.list.At(0); start != 3*time.Second || u.selected != 1 {
		t.Fatal("Down did not restore output order")
	}
	segmentAction(h, "New selection")
	segmentAction(h, "Add selection")
	if u.error == "" || u.list.Len() != 2 {
		t.Fatal("duplicate selection was not rejected")
	}
	segmentAction(h, "first row")
	if u.selected != 0 || v.selection.rangeValue.start() != 3*time.Second || v.selection.rangeValue.end() != 4500*time.Millisecond {
		t.Fatal("row activation did not load its In/Out")
	}
	segmentText(h, selectionOut, "00:00:05.000")
	if _, end := u.list.At(0); end != 5*time.Second || u.list.Duration() != 3*time.Second {
		t.Fatal("timecode edit did not update the selected range automatically")
	}
	segmentText(h, selectionIn, "00:00:01.500")
	if v.selection.errors[0] == "" || u.list.Duration() != 3*time.Second || v.selection.rangeValue.start() != 3*time.Second {
		t.Fatal("overlapping update changed the list")
	}
	segmentAction(h, "Remove")
	if u.list.Len() != 1 || u.list.Duration() != time.Second {
		t.Fatal("Remove failed")
	}
	segmentAction(h, "Undo")
	if u.list.Len() != 2 || u.list.Duration() != 3*time.Second {
		t.Fatal("Undo failed")
	}
	segmentAction(h, "Undo")
	if u.list.Duration() != 2500*time.Millisecond {
		t.Fatal("Undo did not restore updated boundary")
	}
	segmentAction(h, "Redo")
	if u.list.Duration() != 3*time.Second {
		t.Fatal("Redo failed")
	}
	h.wait(func() bool { return !v.player.Moving() && v.seekFinish == 0 })
	if !v.state.Paused || absTime(v.state.Position-v.selection.rangeValue.start()) > 20*time.Millisecond {
		t.Fatal("cursor did not follow the selected range after redo")
	}
	segmentText(h, selectionOut, "invalid")
	before := u.list.Len()
	// Click Add while a draft is invalid. Its disabled widget must ignore input.
	io := imgui.CurrentIO()
	down := true
	h.input = func() { io.AddMousePosEvent(50, 268); io.AddMouseButtonEvent(0, down) }
	h.step()
	down = false
	h.step()
	h.input = nil
	if u.list.Len() != before {
		t.Fatal("invalid draft added an old valid selection")
	}
	replacement, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "mpeg4-24.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	v.Open(silentTransportVideo(t, replacement))
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
	if u.list.Len() != 0 || u.list.CanUndo() || u.list.CanRedo() || u.error != "" {
		t.Fatal("source replacement retained ranges or undo history")
	}
	t.Log("new/add selection, automatic timecode update, overlap rejection, row activation, order, total, remove, undo/redo and source reset passed without audio")
}

func TestSegmentSetButtonsUpdateSelectedRange(t *testing.T) {
	h := segmentsHarness(t)
	v := h.v
	if err := v.segments.list.Add(time.Second, 5*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.loadSegment(0)
	for _, test := range []struct {
		edge     selectionEdge
		position time.Duration
	}{{selectionIn, 2*time.Second + time.Second/60}, {selectionOut, 4 * time.Second}} {
		h.move(v.Seek(test.position), v.frames)
		before := v.state.Position
		h.before = func() { imgui.SetNextWindowFocus() }
		h.step()
		h.before = nil
		selectionField(h, test.edge)
		selectionKey(h, imgui.KeyTab)
		selectionKey(h, imgui.KeyEnter)
		start, end := v.segments.list.At(0)
		if test.edge == selectionIn && start != before || test.edge == selectionOut && end != before {
			t.Fatalf("Set boundary did not update the selected row exactly: %s %s", start, end)
		}
	}
}
