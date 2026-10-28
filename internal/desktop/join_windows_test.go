//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
)

func drawJoinTestWindow(v *Preview) {
	imgui.SetNextWindowPos(imgui.Vec2{Y: 220})
	imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 280})
	imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
	v.DrawCutAnalysis()
	imgui.End()
}

func activateJoinControl(h *transportHarness, label string, identify func() imgui.ID) {
	h.t.Helper()
	if !smokeFocus(true) {
		h.t.Fatal("cannot focus native owner for join control")
	}
	h.step()
	after := h.after
	var target imgui.ID
	h.after = func() {
		imgui.SetNextWindowFocus()
		imgui.SetNextWindowPos(imgui.Vec2{Y: 220})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 280})
		imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
		if identify == nil {
			target = imgui.IDStr(label)
		} else {
			target = identify()
		}
		imgui.SetKeyboardFocusHere()
		h.v.DrawCutAnalysis()
		imgui.End()
	}
	h.step()
	imgui.SetNavCursorVisible(true)
	h.after = after
	h.step()
	for n := 0; n < 40 && imgui.CurrentContext().NavId() != target; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	if imgui.CurrentContext().NavId() != target {
		h.t.Fatalf("join control %q not focused", label)
	}
	selectionKey(h, imgui.KeyEnter)
}

func TestJoinNativeWorkflow(t *testing.T) {
	var worker *cut.Trimmer
	t.Cleanup(func() {
		if worker != nil {
			select {
			case <-worker.Done():
			case <-time.After(time.Second):
				t.Error("join worker survived native shutdown")
			}
		}
	})
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	if err := v.segments.list.Add(3*time.Second, 6*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	if err := v.segments.list.Add(0, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.loadSegment(0)
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Prepare all kept ranges", nil)
	if v.trim.worker == nil || !v.trim.all {
		t.Fatal("Prepare all control did not capture all kept ranges")
	}
	worker = v.trim.worker
	before := h.draws
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s := worker.Snapshot()
	if s.Error != "" || s.Join == nil || s.Plan != nil || h.draws-before < 3 {
		t.Fatalf("join preparation/UI progress failed: %+v", s)
	}
	if ranges := s.Join.Ranges(); s.Join.Count() != 2 || ranges[0].SourceStart != 3*time.Second || ranges[1].SourceStart != 0 {
		t.Fatal("join plan lost output order")
	}
	v.segments.selected = 1
	v.syncTrim()
	if !worker.Snapshot().Ready() {
		t.Fatal("changing only the selected row invalidated an all-range plan")
	}
	activateJoinControl(h, "Export kept ranges...", nil)
	if v.picker == nil || !v.picker.save {
		t.Fatal("Export kept ranges did not open Save")
	}
	v.resetTrim()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if worker.Snapshot().Ready() {
		t.Fatal("cancelled save retained join plan")
	}
	activateJoinControl(h, "Prepare all kept ranges", nil)
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if worker.Snapshot().Join == nil {
		t.Fatal(worker.Snapshot())
	}
	destination := filepath.Join(t.TempDir(), "joined.mp4")
	v.trim.accept = true
	v.startTrim(destination)
	if !worker.Snapshot().Exporting {
		t.Fatal("join export did not start")
	}
	v.segments.list.Move(0, 1)
	v.segments.list.Remove(1)
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s = worker.Snapshot()
	if s.Error != "" || s.Result.Path != destination || len(s.Result.Ranges) != 2 || s.Result.Ranges[0].SourceStart != 3*time.Second || s.Result.Duration != 6*time.Second {
		t.Fatalf("active join did not preserve its snapshot: %+v", s)
	}
	if err := v.segments.list.Add(3*time.Second, 6*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.prepareAllRanges()
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if !worker.Snapshot().Ready() {
		t.Fatal(worker.Snapshot())
	}
	v.segments.list.Remove(1)
	v.syncTrim()
	if worker.Snapshot().Ready() {
		t.Fatal("list edit left a stale join usable")
	}
	v.segments.selected = 0
	v.prepareTrim()
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if s := worker.Snapshot(); s.Plan == nil || s.Join != nil {
		t.Fatalf("single-range preparation regressed: %+v", s)
	}
}

func TestJoinGuidanceUsesOriginalRow(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	if err := v.segments.list.Add(0, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	if err := v.segments.list.Add(4*time.Second, 6*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.segments.selected = 0
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Prepare all kept ranges", nil)
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	s := v.trim.worker.Snapshot()
	if s.Guidance == nil || s.GuidanceIndex != 1 {
		t.Fatalf("wrong range received guidance: %+v", s)
	}
	label := "Set In to 00:00:03.000"
	activateJoinControl(h, label, func() imgui.ID {
		imgui.PushIDStr("prepared boundaries")
		imgui.PushIDInt(1)
		imgui.PushIDInt(int32(selectionIn))
		imgui.PushIDInt(0)
		id := imgui.IDStr(label)
		for range 4 {
			imgui.PopID()
		}
		return id
	})
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if a, b := v.segments.list.At(0); a != 0 || b != 3*time.Second {
		t.Fatal("guidance modified the first row")
	}
	if a, b := v.segments.list.At(1); a != 3*time.Second || b != 6*time.Second {
		t.Fatal("guidance did not update the second row")
	}
	if s := v.trim.worker.Snapshot(); s.Error != "" || s.Join == nil || s.Join.Count() != 2 {
		t.Fatalf("all-range preparation did not resume: %+v", s)
	}
}

func TestJoinNativeSourceEnd(t *testing.T) {
	path := os.Getenv("VIDEO_EDITOR_FRACTIONAL_VIDEO")
	if path == "" {
		t.Skip("set VIDEO_EDITOR_FRACTIONAL_VIDEO")
	}
	h := newTransportHarness(t, path)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return v.controlsAvailable() && !v.Source().Loading && v.Source().Error == "" })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	for _, bounds := range [][2]time.Duration{{0, 12500 * time.Millisecond}, {25 * time.Second, v.state.Duration}} {
		if err := v.segments.list.Add(bounds[0], bounds[1], v.state.Duration); err != nil {
			t.Fatal(err)
		}
	}
	v.prepareAllRanges()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	s := v.trim.worker.Snapshot()
	if s.Error != "" || s.Join == nil || s.Join.Ranges()[1].SourceEnd != v.state.Duration {
		t.Fatalf("native source-end selection %s rejected: %+v; guidance=%+v", v.state.Duration, s, s.Guidance)
	}
}

func TestJoinFailureScrollsToDiagnostic(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	for _, bounds := range [][2]time.Duration{{0, 3 * time.Second}, {3 * time.Second, 6 * time.Second}} {
		if err := v.segments.list.Add(bounds[0], bounds[1], v.state.Duration); err != nil {
			t.Fatal(err)
		}
	}
	var scroll float32
	requestBottom := false
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 220})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 200})
		imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
		v.DrawCutAnalysis()
		imgui.TextUnformatted(strings.Repeat("Extra panel content\n", 100))
		if requestBottom {
			imgui.SetScrollYFloat(imgui.ScrollMaxY())
			requestBottom = false
		}
		scroll = imgui.ScrollY()
		imgui.End()
	}
	h.step()
	v.prepareAllRanges()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if !v.trim.worker.Snapshot().Ready() {
		t.Fatal(v.trim.worker.Snapshot())
	}
	requestBottom = true
	h.step()
	h.step()
	if scroll < 1000 {
		t.Fatal("test panel did not start scrolled away from diagnostics")
	}
	destination := filepath.Join(t.TempDir(), "existing.mp4")
	if err := os.WriteFile(destination, []byte("preserve destination"), 0600); err != nil {
		t.Fatal(err)
	}
	v.trim.accept = true
	v.startTrim(destination)
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	h.step()
	h.step()
	s := v.trim.worker.Snapshot()
	if s.Error == "" || v.trim.lastError != s.Error || scroll > 300 {
		t.Fatalf("export failure remained hidden: scroll=%v state=%+v", scroll, s)
	}
	data, err := os.ReadFile(destination)
	if err != nil || string(data) != "preserve destination" {
		t.Fatal("failed export changed existing file")
	}
}
