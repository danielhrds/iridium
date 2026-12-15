//go:build native_smoke

package desktop

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"video-editor/internal/testmedia/require"
)

func TestViewerModeTrimAndFolderNavigation(t *testing.T) {
	ffmpeg := require.FFmpeg(t)
	dir := t.TempDir()
	base := time.Date(2026, 12, 9, 21, 0, 0, 0, time.UTC)
	var videos [3]string
	for i := range videos {
		videos[i] = filepath.Join(dir, fmt.Sprintf("clip-%c.mp4", 'c'-i))
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin",
			"-f", "lavfi", "-i", fmt.Sprintf("color=c=0x%02x%02x%02x:s=160x96:r=20", 40+60*i, 40+60*i, 40+60*i),
			"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
			"-t", "2", "-c:v", "libx264", "-g", "10", "-c:a", "aac", videos[i])
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("FFmpeg: %v; %s", err, output)
		}
		// Names sort in reverse, so the order below only holds when it follows the dates.
		if err := os.Chtimes(videos[i], base, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}

	h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: videos[1], ViewerMode: true})
	h.editor = true
	v := h.v
	v.project.startPaused = true
	opened := func(path string) func() bool {
		return func() bool {
			f := &v.viewer.folder
			return v.Source().Path == path && v.controlsAvailable() && v.selection.rangeValue.ready() && v.state.Paused &&
				f.path == path && len(f.files) == len(videos)
		}
	}
	h.wait(opened(videos[1]))
	if !v.viewer.active || v.viewer.folder.index != 1 {
		t.Fatalf("viewer active=%t at folder index %d, want the middle video by date", v.viewer.active, v.viewer.folder.index)
	}
	if name, counter := v.viewerTitle(); name != filepath.Base(videos[1]) || counter != "2 of 3" {
		t.Fatalf("title %q %q", name, counter)
	}

	h.move(v.Seek(500*time.Millisecond), v.frames)
	v.markViewerTrim(true)
	h.move(v.Seek(1500*time.Millisecond), v.frames)
	v.markViewerTrim(false)
	start, end, trimmed, editable := v.viewerTrim()
	if !trimmed || !editable || start != 500*time.Millisecond || end != 1500*time.Millisecond {
		t.Fatalf("trim = %s–%s trimmed=%t editable=%t", start, end, trimmed, editable)
	}
	h.step()

	v.stepVideo(1)
	if v.viewer.confirm != 1 || v.Source().Path != videos[1] {
		t.Fatalf("an unsaved trim did not ask before opening the next video (confirm=%d)", v.viewer.confirm)
	}
	h.step()
	v.viewer.confirm = 0 // the Discard button
	v.openFolderVideo(1)
	h.wait(opened(videos[2]))
	if _, _, trimmed, _ := v.viewerTrim(); trimmed {
		t.Fatal("the discarded trim followed the next video")
	}
	if v.hasVideoStep(1) {
		t.Fatal("the newest video offers a next video")
	}
	v.stepVideo(1)
	if v.viewer.confirm != 0 || v.Source().Path != videos[2] {
		t.Fatal("stepping past the last video did something")
	}

	v.stepVideo(-1)
	h.wait(opened(videos[1]))

	v.openInEditor()
	if v.viewer.active {
		t.Fatal("Open in editor left viewer mode on")
	}
	frames := v.frames
	h.wait(func() bool { return v.frames > frames || h.draws > 3 })
	v.enterViewerMode()
	h.step()
	if !v.viewer.active || v.Source().Path != videos[1] {
		t.Fatal("switching back to viewer mode lost the video")
	}
}

// TestViewerModeCapture saves screenshots of viewer mode for review. It runs only when
// VIDEO_EDITOR_VIEWER_CAPTURE names an output folder.
func TestViewerModeCapture(t *testing.T) {
	out := os.Getenv("VIDEO_EDITOR_VIEWER_CAPTURE")
	if out == "" {
		t.Skip("set VIDEO_EDITOR_VIEWER_CAPTURE to an output folder to capture viewer mode")
	}
	require.AllowMissing(t)
	media := require.SmokeVideo(t)
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: media, ViewerMode: true})
	h.editor = true
	v := h.v
	v.project.startPaused = true
	smokeWindow(0, 1440, 900)
	h.wait(func() bool {
		return v.controlsAvailable() && v.selection.rangeValue.ready() && v.state.Paused && v.viewer.folder.path == media
	})
	save := func(name string) {
		t.Helper()
		for range 8 {
			h.step()
			time.Sleep(15 * time.Millisecond)
		}
		var captured *image.RGBA
		var captureErr error
		h.afterDraw = func() { captured, captureErr = smokeCaptureBackbuffer() }
		h.step()
		h.afterDraw = nil
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		f, err := os.Create(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, captured); err != nil {
			t.Fatal(err)
		}
	}
	duration := v.selection.rangeValue.duration
	h.move(v.Seek(duration/5), v.frames)
	v.markViewerTrim(true)
	h.move(v.Seek(duration*3/5), v.frames)
	v.markViewerTrim(false)
	h.move(v.Seek(duration*2/5), v.frames)
	save("viewer_trim.png")
	v.viewer.saveMenu = true
	save("viewer_save_menu.png")
	v.viewer.saveMenu = false
	h.move(v.Seek(duration/5), v.frames)
	v.playStop()
	h.wait(func() bool { return !v.state.Paused && v.state.Position > duration/5+150*time.Millisecond })
	var playing *image.RGBA
	h.afterDraw = func() { playing, _ = smokeCaptureBackbuffer() }
	h.step()
	h.afterDraw = nil
	if playing != nil {
		if f, err := os.Create(filepath.Join(out, "viewer_playing.png")); err == nil {
			png.Encode(f, playing)
			f.Close()
		}
	}
	v.playStop()
	h.wait(func() bool { return v.state.Paused && !v.player.Moving() && !v.state.Seeking })
	v.openInEditor()
	save("editor_after_viewer.png")
}

// TestViewerSwitchLatency measures previous/next video until the first rendered frame. It runs
// only when VIDEO_EDITOR_VIEWER_SWITCH_ROUNDS is set.
func TestViewerSwitchLatency(t *testing.T) {
	rounds := 0
	if _, err := fmt.Sscan(os.Getenv("VIDEO_EDITOR_VIEWER_SWITCH_ROUNDS"), &rounds); err != nil || rounds <= 0 {
		t.Skip("set VIDEO_EDITOR_VIEWER_SWITCH_ROUNDS to measure viewer video switching")
	}
	require.AllowMissing(t)
	media := require.SmokeVideo(t)
	h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: media, ViewerMode: true})
	h.editor = true
	v := h.v
	v.project.startPaused = true
	h.wait(func() bool {
		return v.controlsAvailable() && v.frames > 0 && len(v.viewer.folder.files) > 1 && v.viewer.folder.path == media
	})
	var samples []time.Duration
	direction := 1
	for range rounds {
		if !v.hasVideoStep(direction) {
			direction = -direction
		}
		target := v.viewer.folder.files[v.viewer.folder.index+direction]
		start := time.Now()
		v.stepVideo(direction)
		h.wait(func() bool { return v.Source().Path == target && v.controlsAvailable() && v.frames > 0 })
		samples = append(samples, time.Since(start))
		h.wait(func() bool { return v.state.Paused && !v.player.Moving() })
	}
	slices.Sort(samples)
	at := func(p float64) time.Duration { return samples[min(len(samples)-1, int(p*float64(len(samples))))] }
	t.Logf("viewer switch to first frame over %d switches: p50 %.1f ms, p95 %.1f ms, max %.1f ms", len(samples),
		float64(at(0.50))/1e6, float64(at(0.95))/1e6, float64(samples[len(samples)-1])/1e6)
}

func TestViewerListeningVolume(t *testing.T) {
	h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: require.SmokeVideo(t), ViewerMode: true})
	h.editor = true
	v := h.v
	v.project.startPaused = true
	h.wait(func() bool { return v.controlsAvailable() && v.state.Loaded })
	volume := func() float64 {
		got, err := v.player.OutputVolume()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if v.playback.Volume != 100 {
		t.Fatalf("default listening volume %d", v.playback.Volume)
	}
	v.setListeningVolume(35, false)
	h.wait(func() bool { return volume() == 35 })
	v.toggleListeningMute()
	h.wait(func() bool { return volume() == 0 })
	if v.playback.Volume != 0 {
		t.Fatalf("mute left the volume at %d", v.playback.Volume)
	}
	v.toggleListeningMute()
	h.wait(func() bool { return volume() == 35 })
	v.setListeningVolume(140, false)
	h.wait(func() bool { return volume() == 100 })
	h.step()
}
