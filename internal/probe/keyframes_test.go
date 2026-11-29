package probe

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/testmedia/require"
)

func TestMaxKeyframeInterval(t *testing.T) {
	// Unsorted keyframes (e.g. out-of-order packets) must be sorted before measuring gaps.
	got := maxKeyframeInterval([]time.Duration{4 * time.Second, 0, 2 * time.Second, 8 * time.Second}, 9*time.Second, true)
	if got != 4*time.Second {
		t.Fatalf("got %s, want 4s", got)
	}
	// Short GOP stays below 1 s.
	if short := maxKeyframeInterval([]time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond}, 600*time.Millisecond, true); short != 250*time.Millisecond {
		t.Fatalf("short GOP: got %s, want 250ms", short)
	}
	// Single keyframe in window falls back to observed video span.
	if single := maxKeyframeInterval([]time.Duration{0}, 6*time.Second, true); single != 6*time.Second {
		t.Fatalf("single keyframe: got %s, want 6s", single)
	}
	if empty := maxKeyframeInterval(nil, 0, false); empty != 0 {
		t.Fatalf("empty: got %s, want 0", empty)
	}
}

func TestInitialKeyframeIntervalIntegration(t *testing.T) {
	tools := require.Tools(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	makeClip := func(name string, gop string) string {
		path := filepath.Join(dir, name)
		if out, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-nostdin",
			"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=30",
			"-t", "5", "-c:v", "libx264", "-preset", "ultrafast", "-g", gop, "-keyint_min", gop, "-sc_threshold", "0",
			"-pix_fmt", "yuv420p", path).CombinedOutput(); err != nil {
			t.Fatalf("create %s: %v; %s", name, err, out)
		}
		return path
	}

	shortPath := makeClip("short-gop.mp4", "15")
	shortGap, err := InitialKeyframeInterval(ctx, tools.FFprobe, shortPath)
	if err != nil {
		t.Fatal(err)
	}
	if shortGap < 400*time.Millisecond || shortGap > 600*time.Millisecond {
		t.Fatalf("short GOP interval = %s, want ~500ms", shortGap)
	}

	longPath := makeClip("long-gop.mp4", "60")
	longGap, err := InitialKeyframeInterval(ctx, tools.FFprobe, longPath)
	if err != nil {
		t.Fatal(err)
	}
	if longGap < 1900*time.Millisecond || longGap > 2100*time.Millisecond {
		t.Fatalf("long GOP interval = %s, want ~2s", longGap)
	}
}
