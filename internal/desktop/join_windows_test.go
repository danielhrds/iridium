//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/cut"
	"video-editor/internal/testmedia/require"
)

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
	v.prepareAllRanges()
	if v.trim.worker == nil || !v.trim.all {
		t.Fatal("preparing all ranges did not capture all kept ranges")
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
	v.requestTrimSave()
	if v.picker == nil || !v.picker.save {
		t.Fatal("exporting kept ranges did not open Save")
	}
	v.resetTrim()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if worker.Snapshot().Ready() {
		t.Fatal("cancelled save retained join plan")
	}
	v.prepareAllRanges()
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
	v.prepareAllRanges()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	s := v.trim.worker.Snapshot()
	if s.Guidance == nil || s.GuidanceIndex != 1 {
		t.Fatalf("wrong range received guidance: %+v", s)
	}
	previous := s.Guidance.In.Previous
	if previous == nil || !s.Guidance.In.PreviousVerified || *previous != 3*time.Second {
		t.Fatalf("guidance did not offer the verified previous boundary: %+v", s.Guidance.In)
	}
	// Accepting a suggestion applies it to the guided row and prepares all ranges again.
	if !v.applyVideoBoundary(s.GuidanceIndex, selectionIn, *previous) {
		t.Fatal(v.cuts.actionError)
	}
	v.prepareCopy(true)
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
	require.AllowMissing(t)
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
