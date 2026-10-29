//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
)

func TestReencodeNativeWorkflow(t *testing.T) {
	var worker *reencode.Worker
	t.Cleanup(func() {
		if worker == nil {
			return
		}
		select {
		case <-worker.Done():
		case <-time.After(time.Second):
			t.Error("encoder survived native shutdown")
		}
	})
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	if err := v.segments.list.Add(0, time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	if err := v.segments.list.Add(2*time.Second, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.segments.selected = 0
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Precise / Re-encode", nil)
	if v.encoding.mode != domain.Reencode {
		t.Fatal("re-encode control did not change the export mode")
	}
	e := &v.encoding
	e.profile.Resolution = reencode.Resolution{Width: 320, Height: 180}
	e.profile.Speed = "fast"
	e.fps = 60
	v.encodeSettingsChanged()
	activateJoinControl(h, "Prepare selected range", nil)
	if e.worker == nil {
		t.Fatal("native prepare button did not submit re-encoding")
	}
	worker = e.worker
	before := h.draws
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s := worker.Snapshot()
	if s.Error != "" || s.Plan == nil || h.draws-before < 2 {
		t.Fatalf("native planning failed: %+v, draws %d", s, h.draws-before)
	}
	if s.Plan.Profile().Resolution != (reencode.Resolution{Width: 320, Height: 180}) || s.Plan.Timeline().Cadence().FrameRate.Numerator != 60 {
		t.Fatal("prepared snapshot lost settings")
	}
	if err := v.segments.list.Update(0, 0, 1500*time.Millisecond, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	h.step()
	if worker.Snapshot().Plan != nil {
		t.Fatal("edited ranges retained a stale plan")
	}
	v.prepareEncode(false)
	h.wait(func() bool { return !worker.Snapshot().Busy })
	v.requestEncodeSave()
	if v.picker == nil || v.picker.saveMode != domain.Reencode {
		t.Fatal("re-encode save picker did not capture its mode")
	}
	v.resetEncode()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if worker.Snapshot().Plan != nil {
		t.Fatal("cancelled picker retained a prepared export")
	}
	v.prepareEncode(true)
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if s = worker.Snapshot(); s.Error != "" || s.Plan == nil {
		t.Fatalf("prepare all: %+v", s)
	}
	out := filepath.Join(t.TempDir(), "reencoded.mp4")
	v.startEncode(out)
	if !worker.Snapshot().Exporting {
		t.Fatal("re-encode did not start")
	}
	if err := v.segments.list.Update(0, 0, 2*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	before = h.draws
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s = worker.Snapshot()
	if s.Error != "" || s.Result.Path != out || h.draws-before < 2 {
		t.Fatalf("native export failed: %+v, draws %d", s, h.draws-before)
	}
	metadata, err := probe.Read(context.Background(), v.options.FFprobePath, out)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Streams[0].Video.Width != 320 || metadata.Streams[0].Video.Height != 180 || s.Result.Duration != 2500*time.Millisecond {
		t.Fatalf("export snapshot changed while editing: %+v", s.Result)
	}
	e.profile.Resolution = reencode.Resolution{Width: 319, Height: 180}
	v.encodeSettingsChanged()
	v.prepareEncode(false)
	if !strings.Contains(e.error, "even values") || worker.Snapshot().Busy {
		t.Fatalf("invalid dimensions reached the worker: %s", e.error)
	}
	e.profile.Resolution = reencode.Resolution{}
	v.encodeSettingsChanged()
	v.prepareEncode(false)
	v.Open(v.Source().Path)
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if worker.Snapshot().Plan != nil {
		t.Fatal("source replacement retained a stale software export")
	}
}
