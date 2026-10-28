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
	"video-editor/internal/source"
)

func TestTrimNativeWorkflow(t *testing.T) {
	var worker *cut.Trimmer
	t.Cleanup(func() {
		if worker != nil {
			select {
			case <-worker.Done():
			case <-time.After(time.Second):
				t.Error("export worker survived native shutdown")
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
	v.segments.selected = 0
	var prepareID imgui.ID
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 240})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 260})
		imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
		prepareID = imgui.IDStr("Prepare selected range")
		v.DrawCutAnalysis()
		imgui.End()
	}
	after := h.after
	h.after = func() {
		imgui.SetNextWindowFocus()
		imgui.SetNextWindowPos(imgui.Vec2{Y: 240})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 260})
		imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
		imgui.SetKeyboardFocusHereV(3)
		v.DrawCutAnalysis()
		imgui.End()
	}
	h.step()
	imgui.SetNavCursorVisible(true)
	h.after = after
	h.step()
	if imgui.CurrentContext().NavId() != prepareID {
		t.Fatal("Prepare native control not focused")
	}
	selectionKey(h, imgui.KeyEnter)
	if v.trim.worker == nil {
		t.Fatal("Prepare control did not start planning")
	}
	worker = v.trim.worker
	before := h.draws
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s := worker.Snapshot()
	if s.Error != "" || s.Plan == nil || h.draws-before < 3 {
		t.Fatalf("planning/UI progress failed: %+v", s)
	}
	start, end := s.Plan.Requested()
	if start != 3*time.Second || end != 6*time.Second {
		t.Fatal("planner did not capture selected range")
	}
	v.requestTrimSave()
	if v.picker == nil || !v.picker.save {
		t.Fatal("save picker did not open")
	}
	v.resetTrim()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if worker.Snapshot().Busy || worker.Snapshot().Plan != nil {
		t.Fatal("cancelled picker retained active export")
	}
	v.prepareTrim()
	h.wait(func() bool { return !worker.Snapshot().Busy })
	destination := filepath.Join(t.TempDir(), "selected.mp4")
	v.startTrim(destination)
	if !worker.Snapshot().Exporting {
		t.Fatal("export request refused")
	}
	if err := v.segments.list.Update(0, 4*time.Second, 6*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	// Editing the list cannot change the export snapshot already running.
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s = worker.Snapshot()
	if s.Error != "" || s.Result.Path != destination || len(s.Result.Streams) != 1 || s.Result.Streams[0].Start != 3*time.Second || s.Result.Streams[0].End != 6*time.Second {
		t.Fatalf("wrong selected-range export: %+v", s)
	}
	if _, err := os.Stat(destination); err != nil {
		t.Fatal(err)
	}
	v.prepareTrim()
	// Native cleanup cancels any remaining work before releasing the host.
}

func TestAutomaticSelectionEditInvalidatesPreparedTrim(t *testing.T) {
	h := segmentsHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	if err := v.segments.list.Add(3*time.Second, 6*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.loadSegment(0)
	v.prepareTrim()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if s := v.trim.worker.Snapshot(); s.Error != "" || s.Plan == nil {
		t.Fatalf("could not prepare the original range: %+v", s)
	}
	segmentText(h, selectionOut, "00:00:05.000")
	if _, end := v.segments.list.At(0); end != 5*time.Second || v.trim.worker.Snapshot().Plan != nil {
		t.Fatal("automatic edit left the previous export plan usable")
	}
	segmentText(h, selectionOut, "00:00:06.000")
	v.prepareTrim()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if v.trim.worker.Snapshot().Plan == nil {
		t.Fatal("restored range did not prepare")
	}
	segmentAction(h, "New selection")
	h.step()
	if v.segments.selected != -1 || v.trim.worker.Snapshot().Plan != nil {
		t.Fatal("starting a new selection retained the selected range's export plan")
	}
	v.requestTrimSave()
	if v.picker != nil {
		t.Fatal("a stale prepared range opened the export picker")
	}
}

func TestTrimMissingMetadataReportsWhyPreparationCannotStart(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	path := v.Source().Path
	v.source.Close()
	select {
	case <-v.source.Done():
	case <-time.After(time.Second):
		t.Fatal("old metadata worker did not close")
	}
	v.source = source.New(filepath.Join(t.TempDir(), "missing-ffprobe.exe"), nil)
	v.source.Load(path)
	if err := v.segments.list.Add(0, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	h.wait(func() bool { return !v.Source().Loading })
	v.prepareTrim()
	if v.trim.worker != nil || !strings.Contains(v.trim.error, "Cannot prepare export:") || !strings.Contains(v.trim.error, "ffprobe") {
		t.Fatalf("preparation silently refused: error=%q source=%+v", v.trim.error, v.Source())
	}
	h.after = func() { imgui.Begin("Stream copy"); v.DrawCutAnalysis(); imgui.End() }
	h.step()
}
