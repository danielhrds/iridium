//go:build native_smoke

package desktop

import (
	"slices"
	"testing"

	"github.com/AllenDang/cimgui-go/imgui"
)

type timelineTestMouse struct {
	position imgui.Vec2
	down     bool
}

func newTimelineTestMouse(h *transportHarness) *timelineTestMouse {
	mouse := &timelineTestMouse{}
	io := imgui.CurrentIO()
	h.input = func() {
		io.AddMousePosEvent(mouse.position.X, mouse.position.Y)
		io.AddMouseButtonEvent(int32(imgui.MouseButtonLeft), mouse.down)
	}
	return mouse
}

func TestTimelineEditing(t *testing.T) {
	h := selectionHarness(t)
	h.editor = true
	for range 3 {
		h.step()
	}
	v := h.v
	u := &v.timeline
	io := imgui.CurrentIO()
	mouse := newTimelineTestMouse(h)
	x := func(fraction float32) float32 {
		return u.rulerMin.X + fraction*(u.rulerMax.X-u.rulerMin.X)
	}
	drag := func(from, to, y float32) {
		t.Helper()
		mouse.position = imgui.Vec2{X: from, Y: y}
		h.step()
		mouse.down = true
		h.step()
		mouse.position.X = to
		h.step()
		mouse.down = false
		h.step()
	}
	key := func(key imgui.Key) {
		t.Helper()
		io.AddKeyEvent(key, true)
		h.step()
		io.AddKeyEvent(key, false)
		h.step()
	}
	history := func(keyCode imgui.Key) {
		io.AddKeyEvent(imgui.ModCtrl, true)
		key(keyCode)
		io.AddKeyEvent(imgui.ModCtrl, false)
		h.step()
	}
	markY := u.rulerMax.Y + imgui.FrameHeight()/2
	drag(x(.5), x(.5), markY)
	h.wait(func() bool { return u.focused && !v.scrubbing && v.cursorPosition() > 0 })
	if u.mark.active() || v.segments.list.CanUndo() {
		t.Fatal("a click in the selection strip created a range or an undo entry")
	}
	key(imgui.KeyDelete)
	if !v.segments.list.WholeSource() {
		t.Fatal("Delete without a selection removed the source")
	}
	key(imgui.KeyS)
	if v.segments.list.Len() != 2 {
		t.Fatalf("S did not split at %s (timeline focus: %t)", v.cursorPosition(), u.focused)
	}
	fullDuration := v.segments.list.Duration()
	drag(x(.75), x(.25), markY)
	before := u.mark
	if !before.active() {
		t.Fatalf("dragging in the strip did not mark an interval: %+v", before)
	}
	outX := x(float32(float64(before.end) / float64(fullDuration)))
	drag(outX, x(.65), markY)
	if !u.mark.active() || u.mark.start != before.start || u.mark.end >= before.end {
		t.Fatalf("dragging Out did not adjust the marked range: before=%+v after=%+v", before, u.mark)
	}
	before = u.mark
	mouse.position = imgui.Vec2{X: x(.1), Y: markY}
	h.step()
	mouse.down = true
	h.step()
	mouse.position.X = x(.2)
	h.step()
	key(imgui.KeyEscape)
	mouse.down = false
	h.step()
	if u.mark != before {
		t.Fatal("Escape did not restore the range that preceded the drag")
	}
	remaining := fullDuration - (u.mark.end - u.mark.start)
	key(imgui.KeyBackspace)
	if v.segments.list.Duration() != remaining || v.segments.list.Len() != 2 || u.mark.active() {
		t.Fatal("Backspace did not remove the marked interval across the split")
	}
	ranges := v.segments.list.Ranges()
	if request, available := v.cutRequest(); !available || !slices.Equal(request.Ranges, ranges) {
		t.Fatal("stream-copy request did not receive the edited ranges")
	}
	v.encoding.initialize()
	encoded, err := v.encodeRequest(true)
	if err != nil || len(encoded.Project.Clips) != len(ranges) {
		t.Fatalf("re-encode request did not receive the edited ranges: %v", err)
	}
	for i, clip := range encoded.Project.Clips {
		if clip.Range != ranges[i] {
			t.Fatalf("re-encode changed the range of clip %d", i)
		}
	}
	history(imgui.KeyZ)
	if v.segments.list.Duration() != fullDuration {
		t.Fatal("Ctrl+Z did not undo the interval deletion")
	}
	history(imgui.KeyY)
	if v.segments.list.Duration() != remaining || !slices.Equal(v.segments.list.Ranges(), ranges) {
		t.Fatal("Ctrl+Y did not restore the exact ranges after deletion")
	}
	trackY := u.rulerMax.Y + 2*imgui.FrameHeight()
	drag(x(0)+2, x(.1), trackY)
	if v.segments.list.Duration() >= remaining {
		t.Fatal("dragging the clip edge did not trim the timeline")
	}
	for range 3 {
		history(imgui.KeyZ)
	}
	if !v.segments.list.WholeSource() {
		t.Fatal("undo did not return to the original source")
	}
	drag(x(.5), x(.5), trackY)
	key(imgui.KeyDelete)
	if !v.segments.list.Empty() || u.index.Len() != 0 {
		t.Fatal("deleting the final selected clip did not empty the timeline")
	}
	if request, available := v.cutRequest(); available || request.WholeSource {
		t.Fatal("stream copy treated the empty timeline as the whole source")
	}
	if _, err := v.encodeRequest(true); err == nil {
		t.Fatal("re-encode accepted the empty timeline")
	}
}
