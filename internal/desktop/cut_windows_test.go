//go:build native_smoke

package desktop

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/domain"
)

func TestCutAnalysisNativeWorkflow(t *testing.T) {
	var worker *cut.Worker
	t.Cleanup(func() {
		if worker != nil {
			select {
			case <-worker.Done():
			case <-time.After(time.Second):
				t.Error("analysis worker survived native shutdown")
			}
		}
	})
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	if err := v.segments.list.Add(0, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	before := v.segments.list.Ranges()
	var targetIDs [3]imgui.ID
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 240})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 260})
		imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
		targetIDs = [3]imgui.ID{imgui.IDStr("mp4"), imgui.IDStr("mkv"), imgui.IDStr("Analyze kept ranges")}
		v.DrawCutAnalysis()
		imgui.End()
	}
	activate := func(offset int32) {
		t.Helper()
		after := h.after
		h.after = func() {
			imgui.SetNextWindowFocus()
			imgui.SetNextWindowPos(imgui.Vec2{Y: 240})
			imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 260})
			imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
			imgui.SetKeyboardFocusHereV(offset + 2)
			v.DrawCutAnalysis()
			imgui.End()
		}
		h.step()
		// Programmatic focus does not enable keyboard navigation by itself.
		imgui.SetNavCursorVisible(true)
		h.after = after
		h.step()
		if imgui.CurrentContext().NavId() != targetIDs[offset] {
			t.Fatal("keyboard focus did not reach the requested native control")
		}
		selectionKey(h, imgui.KeyEnter)
	}
	activate(2)
	if !v.cuts.submitted || v.cuts.worker == nil {
		t.Fatal("native Analyze button did not submit work")
	}
	worker = v.cuts.worker
	start := h.draws
	v.player.SetPaused(false)
	h.wait(func() bool { return !worker.Snapshot().Loading })
	s := worker.Snapshot()
	if s.Error != "" || s.Report.Verdict != cut.Candidate || h.draws-start < 3 || !slices.Equal(before, v.segments.list.Ranges()) {
		t.Fatalf("native analysis or responsiveness failed: %+v; draws=%d", s, h.draws-start)
	}
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	if err := v.segments.list.Update(0, 500*time.Millisecond, 2500*time.Millisecond, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	h.step()
	if v.cuts.submitted {
		t.Fatal("edited ranges retained a stale report")
	}
	activate(2)
	h.wait(func() bool { return !worker.Snapshot().Loading })
	if s = worker.Snapshot(); s.Error != "" || s.Report.Verdict != cut.Adjustment || !s.Report.Ranges[0].In.PreviousVerified || !s.Report.Ranges[0].In.NextVerified {
		t.Fatalf("boundary guidance not visible to UI: %+v", s)
	}
	activate(1)
	if v.cuts.format != domain.MKV || v.cuts.submitted {
		t.Fatal("container change retained old analysis")
	}
	activate(2)
	v.Open(v.Source().Path)
	if v.cuts.submitted || worker.Snapshot().Loading {
		t.Fatal("source replacement did not invalidate/cancel analysis")
	}
	h.wait(func() bool { return !v.retiring && v.controlsAvailable() && !v.Source().Loading })
	if v.segments.list.Len() != 0 {
		t.Fatal("new source retained old ranges")
	}
	if err := v.segments.list.Add(0, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.analyzeCuts()
	// Cleanup closes the native renderer with an active analysis and checks Done.
}
