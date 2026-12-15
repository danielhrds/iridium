//go:build native_smoke

package desktop

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/testmedia/require"
)

func TestPlayStopReturnsToStartPoint(t *testing.T) {
	ffmpeg := require.FFmpeg(t)
	video := filepath.Join(t.TempDir(), "play-start.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin",
		"-f", "lavfi", "-i", "nullsrc=s=160x96:r=20,geq=lum='32+50*mod(N,4)':cb=128:cr=128",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
		"-t", "6", "-c:v", "libx264", "-g", "20", "-c:a", "aac", video)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("FFmpeg: %v; %s", err, output)
	}

	h := newPreviewHarness(t, video)
	v := h.v
	v.project.startPaused = true
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() && v.state.Paused })
	const frame = 50 * time.Millisecond
	near := func(got, want time.Duration) bool { return got >= want-frame && got <= want+frame }
	settled := func() bool { return v.state.Paused && !v.player.Moving() && !v.state.Seeking && v.seekFinish == 0 }

	start := time.Second
	h.move(v.Seek(start), v.frames)
	stopAfter := func(stop func(), past time.Duration) {
		t.Helper()
		from := v.state.Position
		v.playStop()
		if !v.timelinePlaying() || !v.playStart.set || !near(v.playStart.at, from) {
			t.Fatalf("Play/stop started without a start point at %s: %+v", from, v.playStart)
		}
		h.wait(func() bool { return !v.state.Paused && v.state.Position >= past })
		stop()
		h.wait(settled)
	}

	t.Run("stop returns to the start point", func(t *testing.T) {
		stopAfter(v.playStop, start+600*time.Millisecond)
		if !near(v.state.Position, start) {
			t.Fatalf("stop landed at %s, want %s", v.state.Position, start)
		}
		if v.playStart.set {
			t.Fatal("start point survived the stop")
		}
	})

	t.Run("pause here keeps the position", func(t *testing.T) {
		stopAfter(v.pauseHere, start+600*time.Millisecond)
		paused := v.state.Position
		if paused < start+600*time.Millisecond {
			t.Fatalf("pause here moved back to %s", paused)
		}
		v.playStop()
		if !v.playStart.set || !near(v.playStart.at, paused) {
			t.Fatalf("next start point is %s, want the paused position %s", v.playStart.at, paused)
		}
		h.wait(func() bool { return !v.state.Paused && v.state.Position >= paused+300*time.Millisecond })
		v.playStop()
		h.wait(settled)
		if !near(v.state.Position, paused) {
			t.Fatalf("stop landed at %s, want %s", v.state.Position, paused)
		}
		h.move(v.Seek(start), v.frames)
	})

	t.Run("navigation during playback moves the start point", func(t *testing.T) {
		v.playStop()
		h.wait(func() bool { return !v.state.Paused && v.state.Position >= start+200*time.Millisecond })
		target := 3 * time.Second
		v.seekTimeline(target)
		if !near(v.playStart.at, target) {
			t.Fatalf("start point is %s after seeking to %s", v.playStart.at, target)
		}
		h.wait(func() bool { return !v.state.Paused && v.state.Position >= target+300*time.Millisecond })
		v.playStop()
		h.wait(settled)
		if !near(v.state.Position, target) {
			t.Fatalf("stop landed at %s, want %s", v.state.Position, target)
		}
		h.move(v.Seek(start), v.frames)
	})

	t.Run("preference keeps the stop position", func(t *testing.T) {
		v.playback.StopReturnsToStart = false
		defer func() { v.playback.StopReturnsToStart = true }()
		stopAfter(v.playStop, start+600*time.Millisecond)
		if v.state.Position < start+600*time.Millisecond {
			t.Fatalf("stop returned to %s although the preference is off", v.state.Position)
		}
	})
}
