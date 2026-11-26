//go:build native_smoke

package desktop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
)

func TestWholeSourceSelectionUsesProbedDuration(t *testing.T) {
	executable := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if executable == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	workspace, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := workspace.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fixture, err := workspace.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{"-f", "lavfi", "-i", "color=size=96x64:rate=60", "-frames:v", "17", "-c:v", "libx264", "-threads", "1", "-bf", "0", "-movie_timescale", "1000000", "-f", "mp4"}, OutputName: "fractional.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	h := newTransportHarness(t, fixture.OutputPath)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	duration := v.Source().Metadata.Duration
	if duration == nil || v.state.Duration <= *duration {
		t.Fatalf("fixture did not expose the player/probe duration difference: player=%s, probe=%v", v.state.Duration, duration)
	}
	if v.selection.rangeValue.end() != *duration {
		t.Fatal("initial selection did not use the probed duration")
	}
	v.options.FFmpegPath = executable
	v.segments.selected = -1
	if err := v.setSelection(0, *duration/2); err != nil {
		t.Fatal(err)
	}
	v.encoding.initialize()
	v.encoding.limitSize, v.encoding.sizePresetMB = true, 20
	for _, all := range []bool{false, true} {
		request, err := v.encodeRequest(all)
		if err != nil || len(request.Project.Clips) != 1 || request.Project.Clips[0].Range.End != selectionTimestamp(*duration) {
			t.Fatalf("empty list did not resolve to the whole source: %+v, %v", request.Project, err)
		}
	}
	request, available := v.cutRequest()
	if !available || !request.WholeSource || len(request.Ranges) != 0 {
		t.Fatalf("whole-source stream copy was unavailable: %+v", request)
	}
	v.prepareTrim()
	if v.trim.worker == nil {
		t.Fatal("whole-source stream copy was not submitted")
	}
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	copyState := v.trim.worker.Snapshot()
	if copyState.Error != "" || copyState.Plan == nil {
		t.Fatalf("whole-source stream copy was not prepared: %+v", copyState)
	}
	if start, end := copyState.Plan.Requested(); start != 0 || end != v.state.Duration {
		t.Fatalf("whole-source stream copy changed its range: %s..%s", start, end)
	}
	v.setExportMode(domain.Reencode)
	v.prepareEncode(false)
	if v.encoding.worker == nil {
		t.Fatal("whole-source re-encoding was not submitted")
	}
	h.wait(func() bool { return !v.encoding.worker.Snapshot().Busy })
	encoded := v.encoding.worker.Snapshot()
	if encoded.Error != "" || encoded.Plan == nil || encoded.Plan.Timeline().MaxBytes() != 20_000_000 {
		t.Fatalf("whole-source size export was not prepared: %+v", encoded)
	}
	output := filepath.Join(t.TempDir(), "whole.mp4")
	v.startEncode(output)
	if !v.encoding.worker.Snapshot().Exporting {
		t.Fatal("whole-source export did not start")
	}
	h.wait(func() bool { return !v.encoding.worker.Snapshot().Busy })
	encoded = v.encoding.worker.Snapshot()
	if encoded.Error != "" || encoded.Result.Path != output || encoded.Result.Bytes > 20_000_000 {
		t.Fatalf("whole-source export failed: %+v", encoded)
	}
	if v.segments.list.Len() != 0 || v.segments.list.CanUndo() {
		t.Fatal("implicit whole-source export changed the edit history")
	}
	v.addSelection()
	if v.segments.list.Len() != 1 {
		t.Fatal("whole-source selection was not added")
	}
	start, end := v.segments.list.At(0)
	if start != 0 || end != *duration/2 {
		t.Fatalf("explicit selection changed its range: %s..%s", start, end)
	}
	explicit, err := v.encodeRequest(true)
	if err != nil || explicit.Project.Clips[0].Range.End != selectionTimestamp(end) {
		t.Fatalf("explicit range was replaced by the whole source: %+v, %v", explicit.Project, err)
	}
	for _, step := range []struct {
		action string
		apply  func()
	}{{"Remove", v.removeSelectedSegment}, {"Undo", func() { v.undoSegments(false) }}, {"Redo", func() { v.undoSegments(true) }}} {
		action := step.action
		step.apply()
		expected := *duration
		if action == "Undo" {
			expected = end
		}
		request, err := v.encodeRequest(true)
		if err != nil || request.Project.Clips[0].Range.End != selectionTimestamp(expected) {
			t.Fatalf("%s did not restore the intended export range: %+v, %v", action, request.Project, err)
		}
	}
	if err := v.setSelection(0, *duration+time.Nanosecond); err == nil {
		t.Fatal("out-of-bounds selection was accepted")
	}
}

func (u *selectionControls) set(edge selectionEdge, position time.Duration) {
	if err := u.rangeValue.setEdge(edge, position); err != nil {
		u.errors[edge-1] = err.Error()
		return
	}
	u.errors[edge-1], u.dirty[edge-1] = "", false
	u.text[edge-1] = timecode(position, true)
}

func selectionHarness(t *testing.T) *transportHarness {
	t.Helper()
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Skip("media fixtures unavailable")
	}
	h := newTransportHarness(t, video)
	h.wait(func() bool { return h.v.controlsAvailable() && h.v.selection.rangeValue.ready() && !h.v.state.Paused })
	h.v.player.SetPaused(true)
	h.wait(func() bool { return h.v.state.Paused })
	h.move(h.v.Seek(0), h.v.frames)
	return h
}

func selectionKey(h *transportHarness, key imgui.Key) {
	h.t.Helper()
	processSelectionInput(h)
	io := imgui.CurrentIO()
	io.AddKeyEvent(key, true)
	h.step()
	processSelectionInput(h)
	if h.traceInput != nil {
		h.traceInput(fmt.Sprintf("key %d down", key))
	}
	io.AddKeyEvent(key, false)
	h.step()
	processSelectionInput(h)
	if h.traceInput != nil {
		h.traceInput(fmt.Sprintf("key %d up", key))
	}
}

func processSelectionInput(h *transportHarness) {
	h.t.Helper()
	// ImGui can spread queued key transitions and text over multiple frames.
	for frame := 0; frame < 32 && imgui.CurrentContext().InputEventsQueue().Size > 0; frame++ {
		h.step()
		if h.traceInput != nil {
			h.traceInput("processing queued input")
		}
	}
	if queued := imgui.CurrentContext().InputEventsQueue().Size; queued != 0 {
		h.t.Fatalf("input did not settle: %d queued events", queued)
	}
}
