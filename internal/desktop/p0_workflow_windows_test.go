//go:build native_smoke

package desktop

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func TestP0OBSWorkflow(t *testing.T) {
	path := os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if path == "" || os.Getenv("VIDEO_EDITOR_FFMPEG_PATH") == "" || os.Getenv("VIDEO_EDITOR_FFPROBE_PATH") == "" {
		t.Skip("set VIDEO_EDITOR_SMOKE_VIDEO and media tool paths for the real-recording workflow")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	original := workflowFileHash(t, path)
	t.Cleanup(func() {
		if workflowFileHash(t, path) != original {
			t.Error("P0 workflow changed the original recording")
		}
	})
	h := newPreviewHarness(t, path)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool {
		return v.controlsAvailable() && v.selection.rangeValue.ready() && !v.Source().Loading && v.frames > 0
	})
	if v.Source().Path != path || v.Source().Error != "" {
		t.Fatalf("original recording was not loaded: %+v", v.Source())
	}
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	request, available := v.cutRequest()
	if !available || !request.WholeSource || len(request.AudioStreams) == 0 {
		t.Fatal("whole-recording export or embedded audio was unavailable")
	}
	source := v.Source().Metadata
	var video probe.Stream
	for _, stream := range source.Streams {
		if stream.Index == request.VideoStream {
			video = stream
		}
	}
	keys := workflowKeyframes(t, v.options.FFprobePath, source, video)
	drawSegments := func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 250})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 250})
		imgui.BeginV("Segments", nil, imgui.WindowFlagsNoDecoration)
		v.DrawSegments()
		imgui.End()
	}
	h.after = drawSegments
	for index := range 3 {
		if err := v.setSelection(keys[index], keys[index+1]); err != nil {
			t.Fatal(err)
		}
		segmentAction(h, "Add selection")
		if v.segments.list.Len() != index+1 {
			t.Fatalf("selection %d was not added: %s", index, v.segments.error)
		}
		segmentAction(h, "New selection")
	}
	all := v.segments.list.Ranges()
	kept := []domain.TimeRange{all[0], all[2]}
	v.loadSegment(1)
	for _, action := range []string{"Remove", "Undo", "Redo"} {
		segmentAction(h, action)
		expected := kept
		if action == "Undo" {
			expected = all
		}
		if !slices.Equal(v.segments.list.Ranges(), expected) {
			t.Fatalf("%s lost the edited ranges: %+v", action, v.segments.list.Ranges())
		}
	}
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Prepare all kept ranges", nil)
	if v.trim.worker == nil {
		t.Fatal("stream-copy preparation was not submitted")
	}
	h.waitFor(time.Minute, func() bool { return !v.trim.worker.Snapshot().Busy })
	copied := v.trim.worker.Snapshot()
	if copied.Error != "" || copied.Join == nil || copied.Join.Count() != 2 {
		t.Fatalf("stream-copy preparation: %+v", copied)
	}
	if copied.Join.Adjusted {
		activateJoinControl(h, "Accept packet bounds and spacing", nil)
		if !v.trim.accept {
			t.Fatal("displayed stream-copy adjustments were not accepted")
		}
	}
	dir := t.TempDir()
	copyPath := filepath.Join(dir, "OBS cut espaço 試験.mp4")
	v.startTrim(copyPath)
	if !v.trim.worker.Snapshot().Exporting {
		t.Fatal("stream-copy export was not submitted")
	}
	h.waitFor(time.Minute, func() bool { return !v.trim.worker.Snapshot().Busy })
	copied = v.trim.worker.Snapshot()
	if copied.Error != "" || copied.Result.Path != copyPath || len(copied.Result.Ranges) != 2 {
		t.Fatalf("stream-copy export: %+v", copied)
	}
	activateJoinControl(h, "Precise / Re-encode", nil)
	e := &v.encoding
	e.initialize()
	e.fps, e.limitSize, e.customSizeLimit, e.customMaxMB = 60, true, true, "2"
	v.encodeSettingsChanged()
	activateJoinControl(h, "Prepare all kept ranges", nil)
	if e.worker == nil {
		t.Fatal("size-limited preparation was not submitted")
	}
	h.waitFor(time.Minute, func() bool { return !e.worker.Snapshot().Busy })
	prepared := e.worker.Snapshot()
	if prepared.Error != "" || prepared.Plan == nil || prepared.Plan.Timeline().MaxBytes() != 2_000_000 || prepared.Plan.Timeline().Cadence() == nil {
		t.Fatalf("60 FPS / maximum-size preparation: %+v", prepared)
	}
	cadence := prepared.Plan.Timeline().Cadence()
	encodedPath := filepath.Join(dir, "OBS 60 FPS 2 MB.mp4")
	started := time.Now()
	v.startEncode(encodedPath)
	if !e.worker.Snapshot().Exporting {
		t.Fatal("size-limited export was not submitted")
	}
	h.waitFor(2*time.Minute, func() bool { return !e.worker.Snapshot().Busy })
	encoded := e.worker.Snapshot()
	if encoded.Error != "" || encoded.Result.Path != encodedPath || encoded.Result.Bytes <= 0 || encoded.Result.Bytes > 2_000_000 {
		t.Fatalf("60 FPS / maximum-size export: %+v", encoded)
	}
	if info, err := os.Stat(encodedPath); err != nil || info.Size() != encoded.Result.Bytes {
		t.Fatalf("actual file size disagrees with the completed export: %v", err)
	}
	t.Logf("%s: kept=%v; copy=%s; encode=%s, %d bytes, %d frames at %d FPS, elapsed=%s", filepath.Base(path), kept, copied.Result.Duration, encoded.Result.Duration, encoded.Result.Bytes, cadence.Frames, cadence.FrameRate.Numerator, time.Since(started))
	if !slices.Equal(v.segments.list.Ranges(), kept) {
		t.Fatal("export changed the edit history")
	}
	for _, output := range []struct{ path, codec string }{{copyPath, video.Codec}, {encodedPath, "h264"}} {
		metadata, err := probe.Read(context.Background(), v.options.FFprobePath, output.path)
		if err != nil {
			t.Fatal(err)
		}
		if len(metadata.Streams) != 1+len(request.AudioStreams) || metadata.Streams[0].Codec != output.codec || metadata.Streams[0].Video == nil || metadata.Streams[0].Video.Width != video.Video.Width || metadata.Streams[0].Video.Height != video.Video.Height {
			t.Fatalf("output lost video geometry, codec or audio streams: %+v", metadata)
		}
		for _, stream := range metadata.Streams[1:] {
			if stream.Audio == nil {
				t.Fatal("embedded audio stream was lost")
			}
		}
		if output.path == encodedPath {
			assertWorkflowCadence(t, v.options.FFprobePath, metadata, cadence.Frames)
		}
		v.Open(output.path)
		h.wait(func() bool {
			return v.controlsAvailable() && !v.Source().Loading && v.Source().Path == output.path && v.frames >= 3 && !v.state.Paused
		})
		if v.Source().Error != "" || v.segments.list.Len() != 0 {
			t.Fatal("export could not be reopened as a new source")
		}
		v.player.SetPaused(true)
		h.wait(func() bool { return v.state.Paused })
		for _, target := range []time.Duration{v.state.Duration / 2, v.state.Duration - 100*time.Millisecond} {
			h.move(v.Seek(target), v.frames)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("export left temporary artifacts: %v, %v", entries, err)
	}
}

func workflowKeyframes(t *testing.T, executable string, source probe.Metadata, video probe.Stream) []time.Duration {
	t.Helper()
	if video.Video == nil || video.TimeBase == nil {
		t.Fatal("recording has no timed video stream")
	}
	origin := time.Duration(0)
	if source.StartTime != nil {
		origin = *source.StartTime
	}
	var keys []time.Duration
	err := probe.ScanPackets(context.Background(), executable, source.Path, func(packet probe.Packet) error {
		if packet.Stream != video.Index || packet.PTS == nil || !strings.Contains(packet.Flags, "K") || len(keys) == 4 {
			return nil
		}
		nanoseconds, err := domain.RescaleTicks(*packet.PTS, *video.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
		if err != nil {
			return err
		}
		keys = append(keys, time.Duration(nanoseconds)-origin)
		return nil
	})
	if err != nil || len(keys) != 4 {
		t.Fatalf("recording needs four keyframes for three editable ranges: %v, %v", keys, err)
	}
	return keys
}

func assertWorkflowCadence(t *testing.T, executable string, metadata probe.Metadata, frames int64) {
	t.Helper()
	video := metadata.Streams[0]
	if video.TimeBase == nil || frames <= 0 {
		t.Fatal("export has no measurable video cadence")
	}
	seen := make([]bool, frames)
	var count int64
	err := probe.ScanPackets(context.Background(), executable, metadata.Path, func(packet probe.Packet) error {
		if packet.Stream != video.Index {
			return nil
		}
		if packet.PTS == nil {
			return errors.New("video packet has no presentation timestamp")
		}
		frame, err := domain.RescaleTicks(*packet.PTS, *video.TimeBase, domain.Rational{Numerator: 1, Denominator: 60})
		if err != nil {
			return err
		}
		actual := domain.Timestamp{Ticks: *packet.PTS, TimeBase: *video.TimeBase}
		expected := domain.Timestamp{Ticks: frame, TimeBase: domain.Rational{Numerator: 1, Denominator: 60}}
		order, err := actual.Compare(expected)
		if err != nil || order != 0 || frame < 0 || frame >= frames || seen[frame] {
			return fmt.Errorf("invalid or repeated 60 FPS timestamp: %+v", packet)
		}
		seen[frame] = true
		count++
		return nil
	})
	if err != nil || count != frames {
		t.Fatalf("output cadence: %d/%d frames, %v", count, frames, err)
	}
}

func workflowFileHash(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	_, copyErr := io.Copy(digest, file)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	return [sha256.Size]byte(digest.Sum(nil))
}
