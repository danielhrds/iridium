//go:build native_smoke

package desktop

import (
	"path/filepath"
	"slices"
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
	u := &h.v.segments
	buttons := []string{"Add selection"}
	if u.list.Len() > 0 {
		buttons = append(buttons, "Update selected")
	}
	if u.selected > 0 {
		buttons = append(buttons, "Up")
	}
	if u.selected < u.list.Len()-1 {
		buttons = append(buttons, "Down")
	}
	if u.list.Len() > 0 {
		buttons = append(buttons, "Remove")
	}
	if u.list.CanUndo() {
		buttons = append(buttons, "Undo")
	}
	if u.list.CanRedo() {
		buttons = append(buttons, "Redo")
	}
	index := slices.Index(buttons, target)
	if index < 0 {
		h.t.Fatalf("action %q unavailable in %v", target, buttons)
	}
	after := h.after
	h.after = func() {
		imgui.SetNextWindowFocus()
		imgui.SetNextWindowPos(imgui.Vec2{Y: 250})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 250})
		imgui.BeginV("Segments", nil, imgui.WindowFlagsNoDecoration)
		imgui.SetKeyboardFocusHere()
		h.v.DrawSegments()
		imgui.End()
	}
	h.step()
	h.after = after
	h.step()
	for range index {
		selectionKey(h, imgui.KeyTab)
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
	segmentText(h, selectionIn, "00:00:01.000")
	segmentText(h, selectionOut, "00:00:02.000")
	segmentAction(h, "Add selection")
	if u.list.Len() != 2 || u.list.Duration() != 2500*time.Millisecond || u.selected != 1 {
		t.Fatal("second range was not retained")
	}
	segmentAction(h, "Add selection")
	if u.error == "" || u.list.Len() != 2 {
		t.Fatal("duplicate selection was not rejected")
	}
	segmentAction(h, "Up")
	if start, _ := u.list.At(0); start != time.Second || u.selected != 0 {
		t.Fatal("Up did not reorder ranges")
	}
	segmentAction(h, "Down")
	if start, _ := u.list.At(0); start != 3*time.Second || u.selected != 1 {
		t.Fatal("Down did not restore output order")
	}
	segmentAction(h, "first row")
	if u.selected != 0 || v.selection.rangeValue.start() != 3*time.Second || v.selection.rangeValue.end() != 4500*time.Millisecond {
		t.Fatal("row activation did not load its In/Out")
	}
	segmentText(h, selectionOut, "00:00:05.000")
	segmentAction(h, "Update selected")
	if _, end := u.list.At(0); end != 5*time.Second || u.list.Duration() != 3*time.Second {
		t.Fatal("Update selected failed")
	}
	segmentText(h, selectionIn, "00:00:01.500")
	segmentAction(h, "Update selected")
	if u.error == "" || u.list.Duration() != 3*time.Second {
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
	if !v.state.Paused || v.state.Position != 0 {
		t.Fatal("editing kept ranges moved or resumed source playback")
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
	t.Log("native add/update, overlap rejection, row activation, order, total, remove, undo/redo and source reset passed without audio")
}
