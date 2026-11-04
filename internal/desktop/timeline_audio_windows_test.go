//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestTimelineEmbeddedAudioTracks(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	video := filepath.Join(t.TempDir(), "separate-audio.mkv")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin",
		"-f", "lavfi", "-i", "color=size=160x96:rate=30",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "1:a",
		"-c:v", "libx264", "-c:a", "aac", "-metadata:s:a:0", "title=Game",
		"-metadata:s:a:1", "title=Microphone", "-t", "6", video)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("FFmpeg: %v; %s", err, output)
	}
	silent := silentTransportVideo(t, video)
	h := newPreviewHarness(t, video)
	h.editor = true
	smokeWindow(0, 1100, 900)
	v := h.v
	u := &v.timeline
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() && len(u.audioTracks) == 3 })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	for index, label := range []string{"A1  Game", "A2  Microphone", "A3  Audio #3"} {
		if got := u.audioTracks[index]; got.label != label || got.stream != index+1 {
			t.Fatalf("row %d = %+v, want %q for stream #%d", index, got, label, index+1)
		}
	}
	for _, bounds := range [][2]time.Duration{{3 * time.Second, 4 * time.Second}, {time.Second, 2 * time.Second}} {
		if err := v.segments.list.Add(bounds[0], bounds[1], v.selection.rangeValue.duration); err != nil {
			t.Fatal(err)
		}
	}
	v.loadSegment(1)
	h.step()
	frame := imgui.FrameHeight()
	audioTop := u.rulerMax.Y + 5*frame
	x1, x2 := u.rulerMin.X, u.rulerMax.X
	seam := (x1 + x2) / 2
	firstClip := (x1 + seam) / 2
	secondClip := (seam + x2) / 2
	h.afterDraw = func() {
		for row := range u.audioTracks {
			y := int(audioTop + (float32(row)+.5)*1.5*frame)
			left, right := smokePixel(int(firstClip), y), smokePixel(int(secondClip), y)
			gap := smokePixel(int(seam), y)
			if left == 0 || left != right || left == gap {
				t.Fatalf("audio row %d did not follow the two clip bounds: left=%#x, seam=%#x, right=%#x", row, left, gap, right)
			}
		}
	}
	h.step()
	h.afterDraw = nil
	before := v.segments.list.Ranges()
	mouse := newTimelineTestMouse(h)
	mouse.position = imgui.Vec2{X: firstClip, Y: audioTop + .75*frame}
	h.step()
	mouse.down = true
	h.step()
	if !u.focused || !imgui.IsMouseDown(imgui.MouseButtonLeft) {
		t.Fatal("audio row did not receive the click")
	}
	mouse.down = false
	h.step()
	if v.segments.selected != 1 || !slices.Equal(before, v.segments.list.Ranges()) || u.trimDrag.edge != selectionNone {
		t.Fatal("clicking an audio row acted on the video track")
	}
	v.Open(silent)
	h.wait(func() bool {
		return v.controlsAvailable() && u.audioGeneration == v.Source().Generation && len(u.audioTracks) == 0
	})
}
