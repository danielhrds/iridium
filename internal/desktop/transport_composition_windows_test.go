//go:build native_smoke

package desktop

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSteppedFrameComposition(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	invoke := func(args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, ffmpeg, append([]string{"-v", "error", "-nostdin"}, args...)...)
		var diagnostic bytes.Buffer
		command.Stderr = &diagnostic
		data, err := command.Output()
		if err != nil {
			t.Fatalf("FFmpeg: %v; %s", err, diagnostic.String())
		}
		return data
	}
	video := filepath.Join(t.TempDir(), "frame-colors.mp4")
	invoke("-f", "lavfi", "-i", "nullsrc=s=160x96:r=10,geq=lum='32+50*mod(N,4)':cb=128:cr=128", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", video)
	h := newTransportHarness(t, video)
	h.capture = true
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	compare := func(frame int) {
		t.Helper()
		reference, err := png.Decode(bytes.NewReader(invoke("-i", video, "-vf", fmt.Sprintf("select=eq(n\\,%d)", frame), "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1")))
		if err != nil {
			t.Fatal(err)
		}
		expected := sampleRGB(reference, .5, .5)
		actual := [3]uint32{h.pixel & 255, (h.pixel >> 8) & 255, (h.pixel >> 16) & 255}
		for i := range actual {
			if math.Abs(float64(actual[i])-float64(expected[i])) > 3 {
				t.Fatalf("frame %d composed RGB=%v, FFmpeg=%v; %+v", frame, actual, expected, v.state)
			}
		}
	}
	before := v.frames
	h.move(v.Seek(500*time.Millisecond), before)
	compare(5)
	before = v.frames
	h.move(v.Step(1), before)
	compare(6)
	before = v.frames
	h.move(v.Step(-1), before)
	compare(5)
	t.Log("composed D3D11 frame colors matched independently decoded frames 5 -> 6 -> 5")
	if err := v.selection.rangeValue.set(200*time.Millisecond, 600*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	id := v.PlaySelection()
	h.wait(func() bool { return v.state.CompletedMove >= id && v.state.Paused && v.state.EOF })
	compare(5)
	t.Log("selection playback retained the decoded frame immediately before exclusive Out")
}
