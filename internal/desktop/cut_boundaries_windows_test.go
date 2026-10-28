//go:build native_smoke

package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestFractionalKeyframeChoicesPrepareAndExport(t *testing.T) {
	path := os.Getenv("VIDEO_EDITOR_FRACTIONAL_VIDEO")
	if path == "" {
		t.Skip("set VIDEO_EDITOR_FRACTIONAL_VIDEO to a silent AV1 MP4 with fractional keyframes")
	}
	h := newTransportHarness(t, path)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return v.controlsAvailable() && !v.Source().Loading && v.Source().Error == "" })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	start, end := 14187*time.Millisecond, 19643*time.Millisecond
	if err := v.segments.list.Add(start, end, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 150})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 450})
		imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
		v.DrawCutAnalysis()
		imgui.End()
	}
	v.analyzeCuts()
	h.wait(func() bool { return !v.cuts.worker.Snapshot().Loading })
	v.prepareTrim()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	s := v.trim.worker.Snapshot()
	if s.Guidance == nil || s.Plan != nil {
		t.Fatalf("unsafe cut did not provide inline guidance: %+v", s)
	}
	t.Logf("guidance In=%+v Out=%+v", s.Guidance.In, s.Guidance.Out)
	in, out := *s.Guidance.In.Next, *s.Guidance.Out.Next
	if in != 16666666667*time.Nanosecond || out != 20833333333*time.Nanosecond {
		t.Fatalf("wrong fixture keyframes: %s %s", in, out)
	}
	activate := func(edge selectionEdge, position time.Duration) {
		t.Helper()
		after := h.after
		var target imgui.ID
		h.after = func() {
			imgui.SetNextWindowFocus()
			imgui.SetNextWindowPos(imgui.Vec2{Y: 150})
			imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 450})
			imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
			imgui.PushIDStr("prepared boundaries")
			imgui.PushIDInt(0)
			imgui.PushIDInt(int32(edge))
			imgui.PushIDInt(1)
			label := "In"
			if edge == selectionOut {
				label = "Out"
			}
			target = imgui.IDStr(fmt.Sprintf("Set %s to %s", label, boundaryTimecode(position)))
			for range 4 {
				imgui.PopID()
			}
			imgui.SetKeyboardFocusHere()
			v.DrawCutAnalysis()
			imgui.End()
		}
		h.step()
		imgui.SetNavCursorVisible(true)
		h.after = after
		h.step()
		for attempts := 0; attempts < 24 && imgui.CurrentContext().NavId() != target; attempts++ {
			selectionKey(h, imgui.KeyTab)
			h.step()
		}
		if imgui.CurrentContext().NavId() != target {
			t.Fatalf("exact keyframe button did not receive focus: actual=%v target=%v window=%s state=%+v", imgui.CurrentContext().NavId(), target, imgui.CurrentContext().NavWindow().Name(), v.trim.worker.Snapshot())
		}
		selectionKey(h, imgui.KeyEnter)
		h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	}
	activate(selectionIn, in)
	if a, b := v.segments.list.At(0); a != in || b != end {
		t.Fatalf("In keyframe rounded or changed Out: %s %s", a, b)
	}
	activate(selectionOut, out)
	s = v.trim.worker.Snapshot()
	if s.Error != "" || s.Plan == nil || s.Guidance != nil {
		t.Fatalf("exact boundaries did not prepare an export: %+v", s)
	}
	for range 4 {
		h.step()
	}
	if a, b := v.segments.list.At(0); a != in || b != out || v.selection.rangeValue.start() != in || v.selection.rangeValue.end() != out {
		t.Fatalf("rendering rounded stored boundaries: %s %s", a, b)
	}
	if !v.segments.list.Undo() {
		t.Fatal("boundary adjustment not undoable")
	}
	h.step()
	if a, b := v.segments.list.At(0); a != in || b != end {
		t.Fatalf("Undo lost exact timestamp: %s %s", a, b)
	}
	if !v.segments.list.Redo() {
		t.Fatal("boundary adjustment not redoable")
	}
	h.step()
	if a, b := v.segments.list.At(0); a != in || b != out {
		t.Fatalf("Redo lost exact timestamp: %s %s", a, b)
	}
	v.prepareTrim()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	v.trim.accept = true
	destination := filepath.Join(t.TempDir(), "fractional.mp4")
	v.startTrim(destination)
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	s = v.trim.worker.Snapshot()
	if s.Error != "" || s.Result.Path != destination {
		t.Fatalf("fractional keyframe export failed: %+v", s)
	}
	t.Logf("applied exact %s to %s; exported %+v", in, out, s.Result)
	// Reject crossing another kept range without changing the accepted edit.
	if err := v.segments.list.Add(22*time.Second, 24*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	if v.applyVideoBoundary(0, selectionOut, 25*time.Second) || v.cuts.actionError == "" {
		t.Fatal("overlapping adjustment was accepted")
	}
	if a, b := v.segments.list.At(0); a != in || b != out {
		t.Fatal("failed adjustment modified the range")
	}
}
