//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestTimelineSequencePlayback(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	video := filepath.Join(t.TempDir(), "timeline.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin",
		"-f", "lavfi", "-i", "nullsrc=s=160x96:r=20,geq=lum='32+50*mod(N,4)':cb=128:cr=128",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
		"-t", "5", "-c:v", "libx264", "-g", "80", "-c:a", "aac", video)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("FFmpeg: %v; %s", err, output)
	}

	h := newPreviewHarness(t, video)
	h.capture = true
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	const firstIn, split, firstOut = 3 * time.Second, 3200 * time.Millisecond, 3450 * time.Millisecond
	const secondIn, secondOut = 500 * time.Millisecond, 900 * time.Millisecond
	for _, bounds := range [][2]time.Duration{{firstIn, split}, {split, firstOut}, {secondIn, secondOut}} {
		if err := v.segments.list.Add(bounds[0], bounds[1], v.selection.rangeValue.duration); err != nil {
			t.Fatal(err)
		}
	}
	v.toggleEditorPlayback()
	first := v.sequence.move
	if first == 0 || v.sequence.end != firstOut {
		t.Fatal("contiguous clips did not share one playback range")
	}
	h.wait(func() bool {
		return v.state.CompletedMove >= first && !v.state.Paused && v.state.Position >= split && v.state.Position < firstOut
	})
	h.wait(func() bool {
		return v.sequence.move > first && v.state.RangeEnd == secondOut && !v.state.Paused &&
			v.state.Position >= secondIn && v.state.Position < secondOut
	})
	h.wait(func() bool { return v.sequence.ended && v.state.Paused })
	const frame = 50 * time.Millisecond
	if v.state.Position < secondOut-frame || v.state.Position >= secondOut {
		t.Fatalf("sequence clock finished at %s, outside the last frame interval before %s", v.state.Position, secondOut)
	}
	finalPixel := h.pixel
	h.move(v.Seek(secondOut-frame), v.frames)
	if h.pixel != finalPixel {
		t.Fatalf("final composition pixel=%#x, precise seek to last kept frame=%#x", finalPixel, h.pixel)
	}

	h.move(v.Seek(secondIn), v.frames)
	for _, step := range []struct {
		direction int
		want      time.Duration
	}{{-1, firstOut - frame}, {1, secondIn}} {
		before := v.frames
		v.stepEditor(step.direction)
		h.wait(func() bool { return v.sequenceStep.move == 0 && v.state.Paused && v.frames > before })
		if v.state.Position != step.want {
			t.Fatalf("step %d landed at %s, want %s", step.direction, v.state.Position, step.want)
		}
	}
}
