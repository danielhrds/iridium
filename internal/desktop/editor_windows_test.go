//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestEditorTimeline(t *testing.T) {
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Skip("media fixture unavailable")
	}
	h := newTransportHarness(t, video)
	h.editor = true
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	duration := v.selection.rangeValue.duration
	for _, bounds := range [][2]time.Duration{{duration * 6 / 10, duration * 9 / 10}, {duration / 10, duration * 3 / 10}} {
		if err := v.segments.list.Add(bounds[0], bounds[1], duration); err != nil {
			t.Fatal(err)
		}
	}
	v.loadSegment(0)
	for range 3 {
		h.step()
	}
	if v.timeline.index.Len() != 2 || v.timeline.first != 0 || v.timeline.last != 2 {
		t.Fatal("editor did not render the kept sequence")
	}
	io := imgui.CurrentIO()
	left, right := v.timeline.rulerMin, v.timeline.rulerMax
	point := imgui.Vec2{X: left.X + (right.X-left.X)*.8, Y: (left.Y + right.Y) / 2}
	io.AddMousePosEvent(point.X, point.Y)
	h.step()
	io.AddMouseButtonEvent(int32(imgui.MouseButtonLeft), true)
	h.step()
	for range 3 {
		h.step()
	}
	request := v.seekFinish
	target := v.seekTarget
	if request == 0 || !v.timeline.dragging {
		t.Fatal("timeline ruler did not submit a seek")
	}
	for range 3 {
		h.step()
	}
	if v.seekFinish != request {
		t.Fatal("stationary ruler drag repeated its seek")
	}
	io.AddMouseButtonEvent(int32(imgui.MouseButtonLeft), false)
	h.step()
	h.wait(func() bool {
		return !v.scrubbing && !v.player.Moving() && !v.state.Seeking && v.state.CompletedMove >= request
	})
	if absTime(v.state.Position-target) > 50*time.Millisecond {
		t.Fatalf("edited ruler reached wrong source time: %s / %s", v.state.Position, target)
	}
	v.timeline.viewport.setZoom(10, 0, v.timeline.index.Duration())
	v.timeline.viewport.start = 0
	h.step()
	if v.timeline.first != 0 || v.timeline.last != 1 {
		t.Fatal("zoom rendered clips outside the visible interval")
	}
	v.timeline.viewport.start = v.timeline.index.Duration()
	h.step()
	if v.timeline.first != 1 || v.timeline.last != 2 {
		t.Fatal("scroll did not reach the last clip")
	}
	v.layout.showInspector, v.layout.requestedTab = true, 2
	h.step()
	smokeWindow(0, 640, 600)
	h.wait(func() bool { return v.layout.compact })
	if v.layout.showInspector {
		t.Fatal("compact layout kept the inspector permanently open")
	}
	v.layout.showInspector, v.layout.requestedTab = true, 2
	h.step()
	smokeWindow(0, 1200, 800)
	h.wait(func() bool { return !v.layout.compact })
	if !v.layout.showInspector {
		t.Fatal("wide layout did not restore its inspector")
	}
	restoredSize := imgui.MainViewport().Size()
	layoutFits := func() bool {
		viewport := imgui.MainViewport()
		origin, size := viewport.WorkPos(), viewport.WorkSize()
		preview := imgui.InternalFindWindowByName("Preview")
		timeline := imgui.InternalFindWindowByName("Timeline")
		inspector := imgui.InternalFindWindowByName("Properties")
		if preview == nil || timeline == nil || inspector == nil {
			return false
		}
		tolerance := imgui.FrameHeight()
		right := inspector.Pos().X + inspector.Size().X
		bottom := timeline.Pos().Y + timeline.Size().Y
		return preview.Size().X >= size.X-tolerance &&
			right >= origin.X+size.X-tolerance && right <= origin.X+size.X+tolerance &&
			bottom >= origin.Y+size.Y-tolerance && bottom <= origin.Y+size.Y+tolerance
	}
	smokeWindow(6, 0, 0)
	h.wait(func() bool { return imgui.MainViewport().Size() != restoredSize && layoutFits() })
	smokeWindow(2, 0, 0)
	h.wait(func() bool { return imgui.MainViewport().Size() == restoredSize && layoutFits() })
	t.Log("native dock layout, source mapping, ruler seek, stationary drag, viewport culling, compact export access and maximize/restore passed")
}
