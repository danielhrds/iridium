//go:build native_smoke

package desktop

import (
	"os"
	"slices"
	"testing"
	"time"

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
	v.analyzeCuts()
	if !v.cuts.submitted || v.cuts.worker == nil {
		t.Fatal("analysis was not submitted")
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
	v.analyzeCuts()
	h.wait(func() bool { return !worker.Snapshot().Loading })
	if s = worker.Snapshot(); s.Error != "" || s.Report.Verdict != cut.Adjustment || !s.Report.Ranges[0].In.PreviousVerified || !s.Report.Ranges[0].In.NextVerified {
		t.Fatalf("boundary guidance not visible to UI: %+v", s)
	}
	v.setCutFormat(domain.MKV)
	if v.cuts.format != domain.MKV || v.cuts.submitted {
		t.Fatal("container change retained old analysis")
	}
	v.analyzeCuts()
	path := v.Source().Path
	v.Open(path)
	if v.exit.open == nil || v.exit.open.path != path {
		t.Fatal("source replacement did not ask to discard edited ranges")
	}
	v.openPending()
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
